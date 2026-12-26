package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	trendsLocalSlug         = "trends_local"
	trendsRSSBackend        = "google_trends_rss"
	trendsExploreBackend    = "trendspyg:explore"
	defaultTrendsRSSBaseURL = "https://trends.google.com/trending/rss"
	defaultTrendspygBinary  = "trendspyg"
	defaultTrendingMaxItems = 10
)

// TrendsLocalAdapter implements both Google Trends workflows (TRD §4.4):
//   - A. Trending Now dashboard: pure-Go Google Trends RSS parser (fast, reliable, zero browser)
//   - B. Query Topic Trends: optional external trendspyg Explore helper (best_effort; unknown != 0)
type TrendsLocalAdapter struct {
	RSSBaseURL   string
	Binary       string
	Client       *http.Client
	Runner       CommandRunner
	MaxBodyBytes int64
	Timeout      time.Duration
	cacheAllowed bool
	Now          func() time.Time
}

// NewTrendsLocalAdapter constructs a TrendsLocalAdapter using cfg, client, and runner.
func NewTrendsLocalAdapter(cfg config.AdaptersConfig, client *http.Client, runner CommandRunner) *TrendsLocalAdapter {
	if runner == nil {
		runner = ExecCommandRunner{}
	}
	_ = cfg
	return &TrendsLocalAdapter{
		RSSBaseURL:   defaultTrendsRSSBaseURL,
		Binary:       defaultTrendspygBinary,
		Client:       ensureHTTPClient(client),
		Runner:       runner,
		MaxBodyBytes: defaultMaxBodyBytes,
		Timeout:      defaultHTTPTimeout,
		Now:          func() time.Time { return time.Now().UTC() },
	}
}

// Meta returns static descriptor and availability metadata for trends_local.
func (a *TrendsLocalAdapter) Meta() model.AdapterMeta {
	return model.AdapterMeta{
		Slug:                 trendsLocalSlug,
		Provider:             model.ProviderTopicTrends,
		Backend:              trendsExploreBackend,
		Version:              VersionTrendsLocal,
		AvailabilityClass:    model.AvailabilityBestEffort,
		SupportsSearch:       true,
		SupportsThreadEnrich: false,
		Notes:                "Trending Now RSS is native pure Go (reliable); query Explore requires optional trendspyg helper (best_effort; unknown is never zero).",
	}
}

// Google Trends RSS XML schema structures.
type trendsRSSFeed struct {
	Channel struct {
		Items []trendsRSSItem `xml:"item"`
	} `xml:"channel"`
}

type trendsRSSItem struct {
	Title         string          `xml:"title"`
	ApproxTraffic string          `xml:"approx_traffic"`
	Link          string          `xml:"link"`
	PubDate       string          `xml:"pubDate"`
	NewsItems     []trendsRSSNews `xml:"news_item"`
}

type trendsRSSNews struct {
	Title  string `xml:"news_item_title"`
	URL    string `xml:"news_item_url"`
	Source string `xml:"news_item_source"`
}

// FetchTrendingNow fetches and parses the native Google Trends RSS feed for geo (TRD §4.4 A).
// Sub-second, zero browser, AvailabilityClass = reliable.
func (a *TrendsLocalAdapter) FetchTrendingNow(ctx context.Context, geo string, maxItems int) ([]model.TrendingNowItem, model.ProviderStatus, error) {
	now := a.now()
	start := time.Now()
	if strings.TrimSpace(geo) == "" {
		geo = "IN"
	}
	geo = strings.ToUpper(strings.TrimSpace(geo))
	if maxItems <= 0 {
		maxItems = defaultTrendingMaxItems
	}

	status := model.ProviderStatus{
		Provider:          model.ProviderTopicTrends,
		AdapterSlug:       trendsLocalSlug,
		AdapterBackend:    trendsRSSBackend,
		Stage:             "trending_now",
		State:             model.ProviderOK,
		AvailabilityClass: model.AvailabilityReliable,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied: map[string]any{
			"geo":       geo,
			"max_items": maxItems,
		},
	}

	base := strings.TrimSpace(a.RSSBaseURL)
	if base == "" {
		base = defaultTrendsRSSBaseURL
	}
	if _, err := security.ValidateHTTPURL(base); err != nil {
		tErr := &TypedAdapterError{Code: "invalid_config", Message: err.Error(), Err: err}
		status.State = model.ProviderFailed
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		status.ElapsedMS = time.Since(start).Milliseconds()
		return nil, status, tErr
	}

	u, err := url.Parse(base)
	if err != nil {
		tErr := &TypedAdapterError{Code: "invalid_config", Message: err.Error(), Err: err}
		status.State = model.ProviderFailed
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		status.ElapsedMS = time.Since(start).Milliseconds()
		return nil, status, tErr
	}
	q := u.Query()
	q.Set("geo", geo)
	u.RawQuery = q.Encode()

	reqCtx, cancel := withBoundedTimeout(ctx, a.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		tErr := &TypedAdapterError{Code: "network", Message: err.Error(), Err: err}
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		status.ElapsedMS = time.Since(start).Milliseconds()
		return nil, status, tErr
	}
	httpReq.Header.Set("User-Agent", defaultUserAgent)
	httpReq.Header.Set("Accept", "application/rss+xml, application/xml, text/xml")

	resp, err := ensureHTTPClient(a.Client).Do(httpReq)
	status.ElapsedMS = time.Since(start).Milliseconds()
	if err != nil {
		var tErr *TypedAdapterError
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			tErr = &TypedAdapterError{Code: "timeout", Message: "Google Trends RSS timed out", Retryable: true, Err: err}
			status.State = model.ProviderTimeout
		} else if errors.Is(ctx.Err(), context.Canceled) {
			status.State = model.ProviderCancelled
			status.ErrorCode = strPtr("cancelled")
			status.DegradedReason = strPtr(err.Error())
			return nil, status, err
		} else {
			tErr = &TypedAdapterError{Code: "network", Message: err.Error(), Retryable: true, Err: err}
			status.State = model.ProviderDegraded
		}
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		return nil, status, tErr
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		tErr := httpStatusToTypedError("Google Trends RSS", resp.StatusCode)
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		return nil, status, tErr
	}

	body, err := readBoundedBody(resp.Body, a.MaxBodyBytes)
	if err != nil {
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(errorCode(err))
		status.DegradedReason = strPtr(err.Error())
		return nil, status, err
	}

	items, skipped, err := parseTrendsRSS(body, geo, maxItems, now)
	if err != nil {
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(errorCode(err))
		status.DegradedReason = strPtr(err.Error())
		return nil, status, err
	}

	status.ResultCount = len(items)
	status.SkippedCount = skipped
	return items, status, nil
}

func parseTrendsRSS(body []byte, geo string, maxItems int, observedAt time.Time) ([]model.TrendingNowItem, int, error) {
	var feed trendsRSSFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, 0, &TypedAdapterError{
			Code:    "invalid_response",
			Message: "failed to parse Google Trends RSS XML",
			Err:     err,
		}
	}

	items := make([]model.TrendingNowItem, 0, min(len(feed.Channel.Items), maxItems))
	skipped := 0
	for _, it := range feed.Channel.Items {
		if len(items) >= maxItems {
			break
		}
		keyword := strings.TrimSpace(security.SanitizeTerminal(it.Title))
		if keyword == "" {
			skipped++
			continue
		}

		var volumePtr *string
		if vol := strings.TrimSpace(security.SanitizeTerminal(it.ApproxTraffic)); vol != "" {
			volumePtr = strPtr(vol)
		}

		var origURLPtr *string
		if rawLink := strings.TrimSpace(it.Link); rawLink != "" {
			if valid, err := security.ValidateHTTPURL(rawLink); err == nil {
				origURLPtr = strPtr(valid)
			}
		}
		if origURLPtr == nil {
			if constructed, err := BuildTrendsExploreURL(keyword, geo, model.TimeRangeDay); err == nil {
				origURLPtr = strPtr(constructed)
			}
		}

		newsLinks := make([]string, 0, len(it.NewsItems))
		for _, n := range it.NewsItems {
			if valid, err := security.ValidateHTTPURL(n.URL); err == nil {
				newsLinks = append(newsLinks, valid)
			}
		}

		items = append(items, model.TrendingNowItem{
			Keyword:        keyword,
			Geo:            geo,
			ObservedAt:     observedAt,
			StartedAt:      parseFlexibleTime(it.PubDate),
			ReportedVolume: volumePtr,
			NewsLinks:      newsLinks,
			OriginalURL:    origURLPtr,
		})
	}

	return items, skipped, nil
}

// BuildTrendsExploreURL constructs a validated Google Trends Explore URL using the
// actual keyword, geo, and time range parameters (LinkKind = constructed_trends_explore).
func BuildTrendsExploreURL(keyword, geo string, tr model.TimeRange) (string, error) {
	u, err := url.Parse("https://trends.google.com/trends/explore")
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("q", strings.TrimSpace(keyword))
	if strings.TrimSpace(geo) != "" {
		q.Set("geo", strings.ToUpper(strings.TrimSpace(geo)))
	}
	if dateParam := trendsDateParam(tr); dateParam != "" {
		q.Set("date", dateParam)
	}
	u.RawQuery = q.Encode()
	return security.ValidateHTTPURL(u.String())
}

func trendsDateParam(tr model.TimeRange) string {
	switch tr {
	case model.TimeRangeDay:
		return "now 1-d"
	case model.TimeRangeWeek:
		return "now 7-d"
	case model.TimeRangeMonth:
		return "today 1-m"
	case model.TimeRangeYear:
		return "today 12-m"
	case model.TimeRangeAll:
		return "all"
	default:
		return "today 1-m"
	}
}

func trendsRangeBounds(now time.Time, tr model.TimeRange) (time.Time, time.Time) {
	end := now.UTC()
	switch tr {
	case model.TimeRangeDay:
		return end.Add(-24 * time.Hour), end
	case model.TimeRangeWeek:
		return end.AddDate(0, 0, -7), end
	case model.TimeRangeYear:
		return end.AddDate(-1, 0, 0), end
	case model.TimeRangeAll:
		// The actual first observation depends on the term and geography.
		return time.Time{}, end
	default:
		return end.AddDate(0, -1, 0), end
	}
}

type trendspygExplorePayload struct {
	Keyword       string                `json:"keyword"`
	Geo           string                `json:"geo"`
	SearchType    string                `json:"search_type"`
	Timeline      []trendspygRawPoint   `json:"timeline"`
	RelatedTop    []model.RelatedQuery  `json:"related_top"`
	RelatedRising []model.RelatedQuery  `json:"related_rising"`
	Region        []model.RegionInterest `json:"region_interest"`
	DataStatus    string                `json:"data_status"`
}

// trendspygRawPoint preserves JSON null / missing interest as nil (never 0!).
type trendspygRawPoint struct {
	Timestamp string          `json:"timestamp"`
	Interest  json.RawMessage `json:"interest"`
	Partial   *bool           `json:"partial"`
}

// Search retrieves a query-specific TopicTrendReport via the optional external `trendspyg`
// Explore helper (TRD §4.4 B). Unknown interest values are preserved as nil, never zero.
func (a *TrendsLocalAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	now := a.now()
	start := time.Now()
	_ = limits

	keyword := strings.TrimSpace(req.Query)
	if req.TrendKeyword != nil && strings.TrimSpace(*req.TrendKeyword) != "" {
		keyword = strings.TrimSpace(*req.TrendKeyword)
	}
	geo := strings.ToUpper(strings.TrimSpace(req.Geo))
	if geo == "" {
		geo = "IN"
	}
	tr := req.TimeRange
	if !tr.Valid() {
		tr = model.TimeRangeMonth
	}

	exploreURL, _ := BuildTrendsExploreURL(keyword, geo, tr)
	rangeStart, rangeEnd := trendsRangeBounds(now, tr)

	status := model.ProviderStatus{
		Provider:          model.ProviderTopicTrends,
		AdapterSlug:       trendsLocalSlug,
		AdapterBackend:    trendsExploreBackend,
		Stage:             "topic_trends",
		State:             model.ProviderOK,
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied: map[string]any{
			"keyword":    keyword,
			"geo":        geo,
			"time_range": string(tr),
			"date_param": trendsDateParam(tr),
		},
	}

	bin := a.Binary
	if bin == "" {
		bin = defaultTrendspygBinary
	}

	emitFailedTrend := func(dataStatus model.TrendDataStatus, errCode, reason string, retErr error) (model.ProviderStatus, error) {
		report := model.TopicTrendReport{
			Keyword:       keyword,
			Geo:           geo,
			RangeStart:    rangeStart,
			RangeEnd:      rangeEnd,
			SearchType:    "web",
			RetrievedAt:   now,
			Normalization: "relative_0_100",
			Timeline:      nil, // never invent zeros
			DataStatus:    dataStatus,
			ReportURL:     exploreURL,
			LinkKind:      model.LinkConstructedTrendsExplore,
		}
		if emit != nil {
			emit(model.AdapterEvent{Trend: &report})
		}
		status.ErrorCode = strPtr(errCode)
		status.DegradedReason = strPtr(reason)
		status.ElapsedMS = time.Since(start).Milliseconds()
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, retErr
	}

	if _, err := a.Runner.LookPath(bin); err != nil {
		status.State = model.ProviderUnsupportedByConfig
		status.AvailabilityClass = model.AvailabilityBestEffort
		return emitFailedTrend(
			model.TrendDataInsufficient,
			"unsupported_by_config",
			"trendspyg not installed — Explore time-series unavailable (RSS Trending Now works)",
			nil,
		)
	}

	args := []string{
		"explore",
		"--keyword", keyword,
		"--geo", geo,
		"--timeframe", trendsDateParam(tr),
		"--output", "json", "--quiet",
		"--engine", "http", "--cookies", "off", "--max-retries", "1",
	}

	reqCtx, cancel := withBoundedTimeout(ctx, 25*time.Second)
	defer cancel()

	raw, err := a.Runner.Run(reqCtx, bin, args...)
	if err != nil {
		tErr := classifyTrendsError(err, raw, reqCtx.Err())
		if tErr.Code == "timeout" {
			status.State = model.ProviderTimeout
		} else if errors.Is(ctx.Err(), context.Canceled) {
			status.State = model.ProviderCancelled
		} else {
			status.State = model.ProviderDegraded
		}
		return emitFailedTrend(model.TrendDataFailed, tErr.Code, tErr.Message, tErr)
	}

	report, err := parseTrendspygPayload(raw, keyword, geo, rangeStart, rangeEnd, now, exploreURL)
	if err != nil {
		status.State = model.ProviderDegraded
		return emitFailedTrend(model.TrendDataFailed, errorCode(err), err.Error(), err)
	}

	version := VersionTrendsLocal
	title := fmt.Sprintf("Google Trends (%s, %s, %s): %s", geo, trendsDateParam(tr), report.DataStatus, keyword)
	excerpt := formatTrendExcerpt(report)
	scope := security.DefaultLivePermissionScope()
	scope.Cache = a.cacheAllowed
	src := model.Source{
		Provider:          model.ProviderTopicTrends,
		AdapterSlug:       trendsLocalSlug,
		AdapterBackend:    trendsExploreBackend,
		AdapterVersion:    strPtr(version),
		AvailabilityClass: model.AvailabilityBestEffort,
		CanonicalURL:      exploreURL,
		LinkKind:          model.LinkConstructedTrendsExplore,
		Title:             strPtr(security.SanitizeTerminal(title)),
		BodyExcerpt:       security.SanitizeTerminal(excerpt),
		RetrievedAt:       now,
		EvidenceKind:      model.EvidenceKindTrendReport,
		Engagement:        map[string]int{},
		EvidenceLabel:     model.EvidenceNormalizedTrend,
		PermissionScope:   scope,
	}

	if emit != nil {
		emit(model.AdapterEvent{Source: &src, Trend: &report})
	}

	status.ResultCount = 1
	status.ElapsedMS = time.Since(start).Milliseconds()
	if report.DataStatus == model.TrendDataInsufficient {
		status.State = model.ProviderPartial
		status.DegradedReason = strPtr("Google Trends Explore returned insufficient data for this term/region")
	} else if report.DataStatus == model.TrendDataPartial {
		status.State = model.ProviderPartial
		status.DegradedReason = strPtr("Google Trends Explore timeline contains missing/unknown points")
	}
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

func parseTrendspygPayload(raw []byte, fallbackKeyword, fallbackGeo string, rangeStart, rangeEnd, retrievedAt time.Time, exploreURL string) (model.TopicTrendReport, error) {
	var p trendspygExplorePayload
	// trendspyg 2.x emits a JSON array for a single keyword. Also accept
	// the original helper's timeline envelope for existing installations.
	var err error
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
		var series []struct {
			Date      string          `json:"date"`
			Value     json.RawMessage `json:"value"`
			IsPartial *bool           `json:"is_partial"`
		}
		err = json.Unmarshal(raw, &series)
		for _, point := range series {
			p.Timeline = append(p.Timeline, trendspygRawPoint{
				Timestamp: point.Date, Interest: point.Value, Partial: point.IsPartial,
			})
		}
	} else {
		err = json.Unmarshal(raw, &p)
	}
	if err != nil {
		return model.TopicTrendReport{}, &TypedAdapterError{
			Code:    "invalid_response",
			Message: "failed to parse trendspyg Explore JSON",
			Err:     err,
		}
	}

	kw := strings.TrimSpace(security.SanitizeTerminal(p.Keyword))
	if kw == "" {
		kw = fallbackKeyword
	}
	geo := strings.ToUpper(strings.TrimSpace(p.Geo))
	if geo == "" {
		geo = fallbackGeo
	}
	searchType := strings.TrimSpace(p.SearchType)
	if searchType == "" {
		searchType = "web"
	}

	points := make([]model.TopicTrendPoint, 0, len(p.Timeline))
	knownCount := 0
	unknownCount := 0
	for _, rp := range p.Timeline {
		ts := parseFlexibleTime(rp.Timestamp)
		if ts == nil {
			continue
		}
		interest := parseNullableInt(rp.Interest)
		if interest == nil {
			unknownCount++
		} else {
			knownCount++
		}
		points = append(points, model.TopicTrendPoint{
			Timestamp: *ts,
			Interest:  interest,
			Partial:   rp.Partial,
		})
	}

	dataStatus := model.TrendDataStatus(strings.TrimSpace(p.DataStatus))
	if len(points) > 0 && rangeStart.IsZero() {
		rangeStart = points[0].Timestamp
	}
	if !dataStatus.Valid() {
		switch {
		case len(points) == 0 || knownCount == 0:
			dataStatus = model.TrendDataInsufficient
		case unknownCount > 0:
			dataStatus = model.TrendDataPartial
		default:
			dataStatus = model.TrendDataAvailable
		}
	}

	relTop := sanitizeRelatedQueries(p.RelatedTop)
	relRising := sanitizeRelatedQueries(p.RelatedRising)

	return model.TopicTrendReport{
		Keyword:        kw,
		Geo:            geo,
		RangeStart:     rangeStart,
		RangeEnd:       rangeEnd,
		SearchType:     searchType,
		RetrievedAt:    retrievedAt,
		Normalization:  "relative_0_100",
		Timeline:       points,
		RelatedTop:     relTop,
		RelatedRising:  relRising,
		RegionInterest: p.Region,
		DataStatus:     dataStatus,
		ReportURL:      exploreURL,
		LinkKind:       model.LinkConstructedTrendsExplore,
	}, nil
}

// parseNullableInt parses JSON integer values while strictly keeping null, empty,
// or unknown markers as nil (unknown is never coerced to 0).
func parseNullableInt(raw json.RawMessage) *int {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s == `""` {
		return nil
	}
	var v int
	if err := json.Unmarshal([]byte(s), &v); err == nil {
		return &v
	}
	// Handle string-encoded integers (e.g. "42") while keeping non-numeric strings nil.
	var str string
	if err := json.Unmarshal([]byte(s), &str); err == nil {
		str = strings.TrimSpace(str)
		if str == "" || strings.EqualFold(str, "unknown") || strings.EqualFold(str, "n/a") {
			return nil
		}
		if n, err := strconv.Atoi(str); err == nil {
			return &n
		}
	}
	return nil
}

func sanitizeRelatedQueries(in []model.RelatedQuery) []model.RelatedQuery {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.RelatedQuery, 0, len(in))
	for _, r := range in {
		q := strings.TrimSpace(security.SanitizeTerminal(r.Query))
		if q == "" {
			continue
		}
		out = append(out, model.RelatedQuery{
			Query: q,
			Value: r.Value,
			Label: strings.TrimSpace(security.SanitizeTerminal(r.Label)),
		})
	}
	return out
}

func formatTrendExcerpt(r model.TopicTrendReport) string {
	known := 0
	unknown := 0
	minV, maxV := 0, 0
	first := true
	for _, pt := range r.Timeline {
		if pt.Interest == nil {
			unknown++
			continue
		}
		v := *pt.Interest
		known++
		if first {
			minV, maxV = v, v
			first = false
		} else {
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
	}
	if known == 0 {
		return fmt.Sprintf("Normalized Google Trends (relative_0_100) for %q in %s: insufficient/unknown data (unknown is not zero).", r.Keyword, r.Geo)
	}
	return fmt.Sprintf("Normalized Google Trends (relative_0_100) for %q in %s: %d known points (range %d..%d), %d unknown points (not zero).", r.Keyword, r.Geo, known, minV, maxV, unknown)
}

func classifyTrendsError(err error, stdout []byte, ctxErr error) *TypedAdapterError {
	if errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return &TypedAdapterError{Code: "timeout", Message: "trendspyg Explore timed out", Retryable: true, Err: err}
	}
	if errors.Is(err, exec.ErrNotFound) {
		return &TypedAdapterError{Code: "init_failed", Message: "optional external helper 'trendspyg' not found on PATH", Block: false, Err: err}
	}
	combined := strings.ToLower(security.SanitizeTerminal(err.Error() + " " + string(stdout)))
	switch {
	case strings.Contains(combined, "429") || strings.Contains(combined, "rate limit") || strings.Contains(combined, "too many requests"):
		return &TypedAdapterError{Code: "429", Message: "Google Trends Explore rate limited (HTTP 429)", Block: true, Retryable: false, Err: err}
	case strings.Contains(combined, "403") || strings.Contains(combined, "forbidden"):
		return &TypedAdapterError{Code: "403", Message: "Google Trends Explore blocked (HTTP 403)", Block: true, Retryable: false, Err: err}
	default:
		return &TypedAdapterError{Code: "network", Message: truncateRunes(security.SanitizeTerminal(err.Error()), 300), Retryable: true, Err: err}
	}
}

// HealthCheck probes the native Google Trends RSS endpoint (reliable, fast, zero browser).
func (a *TrendsLocalAdapter) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	now := a.now()
	start := time.Now()
	run := model.SmokeTestRun{
		ID:          newSmokeID(trendsLocalSlug, now),
		AdapterSlug: trendsLocalSlug,
		Backend:     trendsRSSBackend,
		StartedAt:   now,
	}

	items, _, err := a.FetchTrendingNow(ctx, "US", 3)
	run.ElapsedMS = time.Since(start).Milliseconds()
	if err != nil {
		run.Result = "fail"
		run.Detail = err.Error()
		return run, err
	}
	run.Result = "ok"
	run.Detail = fmt.Sprintf("RSS OK (%d trending items)", len(items))
	return run, nil
}

func (a *TrendsLocalAdapter) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}
