package providers

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	xLocalSlug              = "x_local"
	defaultFxTwitterBaseURL = "https://api.fxtwitter.com"
	xSearchUnsupportedMsg   = "X search requires a configured self-hosted Nitter instance"
	xConvPartialMsg         = "X conversation expansion without self-hosted Nitter returns partial context only"
	xDefaultMaxItems        = 25
	xMaxCapItems            = 50
)

var tweetIDFromURLPattern = regexp.MustCompile(`/(?:status|statuses)/(\d{5,25})`)
var numericTweetIDPattern = regexp.MustCompile(`^\d{5,25}$`)

// XLocalAdapter implements x_local with backend chain fxtwitter (default, reliable for single tweet)
// and optional self-hosted nitter (required for search and threads).
// Browser fallback is OFF by default and this adapter NEVER launches a browser automatically (BR-6, BR-7).
type XLocalAdapter struct {
	Backend          string // fxtwitter | nitter
	FxTwitterBaseURL string
	NitterURL        string
	BrowserFallback  bool // false by default; never auto-launched
	Client           *http.Client
	MaxBodyBytes     int64
	Timeout          time.Duration
	Now              func() time.Time
}

// NewXLocalAdapter builds an XLocalAdapter from config.AdaptersConfig.
// Browser fallback is preserved as configured (default false) and never auto-enabled.
func NewXLocalAdapter(cfg config.AdaptersConfig, client *http.Client) *XLocalAdapter {
	backend := strings.TrimSpace(cfg.XBackend)
	if backend != config.XBackendNitter {
		backend = config.XBackendFxTwitter
	}
	return &XLocalAdapter{
		Backend:          backend,
		FxTwitterBaseURL: defaultFxTwitterBaseURL,
		NitterURL:        strings.TrimRight(strings.TrimSpace(cfg.XNitterURL), "/"),
		BrowserFallback:  cfg.XBrowserFallback,
		Client:           ensureHTTPClient(client),
		MaxBodyBytes:     defaultMaxBodyBytes,
		Timeout:          defaultHTTPTimeout,
		Now:              func() time.Time { return time.Now().UTC() },
	}
}

func (a *XLocalAdapter) activeBackend() string {
	if a.Backend == config.XBackendNitter {
		return config.XBackendNitter
	}
	return config.XBackendFxTwitter
}

func (a *XLocalAdapter) nitterConfigured() bool {
	return a.activeBackend() == config.XBackendNitter && strings.TrimSpace(a.NitterURL) != ""
}

// Meta returns static descriptor and honest availability metadata for x_local.
func (a *XLocalAdapter) Meta() model.AdapterMeta {
	supportsSearch := a.nitterConfigured()
	notes := "Single-tweet via fxtwitter is reliable; X search and threads require a configured self-hosted Nitter instance (browser fallback off)."
	if supportsSearch {
		notes = "Configured with self-hosted Nitter for best-effort RSS search; single-tweet via fxtwitter remains reliable."
	}
	return model.AdapterMeta{
		Slug:                 xLocalSlug,
		Provider:             model.ProviderX,
		Backend:              a.activeBackend(),
		Version:              VersionXLocal,
		AvailabilityClass:    model.AvailabilityBestEffort,
		SupportsSearch:       supportsSearch,
		SupportsThreadEnrich: supportsSearch,
		Notes:                notes,
	}
}

// Search executes X search when a self-hosted Nitter instance is configured.
// With FxTwitter, only an explicit single-post URL is supported (BR-7).
func (a *XLocalAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	start := time.Now()
	status := model.ProviderStatus{
		Provider:          model.ProviderX,
		AdapterSlug:       xLocalSlug,
		AdapterBackend:    a.activeBackend(),
		Stage:             "search",
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied: map[string]any{
			"backend":          a.activeBackend(),
			"browser_fallback": false, // never auto-launched (BR-6)
		},
	}

	if !a.nitterConfigured() {
		if id := xPostURLID(req.Query); a.activeBackend() == config.XBackendFxTwitter && id != "" {
			src, st, err := a.FetchTweet(ctx, id)
			if emit != nil {
				if err == nil && st.State == model.ProviderOK {
					emit(model.AdapterEvent{Source: &src})
				}
				emit(model.AdapterEvent{Status: &st})
			}
			return st, err
		}
		status.State = model.ProviderUnsupportedByConfig
		status.ErrorCode = strPtr("unsupported_by_config")
		status.DegradedReason = strPtr(xSearchUnsupportedMsg)
		status.ElapsedMS = time.Since(start).Milliseconds()
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, nil
	}

	capItems := limits.XItems
	if capItems <= 0 {
		capItems = xDefaultMaxItems
	}
	if capItems > xMaxCapItems {
		capItems = xMaxCapItems
	}
	status.FiltersApplied["limit"] = capItems

	sources, skipped, err := a.searchNitterRSS(ctx, req.Query, capItems, a.now())
	status.ElapsedMS = time.Since(start).Milliseconds()
	status.SkippedCount = skipped

	if err != nil {
		status.ErrorCode = strPtr(errorCode(err))
		status.DegradedReason = strPtr(err.Error())
		if errors.Is(err, context.DeadlineExceeded) || errorCode(err) == "timeout" {
			status.State = model.ProviderTimeout
		} else if errors.Is(ctx.Err(), context.Canceled) {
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

	status.State = model.ProviderOK
	status.ResultCount = len(sources)
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

// ExpandConversation attempts bounded conversation expansion.
// Without a configured self-hosted Nitter instance, it labels the outcome honestly as partial.
func (a *XLocalAdapter) ExpandConversation(ctx context.Context, conversationIDs []string, maxItems int) ([]model.Source, model.ProviderStatus, error) {
	start := time.Now()
	status := model.ProviderStatus{
		Provider:          model.ProviderX,
		AdapterSlug:       xLocalSlug,
		AdapterBackend:    a.activeBackend(),
		Stage:             "expand_conversation",
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
	}

	if !a.nitterConfigured() {
		status.State = model.ProviderPartial
		status.DegradedReason = strPtr(xConvPartialMsg)
		status.ElapsedMS = time.Since(start).Milliseconds()
		return nil, status, nil
	}

	if maxItems <= 0 {
		maxItems = 15
	}
	var all []model.Source
	var totalSkipped int
	for _, cid := range conversationIDs {
		if len(all) >= maxItems {
			break
		}
		id := extractTweetID(cid)
		if id == "" {
			totalSkipped++
			continue
		}
		query := "conversation_id:" + id
		sources, skipped, err := a.searchNitterRSS(ctx, query, maxItems-len(all), a.now())
		totalSkipped += skipped
		if err != nil {
			status.State = model.ProviderPartial
			status.ResultCount = len(all)
			status.SkippedCount = totalSkipped
			status.ErrorCode = strPtr(errorCode(err))
			status.DegradedReason = strPtr(err.Error())
			status.ElapsedMS = time.Since(start).Milliseconds()
			return all, status, err
		}
		for i := range sources {
			if sources[i].RootProviderID == nil {
				sources[i].RootProviderID = strPtr(id)
			}
			all = append(all, sources[i])
		}
	}

	status.State = model.ProviderOK
	status.ResultCount = len(all)
	status.SkippedCount = totalSkipped
	status.ElapsedMS = time.Since(start).Milliseconds()
	return all, status, nil
}

type fxTwitterResponse struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Tweet   *fxTwitterPost `json:"tweet"`
}

type fxTwitterPost struct {
	URL              string          `json:"url"`
	ID               string          `json:"id"`
	Text             string          `json:"text"`
	Author           fxTwitterAuthor `json:"author"`
	CreatedAt        string          `json:"created_at"`
	CreatedTimestamp int64           `json:"created_timestamp"`
	ReplyingTo       *string         `json:"replying_to"`
	ReplyingToStatus *string         `json:"replying_to_status"`
	Likes            int             `json:"likes"`
	Retweets         int             `json:"retweets"`
	Replies          int             `json:"replies"`
	Views            int             `json:"views"`
}

type fxTwitterAuthor struct {
	Name       string `json:"name"`
	ScreenName string `json:"screen_name"`
}

// FetchTweet retrieves a single tweet via the pure-Go FxTwitter JSON API (reliable path).
// Uses a conservative User-Agent and at most one bounded retry on transient timeout/5xx (never on 403/429).
func (a *XLocalAdapter) FetchTweet(ctx context.Context, tweetURLOrID string) (model.Source, model.ProviderStatus, error) {
	start := time.Now()
	now := a.now()
	status := model.ProviderStatus{
		Provider:          model.ProviderX,
		AdapterSlug:       xLocalSlug,
		AdapterBackend:    config.XBackendFxTwitter,
		Stage:             "fetch_tweet",
		AvailabilityClass: model.AvailabilityReliable,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
	}

	id := extractTweetID(tweetURLOrID)
	if id == "" {
		tErr := &TypedAdapterError{
			Code:    "invalid_input",
			Message: fmt.Sprintf("could not extract numeric tweet ID from %q", tweetURLOrID),
		}
		status.State = model.ProviderFailed
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		status.ElapsedMS = time.Since(start).Milliseconds()
		return model.Source{}, status, tErr
	}

	base := strings.TrimRight(strings.TrimSpace(a.FxTwitterBaseURL), "/")
	if base == "" {
		base = defaultFxTwitterBaseURL
	}
	if _, err := security.ValidateHTTPURL(base); err != nil {
		tErr := &TypedAdapterError{Code: "invalid_config", Message: err.Error(), Err: err}
		status.State = model.ProviderFailed
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		status.ElapsedMS = time.Since(start).Milliseconds()
		return model.Source{}, status, tErr
	}

	endpoint := fmt.Sprintf("%s/status/%s", base, id)

	var lastErr error
	var body []byte
	for attempt := 0; attempt < 2; attempt++ {
		reqCtx, cancel := withBoundedTimeout(ctx, a.Timeout)
		httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			cancel()
			lastErr = &TypedAdapterError{Code: "network", Message: err.Error(), Err: err}
			break
		}
		httpReq.Header.Set("User-Agent", defaultUserAgent)
		httpReq.Header.Set("Accept", "application/json")

		resp, err := ensureHTTPClient(a.Client).Do(httpReq)
		if err != nil {
			cancel()
			if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
				lastErr = &TypedAdapterError{Code: "timeout", Message: "FxTwitter request timed out", Retryable: true, Err: err}
			} else if errors.Is(ctx.Err(), context.Canceled) {
				lastErr = err
				break
			} else {
				lastErr = &TypedAdapterError{Code: "network", Message: err.Error(), Retryable: true, Err: err}
			}
			continue
		}

		statusCode := resp.StatusCode
		respBody, readErr := readBoundedBody(resp.Body, a.MaxBodyBytes)
		_ = resp.Body.Close()
		cancel()

		if statusCode != http.StatusOK {
			lastErr = httpStatusToTypedError("FxTwitter", statusCode)
			if !IsRetryableError(lastErr) {
				break
			}
			continue
		}
		if readErr != nil {
			lastErr = readErr
			break
		}
		body = respBody
		lastErr = nil
		break
	}

	status.ElapsedMS = time.Since(start).Milliseconds()
	if lastErr != nil {
		status.ErrorCode = strPtr(errorCode(lastErr))
		status.DegradedReason = strPtr(lastErr.Error())
		if errorCode(lastErr) == "timeout" || errors.Is(lastErr, context.DeadlineExceeded) {
			status.State = model.ProviderTimeout
		} else if errors.Is(lastErr, context.Canceled) {
			status.State = model.ProviderCancelled
		} else {
			status.State = model.ProviderDegraded
		}
		return model.Source{}, status, lastErr
	}

	var parsed fxTwitterResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		tErr := &TypedAdapterError{Code: "invalid_response", Message: "failed to parse FxTwitter JSON", Err: err}
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		return model.Source{}, status, tErr
	}
	if parsed.Tweet == nil {
		tErr := &TypedAdapterError{Code: "not_found", Message: fmt.Sprintf("FxTwitter returned no tweet for ID %s", id)}
		status.State = model.ProviderFailed
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		return model.Source{}, status, tErr
	}

	tw := parsed.Tweet
	tweetID := strings.TrimSpace(tw.ID)
	if tweetID == "" {
		tweetID = id
	}

	canonicalRaw := strings.TrimSpace(tw.URL)
	if canonicalRaw == "" {
		if tw.Author.ScreenName != "" {
			canonicalRaw = fmt.Sprintf("https://x.com/%s/status/%s", tw.Author.ScreenName, tweetID)
		} else {
			canonicalRaw = fmt.Sprintf("https://x.com/i/web/status/%s", tweetID)
		}
	}
	validURL, err := security.ValidateHTTPURL(canonicalRaw)
	if err != nil {
		validURL = fmt.Sprintf("https://x.com/i/web/status/%s", tweetID)
	}

	text := truncateRunes(strings.TrimSpace(security.SanitizeTerminal(tw.Text)), defaultMaxExcerpt)
	handle := strings.TrimSpace(security.SanitizeTerminal(tw.Author.ScreenName))

	evidenceKind := model.EvidenceKindXPost
	var parentPtr, rootPtr, communityPtr *string
	var depthPtr *int
	if tw.ReplyingToStatus != nil && strings.TrimSpace(*tw.ReplyingToStatus) != "" {
		evidenceKind = model.EvidenceKindXReply
		parent := strings.TrimSpace(*tw.ReplyingToStatus)
		parentPtr = strPtr(parent)
		rootPtr = strPtr(parent)
		depthPtr = intPtr(1)
	} else {
		rootPtr = strPtr(tweetID)
		depthPtr = intPtr(0)
	}
	if handle != "" {
		communityPtr = strPtr("@" + handle)
	}

	var published *time.Time
	if tw.CreatedTimestamp > 0 {
		t := time.Unix(tw.CreatedTimestamp, 0).UTC()
		published = &t
	} else if ts := parseFlexibleTime(tw.CreatedAt); ts != nil {
		published = ts
	}

	eng := map[string]int{}
	if tw.Likes > 0 {
		eng["likes"] = tw.Likes
	}
	if tw.Retweets > 0 {
		eng["retweets"] = tw.Retweets
	}
	if tw.Replies > 0 {
		eng["replies"] = tw.Replies
	}
	if tw.Views > 0 {
		eng["views"] = tw.Views
	}

	src := model.Source{
		Provider:          model.ProviderX,
		AdapterSlug:       xLocalSlug,
		AdapterBackend:    config.XBackendFxTwitter,
		AdapterVersion:    strPtr(VersionXLocal),
		AvailabilityClass: model.AvailabilityReliable,
		ProviderItemID:    strPtr(tweetID),
		CanonicalURL:      validURL,
		LinkKind:          model.LinkOriginal,
		BodyExcerpt:       text,
		PublishedAt:       published,
		RetrievedAt:       now,
		EvidenceKind:      evidenceKind,
		ParentProviderID:  parentPtr,
		RootProviderID:    rootPtr,
		ReplyDepth:        depthPtr,
		Community:         communityPtr,
		Engagement:        eng,
		EvidenceLabel:     model.EvidenceCommunityAnecdote,
		PermissionScope:   security.DefaultLivePermissionScope(),
	}

	status.State = model.ProviderOK
	status.ResultCount = 1
	return src, status, nil
}

type nitterRSS struct {
	Channel struct {
		Items []nitterRSSItem `xml:"item"`
	} `xml:"channel"`
	// Support Atom feeds as well.
	Entries []nitterAtomEntry `xml:"entry"`
}

type nitterRSSItem struct {
	Title       string `xml:"title"`
	Description string `xml:"description"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	Creator     string `xml:"creator"`
}

type nitterAtomEntry struct {
	ID        string `xml:"id"`
	Title     string `xml:"title"`
	Summary   string `xml:"summary"`
	Content   string `xml:"content"`
	Updated   string `xml:"updated"`
	Published string `xml:"published"`
	Link      struct {
		Href string `xml:"href,attr"`
	} `xml:"link"`
	Author struct {
		Name string `xml:"name"`
	} `xml:"author"`
}

func (a *XLocalAdapter) searchNitterRSS(ctx context.Context, query string, capItems int, retrievedAt time.Time) ([]model.Source, int, error) {
	base := strings.TrimRight(strings.TrimSpace(a.NitterURL), "/")
	if _, err := security.ValidateHTTPURL(base); err != nil {
		return nil, 0, &TypedAdapterError{Code: "invalid_config", Message: "invalid Nitter URL: " + err.Error(), Err: err}
	}

	u, err := url.Parse(base + "/search/rss")
	if err != nil {
		return nil, 0, &TypedAdapterError{Code: "invalid_config", Message: err.Error(), Err: err}
	}
	q := u.Query()
	q.Set("f", "tweets")
	q.Set("q", query)
	u.RawQuery = q.Encode()

	reqCtx, cancel := withBoundedTimeout(ctx, a.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, &TypedAdapterError{Code: "network", Message: err.Error(), Err: err}
	}
	httpReq.Header.Set("User-Agent", defaultUserAgent)
	httpReq.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml")

	resp, err := ensureHTTPClient(a.Client).Do(httpReq)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return nil, 0, &TypedAdapterError{Code: "timeout", Message: "Nitter RSS request timed out", Retryable: true, Err: err}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, 0, err
		}
		return nil, 0, &TypedAdapterError{Code: "network", Message: err.Error(), Retryable: true, Err: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, 0, httpStatusToTypedError("Nitter", resp.StatusCode)
	}

	body, err := readBoundedBody(resp.Body, a.MaxBodyBytes)
	if err != nil {
		return nil, 0, err
	}

	var feed nitterRSS
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, 0, &TypedAdapterError{Code: "invalid_response", Message: "failed to parse Nitter RSS/Atom feed", Err: err}
	}

	scope := security.DefaultLivePermissionScope()
	version := VersionXLocal
	sources := make([]model.Source, 0, capItems)
	skipped := 0

	appendItem := func(rawLink, titleRaw, bodyRaw, pubRaw, creatorRaw string, idx int) {
		if len(sources) >= capItems {
			return
		}
		validURL, err := security.ValidateHTTPURL(rawLink)
		if err != nil {
			skipped++
			return
		}

		title := strings.TrimSpace(security.SanitizeTerminal(titleRaw))
		excerpt := stripHTMLTags(bodyRaw)
		excerpt = truncateRunes(strings.TrimSpace(security.SanitizeTerminal(excerpt)), defaultMaxExcerpt)
		if excerpt == "" {
			excerpt = truncateRunes(title, defaultMaxExcerpt)
		}
		if excerpt == "" {
			skipped++
			return
		}

		itemID := extractTweetID(validURL)
		evidenceKind := model.EvidenceKindXPost
		lowerTitle := strings.ToLower(title)
		if strings.HasPrefix(lowerTitle, "r to @") || strings.HasPrefix(lowerTitle, "re: ") {
			evidenceKind = model.EvidenceKindXReply
		}

		var itemIDPtr, rootPtr, communityPtr *string
		if itemID != "" {
			itemIDPtr = strPtr(itemID)
			rootPtr = strPtr(itemID)
		}
		creator := strings.TrimSpace(security.SanitizeTerminal(creatorRaw))
		if creator != "" {
			if !strings.HasPrefix(creator, "@") {
				creator = "@" + creator
			}
			communityPtr = strPtr(creator)
		}

		sources = append(sources, model.Source{
			Provider:          model.ProviderX,
			AdapterSlug:       xLocalSlug,
			AdapterBackend:    config.XBackendNitter,
			AdapterVersion:    strPtr(version),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    itemIDPtr,
			CanonicalURL:      validURL,
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       excerpt,
			PublishedAt:       parseFlexibleTime(pubRaw),
			RetrievedAt:       retrievedAt,
			EvidenceKind:      evidenceKind,
			RootProviderID:    rootPtr,
			ReplyDepth:        intPtr(0),
			Community:         communityPtr,
			Engagement:        map[string]int{},
			ProviderRank:      intPtr(idx + 1),
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   scope,
		})
	}

	for i, item := range feed.Channel.Items {
		link := item.Link
		if link == "" {
			link = item.GUID
		}
		appendItem(link, item.Title, item.Description, item.PubDate, item.Creator, i)
	}
	for i, entry := range feed.Entries {
		bodyText := entry.Content
		if bodyText == "" {
			bodyText = entry.Summary
		}
		pub := entry.Published
		if pub == "" {
			pub = entry.Updated
		}
		link := entry.Link.Href
		if link == "" {
			link = entry.ID
		}
		appendItem(link, entry.Title, bodyText, pub, entry.Author.Name, i)
	}

	return sources, skipped, nil
}

// HealthCheck probes the active x_local backend without launching any browser.
func (a *XLocalAdapter) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	now := a.now()
	start := time.Now()
	run := model.SmokeTestRun{
		ID:          newSmokeID(xLocalSlug, now),
		AdapterSlug: xLocalSlug,
		Backend:     a.activeBackend(),
		StartedAt:   now,
	}

	target := strings.TrimRight(strings.TrimSpace(a.FxTwitterBaseURL), "/")
	if target == "" {
		target = defaultFxTwitterBaseURL
	}
	if a.nitterConfigured() {
		target = strings.TrimRight(strings.TrimSpace(a.NitterURL), "/")
	} else if a.activeBackend() == config.XBackendNitter {
		tErr := &TypedAdapterError{Code: "unsupported_by_config", Message: xSearchUnsupportedMsg}
		run.Result = "fail"
		run.Detail = tErr.Message
		run.ElapsedMS = time.Since(start).Milliseconds()
		return run, tErr
	}

	if _, err := security.ValidateHTTPURL(target); err != nil {
		run.Result = "fail"
		run.Detail = err.Error()
		run.ElapsedMS = time.Since(start).Milliseconds()
		return run, err
	}

	reqCtx, cancel := withBoundedTimeout(ctx, a.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		run.Result = "fail"
		run.Detail = err.Error()
		run.ElapsedMS = time.Since(start).Milliseconds()
		return run, err
	}
	httpReq.Header.Set("User-Agent", defaultUserAgent)

	resp, err := ensureHTTPClient(a.Client).Do(httpReq)
	run.ElapsedMS = time.Since(start).Milliseconds()
	if err != nil {
		run.Result = "fail"
		run.Detail = security.SanitizeTerminal(err.Error())
		return run, &TypedAdapterError{Code: "network", Message: run.Detail, Retryable: true, Err: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		tErr := httpStatusToTypedError(a.activeBackend(), resp.StatusCode)
		run.Result = "fail"
		run.Detail = tErr.Error()
		return run, tErr
	}
	if resp.StatusCode >= 500 {
		tErr := httpStatusToTypedError(a.activeBackend(), resp.StatusCode)
		run.Result = "fail"
		run.Detail = tErr.Error()
		return run, tErr
	}

	run.Result = "ok"
	run.Detail = fmt.Sprintf("HTTP %d reachable (backend=%s, browser_fallback=false)", resp.StatusCode, a.activeBackend())
	return run, nil
}

var xPostPath = regexp.MustCompile("(?i)^/(?:[a-z0-9_]+|i/web)/status/([0-9]{5,25})/?$")

// Do not treat numeric queries, arbitrary hosts or mentions inside a query as lookups.
func xPostURLID(query string) string {
	u, err := url.Parse(strings.TrimSpace(query))
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	switch strings.ToLower(u.Host) {
	case "x.com", "www.x.com", "mobile.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com":
		if m := xPostPath.FindStringSubmatch(u.EscapedPath()); len(m) == 2 {
			return m[1]
		}
	}
	return ""
}

func extractTweetID(raw string) string {
	s := strings.TrimSpace(raw)
	if numericTweetIDPattern.MatchString(s) {
		return s
	}
	if m := tweetIDFromURLPattern.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	if _, err := strconv.ParseUint(s, 10, 64); err == nil && len(s) >= 5 {
		return s
	}
	return ""
}

var htmlTagPattern = regexp.MustCompile(`<[^>]*>`)

func stripHTMLTags(s string) string {
	if s == "" || !strings.ContainsRune(s, '<') {
		return s
	}
	return htmlTagPattern.ReplaceAllString(s, " ")
}

func (a *XLocalAdapter) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}
