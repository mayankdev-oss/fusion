package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	searXNGSlug         = "searxng"
	searXNGBackend      = "searxng:json"
	searXNGMinGoodCount = 5
	searXNGMaxResults   = 20
)

// SearXNGAdapter queries a self-hosted SearXNG JSON API endpoint (TRD §4.3).
// Zero cost does not mean unlimited volume; upstream engines may throttle or block.
type SearXNGAdapter struct {
	BaseURL         string
	Engines         []string
	AltEngines      []string
	FallbackBaseURL string // optional override for pure-Go DuckDuckGo fallback (used in tests)
	DisableFallback bool   // disables automatic DuckDuckGo fallback when SearXNG is unreachable
	cacheAllowed    bool
	Client          *http.Client
	MaxBodyBytes    int64
	Timeout         time.Duration
	Now             func() time.Time
}

// NewSearXNGAdapter builds a SearXNGAdapter from config.AdaptersConfig.
func NewSearXNGAdapter(cfg config.AdaptersConfig, client *http.Client) *SearXNGAdapter {
	engines := append([]string(nil), cfg.SearXNGEngines...)
	if len(engines) == 0 {
		engines = []string{"google", "bing", "duckduckgo"}
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.SearXNGURL), "/")
	if base == "" {
		base = "http://127.0.0.1:8888"
	}
	return &SearXNGAdapter{
		BaseURL:         base,
		Engines:         engines,
		DisableFallback: cfg.DisableWebFallback,
		Client:          ensureHTTPClient(client),
		MaxBodyBytes:    defaultMaxBodyBytes,
		Timeout:         defaultHTTPTimeout,
		Now:             func() time.Time { return time.Now().UTC() },
	}
}

// Meta returns static descriptor and availability metadata for SearXNG.
func (a *SearXNGAdapter) Meta() model.AdapterMeta {
	return model.AdapterMeta{
		Slug:                 searXNGSlug,
		Provider:             model.ProviderGoogle,
		Backend:              searXNGBackend,
		Version:              VersionSearXNG,
		AvailabilityClass:    model.AvailabilityReliable,
		SupportsSearch:       true,
		SupportsThreadEnrich: false,
		Notes:                "Self-hosted SearXNG JSON API; no paid fallback if fewer than 5 valid results or timeout.",
	}
}

type searXNGResponse struct {
	Query        string          `json:"query"`
	Results      []searXNGResult `json:"results"`
	Unresponsive [][]string      `json:"unresponsive_engines"`
}

// SearXNG can return HTTP 200 even if every upstream failed.
func (r searXNGResponse) upstreamError() error {
	var failures []string
	code, block := "upstream_error", false
	for _, pair := range r.Unresponsive {
		if len(pair) < 2 {
			continue
		}
		detail := truncateRunes(security.SanitizeTerminal(pair[0]+": "+pair[1]), 160)
		failures = append(failures, detail)
		reason := strings.ToLower(pair[1])
		switch {
		case strings.Contains(reason, "too many requests"), strings.Contains(reason, "429"):
			code, block = "429", true
		case strings.Contains(reason, "captcha"), strings.Contains(reason, "forbidden"), strings.Contains(reason, "403"):
			code, block = "403", true
		}
	}
	if len(failures) == 0 {
		return nil
	}
	return &TypedAdapterError{Code: code, Block: block, Message: "SearXNG upstream unavailable: " + strings.Join(failures, ", ")}
}

type searXNGResult struct {
	URL           string   `json:"url"`
	Title         string   `json:"title"`
	Content       string   `json:"content"`
	Engine        string   `json:"engine"`
	Engines       []string `json:"engines"`
	PublishedDate string   `json:"publishedDate"`
}

// Search queries SearXNG and returns normalized serp_snippet sources with engine attribution.
func (a *SearXNGAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	now := a.now()
	start := time.Now()

	capResults := limits.SearXNGResults
	if capResults <= 0 || capResults > searXNGMaxResults {
		capResults = searXNGMaxResults
	}

	status := model.ProviderStatus{
		Provider:          model.ProviderGoogle,
		AdapterSlug:       searXNGSlug,
		AdapterBackend:    searXNGBackend,
		Stage:             "search",
		State:             model.ProviderOK,
		AvailabilityClass: model.AvailabilityReliable,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied: map[string]any{
			"engines":    append([]string(nil), a.Engines...),
			"language":   req.Locale,
			"time_range": string(req.TimeRange),
			"limit":      capResults,
		},
	}

	if len(a.Engines) == 1 && strings.EqualFold(a.Engines[0], "mwmbl") && searXNGTimeRange(req.TimeRange) != "" {
		status.State = model.ProviderUnsupportedByConfig
		status.DegradedReason = strPtr("Mwmbl does not support date filtering. Use --time all.")
		status.ErrorCode = strPtr("unsupported_by_config")
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, nil
	}
	sources, skipped, err := a.fetchOnce(ctx, req, a.Engines, capResults, now)
	if err != nil && len(sources) > 0 {
		status.State = model.ProviderPartial
		status.DegradedReason = strPtr(err.Error())
		err = nil
	} else if err != nil {
		// Optional single retry with alternate engine set only if configured and non-block.
		if len(a.AltEngines) > 0 && !IsBlockError(err) && ctx.Err() == nil {
			altSources, altSkipped, altErr := a.fetchOnce(ctx, req, a.AltEngines, capResults, now)
			if altErr == nil {
				sources = altSources
				skipped = altSkipped
				err = nil
				status.FiltersApplied["engines_retry"] = append([]string(nil), a.AltEngines...)
			} else {
				err = altErr
			}
		}
	} else if len(sources) < searXNGMinGoodCount && len(a.AltEngines) > 0 && ctx.Err() == nil {
		altSources, altSkipped, altErr := a.fetchOnce(ctx, req, a.AltEngines, capResults, now)
		if altErr == nil && len(altSources) > len(sources) {
			sources = altSources
			skipped = altSkipped
			status.FiltersApplied["engines_retry"] = append([]string(nil), a.AltEngines...)
		}
	}

	status.ElapsedMS = time.Since(start).Milliseconds()

	if err != nil {
		// Graceful zero-setup fallback when SearXNG is unreachable/fails completely
		// (NOT when a healthy SearXNG simply returned <5 results).
		if !a.DisableFallback && !IsBlockError(err) && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			fbSources, fbErr := SearchDDGFallback(ctx, a.Client, a.FallbackBaseURL, req.Query, capResults)
			status.ElapsedMS = time.Since(start).Milliseconds()
			if fbErr == nil && len(fbSources) > 0 {
				for i := range fbSources {
					if emit != nil {
						src := fbSources[i]
						emit(model.AdapterEvent{Source: &src})
					}
				}
				status.AdapterBackend = ddgFallbackBackend
				status.AvailabilityClass = model.AvailabilityBestEffort
				status.State = model.ProviderPartial
				status.ResultCount = len(fbSources)
				status.SkippedCount = skipped
				status.DegradedReason = strPtr("SearXNG unreachable — used native DuckDuckGo web fallback")
				status.FiltersApplied["fallback"] = ddgFallbackBackend
				if emit != nil {
					emit(model.AdapterEvent{Status: &status})
				}
				return status, nil
			}
			if fbErr != nil {
				status.DegradedReason = strPtr(fmt.Sprintf("%s; fallback failed: %s", err.Error(), fbErr.Error()))
			} else {
				status.DegradedReason = strPtr(err.Error() + "; DuckDuckGo fallback returned 0 results")
			}
		} else {
			status.DegradedReason = strPtr(err.Error())
		}

		status.SkippedCount = skipped
		status.ErrorCode = strPtr(errorCode(err))
		if errors.Is(err, context.DeadlineExceeded) || errorCode(err) == "timeout" {
			status.State = model.ProviderTimeout
		} else if errors.Is(err, context.Canceled) {
			status.State = model.ProviderCancelled
		} else {
			status.State = model.ProviderDegraded
		}
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, err
	}

	for i := range sources {
		if emit != nil {
			src := sources[i]
			emit(model.AdapterEvent{Source: &src})
		}
	}

	status.ResultCount = len(sources)
	status.SkippedCount = skipped

	if len(sources) < searXNGMinGoodCount && status.DegradedReason == nil {
		status.State = model.ProviderPartial
		reason := fmt.Sprintf("SearXNG returned %d valid results (< %d); continuing without paid fallback", len(sources), searXNGMinGoodCount)
		status.DegradedReason = strPtr(reason)
	}

	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

func (a *SearXNGAdapter) fetchOnce(ctx context.Context, req model.SearchRequest, engines []string, capResults int, retrievedAt time.Time) ([]model.Source, int, error) {
	endpoint, err := a.buildSearchURL(req.Query, engines, req.Locale, req.TimeRange)
	if err != nil {
		return nil, 0, &TypedAdapterError{Code: "invalid_config", Message: err.Error(), Err: err}
	}

	reqCtx, cancel := withBoundedTimeout(ctx, a.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, &TypedAdapterError{Code: "network", Message: err.Error(), Err: err}
	}
	httpReq.Header.Set("User-Agent", defaultUserAgent)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := ensureHTTPClient(a.Client).Do(httpReq)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return nil, 0, &TypedAdapterError{Code: "timeout", Message: "SearXNG request timed out", Retryable: true, Err: err}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, 0, err
		}
		return nil, 0, &TypedAdapterError{Code: "network", Message: err.Error(), Retryable: true, Err: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, 0, httpStatusToTypedError("SearXNG", resp.StatusCode)
	}

	body, err := readBoundedBody(resp.Body, a.MaxBodyBytes)
	if err != nil {
		return nil, 0, err
	}

	var parsed searXNGResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, 0, &TypedAdapterError{Code: "invalid_response", Message: "failed to decode SearXNG JSON", Err: err}
	}

	sources := make([]model.Source, 0, min(len(parsed.Results), capResults))
	skipped := 0
	scope := security.DefaultLivePermissionScope()
	scope.Cache = a.cacheAllowed
	version := VersionSearXNG

	for idx, r := range parsed.Results {
		if len(sources) >= capResults {
			break
		}
		validURL, err := security.ValidateHTTPURL(r.URL)
		if err != nil {
			skipped++
			continue
		}

		title := strings.TrimSpace(security.SanitizeTerminal(r.Title))
		excerpt := truncateRunes(strings.TrimSpace(security.SanitizeTerminal(r.Content)), defaultMaxExcerpt)
		if title == "" && excerpt == "" {
			skipped++
			continue
		}

		engine := strings.TrimSpace(security.SanitizeTerminal(r.Engine))
		if engine == "" && len(r.Engines) > 0 {
			engine = strings.TrimSpace(security.SanitizeTerminal(r.Engines[0]))
		}
		var upstreamPtr *string
		if engine != "" {
			upstreamPtr = strPtr(engine)
		}

		var titlePtr *string
		if title != "" {
			titlePtr = strPtr(title)
		}

		rank := idx + 1
		var published *time.Time
		if ts := parseFlexibleTime(r.PublishedDate); ts != nil {
			published = ts
		}

		sources = append(sources, model.Source{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       searXNGSlug,
			AdapterBackend:    searXNGBackend,
			AdapterVersion:    strPtr(version),
			AvailabilityClass: model.AvailabilityReliable,
			Upstream:          upstreamPtr,
			CanonicalURL:      validURL,
			LinkKind:          model.LinkOriginal,
			Title:             titlePtr,
			BodyExcerpt:       excerpt,
			PublishedAt:       published,
			RetrievedAt:       retrievedAt,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			Engagement:        map[string]int{},
			ProviderRank:      intPtr(rank),
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   scope,
		})
	}

	return sources, skipped, parsed.upstreamError()
}

func (a *SearXNGAdapter) buildSearchURL(query string, engines []string, locale string, timeRange model.TimeRange) (string, error) {
	base := strings.TrimRight(a.BaseURL, "/")
	if _, err := security.ValidateHTTPURL(base); err != nil {
		return "", fmt.Errorf("invalid SearXNG URL: %w", err)
	}
	u, err := url.Parse(base + "/search")
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("q", query)
	q.Set("format", "json")
	if len(engines) > 0 {
		q.Set("engines", strings.Join(engines, ","))
	}
	if strings.TrimSpace(locale) != "" {
		q.Set("language", strings.TrimSpace(locale))
	}
	if tr := searXNGTimeRange(timeRange); tr != "" {
		q.Set("time_range", tr)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func searXNGTimeRange(tr model.TimeRange) string {
	switch tr {
	case model.TimeRangeDay:
		return "day"
	case model.TimeRangeWeek:
		return "week"
	case model.TimeRangeMonth:
		return "month"
	case model.TimeRangeYear:
		return "year"
	default:
		return ""
	}
}

// HealthCheck probes the configured SearXNG JSON endpoint with a lightweight query.
func (a *SearXNGAdapter) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	now := a.now()
	start := time.Now()
	run := model.SmokeTestRun{
		ID:          newSmokeID(searXNGSlug, now),
		AdapterSlug: searXNGSlug,
		Backend:     searXNGBackend,
		StartedAt:   now,
	}

	endpoint, err := a.buildSearchURL("solar energy", a.Engines, "", model.TimeRangeAll)
	if err != nil {
		run.Result = "fail"
		run.Detail = err.Error()
		run.ElapsedMS = time.Since(start).Milliseconds()
		return run, err
	}

	reqCtx, cancel := withBoundedTimeout(ctx, a.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		run.Result = "fail"
		run.Detail = err.Error()
		run.ElapsedMS = time.Since(start).Milliseconds()
		return run, err
	}
	httpReq.Header.Set("User-Agent", defaultUserAgent)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := ensureHTTPClient(a.Client).Do(httpReq)
	run.ElapsedMS = time.Since(start).Milliseconds()
	if err != nil {
		run.Result = "fail"
		run.Detail = security.SanitizeTerminal(err.Error())
		return run, &TypedAdapterError{Code: "network", Message: run.Detail, Retryable: true, Err: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		tErr := httpStatusToTypedError("SearXNG", resp.StatusCode)
		run.Result = "fail"
		run.Detail = tErr.Error()
		return run, tErr
	}

	body, err := readBoundedBody(resp.Body, a.MaxBodyBytes)
	if err != nil {
		run.Result = "fail"
		run.Detail = err.Error()
		return run, err
	}
	var parsed searXNGResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		tErr := &TypedAdapterError{Code: "invalid_response", Message: "SearXNG health probe returned invalid JSON", Err: err}
		run.Result = "fail"
		run.Detail = tErr.Error()
		return run, tErr
	}

	if err := parsed.upstreamError(); err != nil {
		run.Result = "fail"
		run.Detail = err.Error()
		if len(parsed.Results) > 0 {
			run.Result = "partial"
			return run, nil
		}
		return run, err
	}
	if len(parsed.Results) == 0 {
		run.Result = "fail"
		run.Detail = "SearXNG responded but the test search returned no results"
		return run, &TypedAdapterError{Code: "empty_results", Message: run.Detail}
	}
	run.Result = "ok"
	run.Detail = fmt.Sprintf("HTTP 200 JSON OK (%d results)", len(parsed.Results))
	return run, nil
}

func (a *SearXNGAdapter) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}

func httpStatusToTypedError(service string, status int) *TypedAdapterError {
	switch {
	case status == http.StatusForbidden:
		return &TypedAdapterError{
			Code:      "403",
			Message:   fmt.Sprintf("%s returned HTTP 403 Forbidden", service),
			Block:     true,
			Retryable: false,
		}
	case status == http.StatusTooManyRequests:
		return &TypedAdapterError{
			Code:      "429",
			Message:   fmt.Sprintf("%s returned HTTP 429 Too Many Requests", service),
			Block:     true,
			Retryable: false,
		}
	case status >= 500 && status <= 599:
		return &TypedAdapterError{
			Code:      fmt.Sprintf("http_%d", status),
			Message:   fmt.Sprintf("%s returned HTTP %d", service, status),
			Block:     false,
			Retryable: true,
		}
	default:
		return &TypedAdapterError{
			Code:      fmt.Sprintf("http_%d", status),
			Message:   fmt.Sprintf("%s returned unexpected HTTP %d", service, status),
			Block:     false,
			Retryable: false,
		}
	}
}

func errorCode(err error) string {
	var te *TypedAdapterError
	if errors.As(err, &te) && te.Code != "" {
		return te.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	return "network"
}

func withBoundedTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func parseFlexibleTime(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		time.RFC1123Z,
		time.RFC1123,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}
