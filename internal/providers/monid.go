package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	VersionMonid = "0.3.0-monid"

	monidProviderSFT    = "sft"
	monidProviderAnyAPI = "anyapi"

	monidEndpointSFTRedditSearch     = "/free/reddit/search"
	monidEndpointSFTRedditComments   = "/free/reddit/comments"
	monidEndpointSFTXSearch          = "/free/x/search"
	monidEndpointSFTXReplies         = "/free/x/replies"
	monidEndpointAnyAPIRedditSearch  = "/reddit.search"
	monidEndpointAnyAPIRedditComment = "/reddit.post_comments"

	// Conservative worst-case per-call estimates (USD) from Monid's pricing cards.
	// AnyAPI /reddit.comment_replies ($0.00375) is intentionally never called.
	monidAnyAPIRedditSearchMaxMicroUSD   model.MicroUSD = 1200 // $0.0012
	monidAnyAPIRedditCommentsMaxMicroUSD model.MicroUSD = 1200 // $0.0012

	monidSFTXSearchMaxLimit                      = 10        // Monid /free/x/search validates body.limit <= 10
	monidDefaultPaidLimitMicroUSD model.MicroUSD = 1_000_000 // $1.00 total balance guard
	monidDefaultHTTPTimeout                      = 20 * time.Second
)

var (
	monidSubredditPattern    = regexp.MustCompile(`(?i)/r/([A-Za-z0-9_]+)`)
	monidRedditPostIDPattern = regexp.MustCompile(`/comments/([a-zA-Z0-9]+)`)
)

// MonidSchema holds the inspected input body field names for one Monid endpoint.
type MonidSchema struct {
	Provider   string
	Endpoint   string
	Properties map[string]struct{}
	Required   []string
	Raw        json.RawMessage
}

// HasField reports whether the inspected schema declares field (or when no schema fields
// were returned by /v1/inspect, returns false so callers apply minimal defaults).
func (s MonidSchema) HasField(field string) bool {
	_, ok := s.Properties[field]
	return ok
}

// MonidClient talks to Monid's unified /v1/inspect and /v1/run gateway using pure Go stdlib.
// API keys are never logged, serialized, or included in error messages.
type MonidClient struct {
	BaseURL      string
	APIKey       string
	HTTPClient   *http.Client
	MaxBodyBytes int64
	Timeout      time.Duration

	mu          sync.RWMutex
	schemaCache map[string]MonidSchema
}

// NewMonidClient creates a MonidClient with safe defaults.
func NewMonidClient(baseURL, apiKey string, client *http.Client) *MonidClient {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = config.DefaultMonidBaseURL
	}
	return &MonidClient{
		BaseURL:      base,
		APIKey:       strings.TrimSpace(apiKey),
		HTTPClient:   ensureHTTPClient(client),
		MaxBodyBytes: defaultMaxBodyBytes,
		Timeout:      monidDefaultHTTPTimeout,
		schemaCache:  make(map[string]MonidSchema),
	}
}

func (c *MonidClient) cacheKey(provider, endpoint string) string {
	return provider + ":" + endpoint
}

// Inspect calls POST /v1/inspect once per (provider, endpoint) and caches the parsed schema.
func (c *MonidClient) Inspect(ctx context.Context, provider, endpoint string) (MonidSchema, error) {
	if c == nil || c.APIKey == "" {
		return MonidSchema{}, &TypedAdapterError{
			Code:    "missing_api_key",
			Message: "MONID_API_KEY is not configured",
			Block:   false,
		}
	}
	key := c.cacheKey(provider, endpoint)
	c.mu.RLock()
	if cached, ok := c.schemaCache[key]; ok {
		c.mu.RUnlock()
		return cached, nil
	}
	c.mu.RUnlock()

	payload := map[string]any{
		"provider": provider,
		"endpoint": endpoint,
	}
	raw, err := c.postJSON(ctx, "/v1/inspect", payload)
	if err != nil {
		return MonidSchema{}, err
	}
	schema := parseMonidSchema(provider, endpoint, raw)
	c.mu.Lock()
	c.schemaCache[key] = schema
	c.mu.Unlock()
	return schema, nil
}

// Run calls POST /v1/run with {"provider", "endpoint", "input": {"body": body}}.
func (c *MonidClient) Run(ctx context.Context, provider, endpoint string, body map[string]any) ([]byte, error) {
	if c == nil || c.APIKey == "" {
		return nil, &TypedAdapterError{
			Code:    "missing_api_key",
			Message: "MONID_API_KEY is not configured",
			Block:   false,
		}
	}
	if body == nil {
		body = map[string]any{}
	}
	payload := map[string]any{
		"provider": provider,
		"endpoint": endpoint,
		"input": map[string]any{
			"body": body,
		},
	}
	return c.postJSON(ctx, "/v1/run", payload)
}

func (c *MonidClient) postJSON(ctx context.Context, path string, payload map[string]any) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = monidDefaultHTTPTimeout
	}
	reqCtx, cancel := withBoundedTimeout(ctx, timeout)
	defer cancel()

	endpoint := strings.TrimRight(c.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := ensureHTTPClient(c.HTTPClient).Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, &TypedAdapterError{Code: "cancelled", Message: "monid request cancelled", Err: err}
		}
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return nil, &TypedAdapterError{Code: "timeout", Message: "monid request timed out", Retryable: true, Err: err}
		}
		msg := security.RedactSecrets(err.Error(), c.APIKey)
		return nil, &TypedAdapterError{Code: "network", Message: security.SanitizeTerminal(msg), Retryable: true}
	}
	defer resp.Body.Close()

	raw, readErr := readBoundedBody(resp.Body, c.MaxBodyBytes)
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	snippet := truncateRunes(security.SanitizeTerminal(security.RedactSecrets(strings.TrimSpace(string(raw)), c.APIKey)), 240)
	msg := fmt.Sprintf("monid HTTP %d", resp.StatusCode)
	if snippet != "" {
		msg += ": " + snippet
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &TypedAdapterError{Code: strconv.Itoa(resp.StatusCode), Message: msg, Block: true, Retryable: false}
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, &TypedAdapterError{Code: "429", Message: msg, Block: true, Retryable: false}
	case resp.StatusCode >= 500:
		return nil, &TypedAdapterError{Code: strconv.Itoa(resp.StatusCode), Message: msg, Retryable: true}
	default:
		return nil, &TypedAdapterError{Code: strconv.Itoa(resp.StatusCode), Message: msg, Retryable: false}
	}
}

func parseMonidSchema(provider, endpoint string, raw []byte) MonidSchema {
	schema := MonidSchema{
		Provider:   provider,
		Endpoint:   endpoint,
		Properties: make(map[string]struct{}),
		Raw:        append(json.RawMessage(nil), raw...),
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return schema
	}
	// Walk common Monid /v1/inspect envelopes to locate input.body JSON schema properties.
	candidates := []any{
		lookupNested(root, "input", "queryParams", "properties"),
		lookupNested(root, "input", "properties", "queryParams", "properties"),
		lookupNested(root, "inputSchema", "properties", "queryParams", "properties"),
		lookupNested(root, "schema", "input", "queryParams", "properties"),
		lookupNested(root, "schema", "properties", "queryParams", "properties"),
		lookupNested(root, "queryParams", "properties"),
		lookupNested(root, "data", "input", "queryParams", "properties"),
		lookupNested(root, "input", "body", "properties"),
		lookupNested(root, "input", "properties", "body", "properties"),
		lookupNested(root, "inputSchema", "properties", "body", "properties"),
		lookupNested(root, "schema", "input", "body", "properties"),
		lookupNested(root, "schema", "properties", "body", "properties"),
		lookupNested(root, "body", "properties"),
		lookupNested(root, "data", "input", "body", "properties"),
		lookupNested(root, "data", "input", "properties", "body", "properties"),
		lookupNested(root, "data", "schema", "properties", "body", "properties"),
		lookupNested(root, "data", "properties"),
		lookupNested(root, "input", "queryParams"),
		lookupNested(root, "input", "body"),
		lookupNested(root, "properties"),
	}
	for _, c := range candidates {
		m, ok := c.(map[string]any)
		if !ok || len(m) == 0 {
			continue
		}
		// Skip metadata wrappers that are not field maps.
		if _, hasProps := m["properties"]; hasProps {
			if pm, ok := m["properties"].(map[string]any); ok && len(pm) > 0 {
				m = pm
			}
		}
		for k := range m {
			if k == "type" || k == "required" || k == "additionalProperties" || k == "description" {
				continue
			}
			schema.Properties[k] = struct{}{}
		}
		if len(schema.Properties) > 0 {
			break
		}
	}
	return schema
}

func lookupNested(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		cm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		next, ok := cm[k]
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// buildQueryBody constructs an input.body matching only fields declared by schema.
// If /v1/inspect returned no field metadata, it falls back to {"query": query}.
func buildQueryBody(schema MonidSchema, query string, limit int, timeRange model.TimeRange) map[string]any {
	body := make(map[string]any)
	if len(schema.Properties) == 0 {
		body["query"] = query
		return body
	}
	setFirstMatching(schema, body, []string{"query", "q", "keyword", "search", "term"}, query)
	if limit > 0 {
		setFirstMatching(schema, body, []string{"limit", "max_results", "maxResults", "count", "num_results", "numResults", "page_size"}, limit)
	}
	if timeRange.Valid() && timeRange != model.TimeRangeAll {
		setFirstMatching(schema, body, []string{"time", "time_range", "timeframe", "t"}, string(timeRange))
	}
	if len(body) == 0 {
		body["query"] = query
	}
	return body
}

func buildPostCommentsBody(schema MonidSchema, postURL, postID string, limit int) map[string]any {
	body := make(map[string]any)
	if len(schema.Properties) == 0 {
		if postURL != "" {
			body["url"] = postURL
		} else if postID != "" {
			body["id"] = postID
		}
		return body
	}
	if postURL != "" {
		setFirstMatching(schema, body, []string{"url", "post_url", "postUrl", "permalink", "link"}, postURL)
	}
	if postID != "" {
		setFirstMatching(schema, body, []string{"id", "post_id", "postId", "article_id"}, postID)
	}
	if limit > 0 {
		setFirstMatching(schema, body, []string{"limit", "max_comments", "maxComments", "count", "num_comments"}, limit)
	}
	if len(body) == 0 && postURL != "" {
		body["url"] = postURL
	}
	return body
}

func buildTweetRepliesBody(schema MonidSchema, tweetURL, tweetID string, limit int) map[string]any {
	body := make(map[string]any)
	if len(schema.Properties) == 0 {
		if tweetID != "" {
			body["tweet_id"] = tweetID
		} else if tweetURL != "" {
			body["url"] = tweetURL
		}
		return body
	}
	if tweetURL != "" {
		setFirstMatching(schema, body, []string{"url", "tweet_url", "tweetUrl", "post_url", "link"}, tweetURL)
	}
	if tweetID != "" {
		setFirstMatching(schema, body, []string{"tweet_id", "tweetId", "id", "status_id", "post_id"}, tweetID)
	}
	if limit > 0 {
		setFirstMatching(schema, body, []string{"limit", "max_results", "maxResults", "count"}, limit)
	}
	if len(body) == 0 && tweetID != "" {
		body["tweet_id"] = tweetID
	}
	return body
}

func setFirstMatching(schema MonidSchema, body map[string]any, candidates []string, value any) {
	for _, field := range candidates {
		if schema.HasField(field) {
			body[field] = value
			return
		}
	}
}

// MonidRedditAdapter retrieves Reddit posts & comments via Monid:
// 1. Free primary: sft (/free/reddit/search, /free/reddit/comments) — $0.00
// 2. Paid fallback: anyapi (/reddit.search, /reddit.post_comments) — guarded by PaidBudgetLimit
// 3. Last-resort fallback: native DuckDuckGo site:reddit.com search (when enabled)
// Never calls /reddit.comment_replies ($0.00375).
type MonidRedditAdapter struct {
	Client              *MonidClient
	PaidFallbackEnabled bool
	PaidBudgetLimit     model.MicroUSD
	FallbackClient      *http.Client
	FallbackBaseURL     string
	DisableDDGFallback  bool
	Now                 func() time.Time

	mu        sync.Mutex
	paidSpent model.MicroUSD
}

// NewMonidRedditAdapter constructs a MonidRedditAdapter wired to cfg and client.
func NewMonidRedditAdapter(cfg config.AdaptersConfig, monidClient *MonidClient, httpClient *http.Client) *MonidRedditAdapter {
	return &MonidRedditAdapter{
		Client:              monidClient,
		PaidFallbackEnabled: cfg.MonidPaidFallback,
		PaidBudgetLimit:     monidDefaultPaidLimitMicroUSD,
		FallbackClient:      ensureHTTPClient(httpClient),
		DisableDDGFallback:  cfg.DisableWebFallback,
		Now:                 func() time.Time { return time.Now().UTC() },
	}
}

// Meta reports adapter metadata for Monid-backed Reddit retrieval.
func (a *MonidRedditAdapter) Meta() model.AdapterMeta {
	notes := "Monid sft free Reddit primary ($0.00)"
	if a.PaidFallbackEnabled {
		notes += " with AnyAPI paid fallback (search/post_comments only; budget-capped)"
	}
	notes += "; best_effort."
	return model.AdapterMeta{
		Slug:                 redditLocalSlug,
		Provider:             model.ProviderReddit,
		Backend:              "monid:sft",
		Version:              VersionMonid,
		AvailabilityClass:    model.AvailabilityBestEffort,
		SupportsSearch:       true,
		SupportsThreadEnrich: true,
		Notes:                notes,
	}
}

func (a *MonidRedditAdapter) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}

func (a *MonidRedditAdapter) canSpend(cost model.MicroUSD) bool {
	if !a.PaidFallbackEnabled {
		return false
	}
	limit := a.PaidBudgetLimit
	if limit <= 0 {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.paidSpent+cost <= limit
}

func (a *MonidRedditAdapter) recordSpend(cost model.MicroUSD) {
	a.mu.Lock()
	a.paidSpent += cost
	a.mu.Unlock()
}

// Search retrieves Reddit posts via sft free primary, falling back to AnyAPI then DDG site:reddit.com.
func (a *MonidRedditAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	start := time.Now()
	maxPosts := limits.RedditDistinctPosts
	if maxPosts <= 0 {
		maxPosts = 10
	}
	commentsPerPost := limits.RedditCommentsPerPost
	if limits.RedditEnrichmentPosts > 0 {
		commentsPerPost = 0
	}
	maxDepth := limits.RedditReplyDepth
	if maxDepth <= 0 {
		maxDepth = 2
	}

	status := model.ProviderStatus{
		Provider:          model.ProviderReddit,
		AdapterSlug:       redditLocalSlug,
		AdapterBackend:    "monid:sft",
		Stage:             "search",
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied: map[string]any{
			"max_posts":         maxPosts,
			"comments_per_post": commentsPerPost,
		},
	}

	var estCost model.MicroUSD
	backend := "monid:sft"
	posts, err := a.runRedditSearch(ctx, monidProviderSFT, monidEndpointSFTRedditSearch, req.Query, maxPosts, req.TimeRange, backend)
	degradedReason := ""

	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			status.State = model.ProviderCancelled
			status.ErrorCode = strPtr("cancelled")
			status.DegradedReason = strPtr(err.Error())
			status.ElapsedMS = time.Since(start).Milliseconds()
			if emit != nil {
				emit(model.AdapterEvent{Status: &status})
			}
			return status, err
		}
		if a.canSpend(monidAnyAPIRedditSearchMaxMicroUSD) {
			a.recordSpend(monidAnyAPIRedditSearchMaxMicroUSD)
			estCost += monidAnyAPIRedditSearchMaxMicroUSD
			backend = "monid:anyapi"
			anyPosts, anyErr := a.runRedditSearch(ctx, monidProviderAnyAPI, monidEndpointAnyAPIRedditSearch, req.Query, maxPosts, req.TimeRange, backend)
			if anyErr == nil {
				posts = anyPosts
				degradedReason = fmt.Sprintf("Monid sft free unavailable (%s); used AnyAPI fallback", errCodeLabel(err))
				err = nil
			} else {
				err = anyErr
			}
		}
	}

	if err != nil {
		if !a.DisableDDGFallback && !errors.Is(ctx.Err(), context.Canceled) {
			fbSources, fbErr := SearchDDGFallback(ctx, a.FallbackClient, a.FallbackBaseURL, "site:reddit.com "+req.Query, maxPosts)
			status.ElapsedMS = time.Since(start).Milliseconds()
			if fbErr == nil {
				for i := range fbSources {
					src := fbSources[i]
					src.Provider = model.ProviderReddit
					src.AdapterSlug = redditLocalSlug
					src.AdapterBackend = ddgRedditFallback
					src.AdapterVersion = strPtr(VersionMonid)
					src.AvailabilityClass = model.AvailabilityBestEffort
					src.EvidenceKind = model.EvidenceKindRedditPost
					src.EvidenceLabel = model.EvidenceCommunityAnecdote
					if comm := normalizeSubreddit("", src.CanonicalURL); comm != "" {
						src.Community = strPtr(comm)
					}
					if emit != nil {
						s := src
						emit(model.AdapterEvent{Source: &s})
					}
				}
				status.AdapterBackend = ddgRedditFallback
				status.State = model.ProviderPartial
				status.ResultCount = len(fbSources)
				status.DegradedReason = strPtr("Monid Reddit unavailable — used DuckDuckGo site:reddit.com fallback")
				if emit != nil {
					emit(model.AdapterEvent{Status: &status})
				}
				return status, nil
			}
			err = fbErr
		}
		status.AdapterBackend = backend
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(errorCode(err))
		status.DegradedReason = strPtr(err.Error())
		status.ElapsedMS = time.Since(start).Milliseconds()
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, err
	}

	all := make([]model.Source, 0, len(posts))
	all = append(all, posts...)

	// In Quick mode, fetch top comments for up to 2 top posts to preserve the $1 balance.
	if commentsPerPost > 0 && len(posts) > 0 {
		commentPosts := 2
		if len(posts) < commentPosts {
			commentPosts = len(posts)
		}
		urls := make([]string, 0, commentPosts)
		for i := 0; i < commentPosts; i++ {
			urls = append(urls, posts[i].CanonicalURL)
		}
		cSources, cCost, cNote := a.fetchCommentsBatch(ctx, urls, commentsPerPost, maxDepth)
		estCost += cCost
		all = append(all, cSources...)
		if cNote != "" && degradedReason == "" {
			degradedReason = cNote
		}
	}

	for i := range all {
		src := all[i]
		if emit != nil {
			emit(model.AdapterEvent{Source: &src})
		}
	}

	status.AdapterBackend = backend
	status.ResultCount = len(all)
	status.ElapsedMS = time.Since(start).Milliseconds()
	if estCost > 0 {
		c := estCost
		status.CostUSD = &c
		status.CostState = model.CostEstimated
	}
	if degradedReason != "" {
		status.State = model.ProviderPartial
		status.DegradedReason = strPtr(degradedReason)
	} else {
		status.State = model.ProviderOK
	}
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

// EnrichThreads satisfies research.ThreadEnricher for Deep-mode bounded comment fetching.
func (a *MonidRedditAdapter) EnrichThreads(
	ctx context.Context,
	req model.SearchRequest,
	postURLs []string,
	maxCommentsPerPost int,
	maxDepth int,
	emit func(model.AdapterEvent),
) (model.ProviderStatus, error) {
	_ = req
	start := time.Now()
	if maxCommentsPerPost <= 0 {
		maxCommentsPerPost = 10
	}
	if maxDepth <= 0 {
		maxDepth = 3
	}
	status := model.ProviderStatus{
		Provider:          model.ProviderReddit,
		AdapterSlug:       redditLocalSlug,
		AdapterBackend:    "monid:sft",
		Stage:             "enrich",
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
	}
	if len(postURLs) == 0 {
		status.State = model.ProviderOK
		status.ElapsedMS = time.Since(start).Milliseconds()
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, nil
	}

	sources, estCost, note := a.fetchCommentsBatch(ctx, postURLs, maxCommentsPerPost, maxDepth)
	for i := range sources {
		src := sources[i]
		if emit != nil {
			emit(model.AdapterEvent{Source: &src})
		}
	}
	status.ResultCount = len(sources)
	status.ElapsedMS = time.Since(start).Milliseconds()
	if estCost > 0 {
		c := estCost
		status.CostUSD = &c
		status.CostState = model.CostEstimated
		status.AdapterBackend = "monid:anyapi"
	}
	if note != "" {
		status.State = model.ProviderPartial
		status.DegradedReason = strPtr(note)
	} else {
		status.State = model.ProviderOK
	}
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

// HealthCheck probes Monid availability without spending credits.
func (a *MonidRedditAdapter) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	now := a.now()
	run := model.SmokeTestRun{
		ID:          newSmokeID(redditLocalSlug, now),
		AdapterSlug: redditLocalSlug,
		Backend:     "monid:sft",
		StartedAt:   now,
	}
	if a.Client == nil || a.Client.APIKey == "" {
		run.Result = "degraded"
		run.Detail = "MONID_API_KEY not configured"
		return run, nil
	}
	if _, err := a.Client.Inspect(ctx, monidProviderSFT, monidEndpointSFTRedditSearch); err != nil {
		run.Result = "fail"
		run.Detail = security.SanitizeTerminal(err.Error())
		return run, err
	}
	run.Result = "ok"
	run.Detail = "Monid sft /free/reddit/search inspect ok (AnyAPI fallback configured)"
	return run, nil
}

func (a *MonidRedditAdapter) runRedditSearch(
	ctx context.Context,
	provider, endpoint, query string,
	maxPosts int,
	timeRange model.TimeRange,
	adapterBackend string,
) ([]model.Source, error) {
	schema, _ := a.Client.Inspect(ctx, provider, endpoint)
	body := buildQueryBody(schema, query, maxPosts, timeRange)
	raw, err := a.Client.Run(ctx, provider, endpoint, body)
	if err != nil {
		return nil, err
	}
	return parseMonidRedditPosts(raw, adapterBackend, maxPosts, a.now()), nil
}

func (a *MonidRedditAdapter) fetchCommentsBatch(ctx context.Context, postURLs []string, maxPerPost, maxDepth int) ([]model.Source, model.MicroUSD, string) {
	var all []model.Source
	var spent model.MicroUSD
	var note string
	now := a.now()

	for _, rawURL := range postURLs {
		if ctx.Err() != nil {
			break
		}
		validURL, err := security.ValidateHTTPURL(rawURL)
		if err != nil {
			continue
		}
		postID := extractRedditPostID(validURL)
		backend := "monid:sft"
		schema, _ := a.Client.Inspect(ctx, monidProviderSFT, monidEndpointSFTRedditComments)
		body := buildPostCommentsBody(schema, validURL, postID, maxPerPost)
		raw, cErr := a.Client.Run(ctx, monidProviderSFT, monidEndpointSFTRedditComments, body)
		if cErr != nil && a.canSpend(monidAnyAPIRedditCommentsMaxMicroUSD) {
			a.recordSpend(monidAnyAPIRedditCommentsMaxMicroUSD)
			spent += monidAnyAPIRedditCommentsMaxMicroUSD
			backend = "monid:anyapi"
			aSchema, _ := a.Client.Inspect(ctx, monidProviderAnyAPI, monidEndpointAnyAPIRedditComment)
			aBody := buildPostCommentsBody(aSchema, validURL, postID, maxPerPost)
			raw, cErr = a.Client.Run(ctx, monidProviderAnyAPI, monidEndpointAnyAPIRedditComment, aBody)
			if cErr == nil && note == "" {
				note = "sft comments unavailable; used AnyAPI /reddit.post_comments fallback"
			}
		}
		if cErr != nil {
			if note == "" {
				note = "some Reddit comments could not be retrieved"
			}
			continue
		}
		comments := parseMonidRedditComments(raw, validURL, postID, backend, maxPerPost, maxDepth, now)
		all = append(all, comments...)
	}
	return all, spent, note
}

// MonidXAdapter retrieves X/Twitter posts & replies via Monid Simple Free Tools ($0.00).
// Single-tweet URLs continue to use free native FxTwitter.
type MonidXAdapter struct {
	Client       *MonidClient
	FxTwitter    *XLocalAdapter
	Now          func() time.Time
	MaxBodyBytes int64
}

// NewMonidXAdapter constructs a MonidXAdapter backed by Monid sft + FxTwitter fallback for single tweets.
func NewMonidXAdapter(cfg config.AdaptersConfig, monidClient *MonidClient, httpClient *http.Client) *MonidXAdapter {
	return &MonidXAdapter{
		Client:    monidClient,
		FxTwitter: NewXLocalAdapter(cfg, httpClient),
		Now:       func() time.Time { return time.Now().UTC() },
	}
}

// Meta reports adapter metadata for Monid-backed X retrieval.
func (a *MonidXAdapter) Meta() model.AdapterMeta {
	return model.AdapterMeta{
		Slug:                 xLocalSlug,
		Provider:             model.ProviderX,
		Backend:              "monid:sft",
		Version:              VersionMonid,
		AvailabilityClass:    model.AvailabilityBestEffort,
		SupportsSearch:       true,
		SupportsThreadEnrich: true,
		Notes:                "Monid sft free X search and replies ($0.00, best_effort); single-tweet URLs use native fxtwitter.",
	}
}

func (a *MonidXAdapter) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}

// Search searches X posts via Monid sft /free/x/search (or FxTwitter for single-tweet URLs).
func (a *MonidXAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	start := time.Now()
	if id := xPostURLID(req.Query); id != "" && a.FxTwitter != nil {
		src, st, err := a.FxTwitter.FetchTweet(ctx, id)
		if emit != nil {
			if err == nil && st.State == model.ProviderOK {
				emit(model.AdapterEvent{Source: &src})
			}
			emit(model.AdapterEvent{Status: &st})
		}
		return st, err
	}

	capItems := limits.XItems
	if capItems <= 0 {
		capItems = monidSFTXSearchMaxLimit
	}
	if capItems > monidSFTXSearchMaxLimit {
		capItems = monidSFTXSearchMaxLimit
	}

	status := model.ProviderStatus{
		Provider:          model.ProviderX,
		AdapterSlug:       xLocalSlug,
		AdapterBackend:    "monid:sft",
		Stage:             "search",
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied: map[string]any{
			"limit": capItems,
		},
	}

	schema, _ := a.Client.Inspect(ctx, monidProviderSFT, monidEndpointSFTXSearch)
	body := buildQueryBody(schema, req.Query, capItems, req.TimeRange)
	raw, err := a.Client.Run(ctx, monidProviderSFT, monidEndpointSFTXSearch, body)
	status.ElapsedMS = time.Since(start).Milliseconds()
	if err != nil {
		status.ErrorCode = strPtr(errorCode(err))
		status.DegradedReason = strPtr(err.Error())
		if errors.Is(ctx.Err(), context.Canceled) {
			status.State = model.ProviderCancelled
		} else if errorCode(err) == "timeout" {
			status.State = model.ProviderTimeout
		} else {
			status.State = model.ProviderDegraded
		}
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, err
	}

	now := a.now()
	posts := parseMonidXPosts(raw, "monid:sft", capItems, now)
	all := append([]model.Source(nil), posts...)

	// Fetch replies for top conversations only when explicitly permitted by Deep-mode caps.
	if limits.XConversations > 0 && limits.XConversationItems > 0 && len(posts) > 0 {
		maxConv := limits.XConversations
		if maxConv > len(posts) {
			maxConv = len(posts)
		}
		perConv := limits.XConversationItems / maxConv
		if perConv <= 0 {
			perConv = 5
		}
		rSchema, _ := a.Client.Inspect(ctx, monidProviderSFT, monidEndpointSFTXReplies)
		for i := 0; i < maxConv && ctx.Err() == nil; i++ {
			tweetID := ""
			if posts[i].ProviderItemID != nil {
				tweetID = *posts[i].ProviderItemID
			}
			rBody := buildTweetRepliesBody(rSchema, posts[i].CanonicalURL, tweetID, perConv)
			rRaw, rErr := a.Client.Run(ctx, monidProviderSFT, monidEndpointSFTXReplies, rBody)
			if rErr != nil {
				continue
			}
			replies := parseMonidXReplies(rRaw, posts[i].CanonicalURL, tweetID, "monid:sft", perConv, now)
			all = append(all, replies...)
		}
	}

	for i := range all {
		src := all[i]
		if emit != nil {
			emit(model.AdapterEvent{Source: &src})
		}
	}
	status.ResultCount = len(all)
	status.State = model.ProviderOK
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

// HealthCheck probes Monid X availability without spending credits.
func (a *MonidXAdapter) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	now := a.now()
	run := model.SmokeTestRun{
		ID:          newSmokeID(xLocalSlug, now),
		AdapterSlug: xLocalSlug,
		Backend:     "monid:sft",
		StartedAt:   now,
	}
	if a.Client == nil || a.Client.APIKey == "" {
		run.Result = "degraded"
		run.Detail = "MONID_API_KEY not configured"
		return run, nil
	}
	if _, err := a.Client.Inspect(ctx, monidProviderSFT, monidEndpointSFTXSearch); err != nil {
		run.Result = "fail"
		run.Detail = security.SanitizeTerminal(err.Error())
		return run, err
	}
	run.Result = "ok"
	run.Detail = "Monid sft /free/x/search inspect ok"
	return run, nil
}

// ---- Flexible JSON parsers for Monid responses ----

func extractMonidItems(raw []byte, keys ...string) []map[string]any {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	if arr, ok := parsed.([]any); ok {
		return mapsFromSlice(arr)
	}
	root, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	// Check nested data/output/result containers first.
	containers := []map[string]any{root}
	for _, wrap := range []string{"output", "data", "result", "response"} {
		if m, ok := root[wrap].(map[string]any); ok {
			containers = append(containers, m)
			for _, inner := range []string{"data", "result", "body"} {
				if im, ok := m[inner].(map[string]any); ok {
					containers = append(containers, im)
				}
			}
		} else if arr, ok := root[wrap].([]any); ok {
			return mapsFromSlice(arr)
		}
	}
	for _, c := range containers {
		for _, k := range keys {
			if arr, ok := c[k].([]any); ok {
				if items := mapsFromSlice(arr); len(items) > 0 {
					return items
				}
			}
		}
	}
	return nil
}

func mapsFromSlice(arr []any) []map[string]any {
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if d, ok := m["data"].(map[string]any); ok && len(d) > 0 {
			out = append(out, d)
			continue
		}
		out = append(out, m)
	}
	return out
}

func parseMonidRedditPosts(raw []byte, backend string, limit int, retrievedAt time.Time) []model.Source {
	items := extractMonidItems(raw, "posts", "results", "items", "children", "data")
	out := make([]model.Source, 0, len(items))
	for _, m := range items {
		if limit > 0 && len(out) >= limit {
			break
		}
		rawURL := pickString(m, "url", "permalink", "link", "post_url")
		if strings.HasPrefix(rawURL, "/") {
			rawURL = "https://www.reddit.com" + rawURL
		}
		validURL, err := security.ValidateHTTPURL(rawURL)
		if err != nil {
			continue
		}
		title := security.SanitizeTerminal(strings.TrimSpace(pickString(m, "title", "headline")))
		excerpt := truncateRunes(security.SanitizeTerminal(strings.TrimSpace(pickString(m, "selftext", "body", "text", "snippet", "description", "content"))), defaultMaxExcerpt)
		if title == "" && excerpt == "" {
			continue
		}
		id := pickString(m, "id", "post_id", "name")
		if id == "" {
			id = extractRedditPostID(validURL)
		}
		community := normalizeSubreddit(pickString(m, "subreddit", "community", "subreddit_name_prefixed"), validURL)
		eng := map[string]int{}
		if v, ok := pickInt(m, "score", "ups", "upvotes", "likes"); ok {
			eng["score"] = v
		}
		if v, ok := pickInt(m, "num_comments", "comments_count", "comments"); ok {
			eng["comments"] = v
		}
		rank := len(out) + 1
		var titlePtr, idPtr, commPtr *string
		if title != "" {
			titlePtr = strPtr(title)
		}
		if id != "" {
			idPtr = strPtr(id)
		}
		if community != "" {
			commPtr = strPtr(community)
		}
		out = append(out, model.Source{
			Provider:          model.ProviderReddit,
			AdapterSlug:       redditLocalSlug,
			AdapterBackend:    backend,
			AdapterVersion:    strPtr(VersionMonid),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    idPtr,
			CanonicalURL:      validURL,
			LinkKind:          model.LinkOriginal,
			Title:             titlePtr,
			BodyExcerpt:       excerpt,
			PublishedAt:       pickTime(m, "created_utc", "created_at", "timestamp", "published_at", "date"),
			RetrievedAt:       retrievedAt,
			EvidenceKind:      model.EvidenceKindRedditPost,
			Community:         commPtr,
			Engagement:        eng,
			ProviderRank:      intPtr(rank),
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   security.DefaultLivePermissionScope(),
		})
	}
	return out
}

func parseMonidRedditComments(raw []byte, postURL, rootPostID, backend string, limit, maxDepth int, retrievedAt time.Time) []model.Source {
	items := extractMonidItems(raw, "comments", "results", "items", "children", "data")
	var out []model.Source
	var walk func(list []map[string]any, parentID string, depth int)
	walk = func(list []map[string]any, parentID string, depth int) {
		for _, m := range list {
			if (limit > 0 && len(out) >= limit) || (maxDepth > 0 && depth > maxDepth) {
				return
			}
			body := truncateRunes(security.SanitizeTerminal(strings.TrimSpace(pickString(m, "body", "text", "content", "comment"))), defaultMaxExcerpt)
			if body == "" || body == "[deleted]" || body == "[removed]" {
				continue
			}
			id := pickString(m, "id", "comment_id", "name")
			cURL := pickString(m, "permalink", "url", "link")
			if strings.HasPrefix(cURL, "/") {
				cURL = "https://www.reddit.com" + cURL
			}
			validURL, err := security.ValidateHTTPURL(cURL)
			if err != nil {
				validURL = postURL
			}
			pID := parentID
			if pID == "" {
				pID = pickString(m, "parent_id", "parentId")
			}
			if pID == "" {
				pID = rootPostID
			}
			eng := map[string]int{}
			if v, ok := pickInt(m, "score", "ups", "upvotes"); ok {
				eng["score"] = v
			}
			d := depth
			var idPtr, parentPtr, rootPtr *string
			if id != "" {
				idPtr = strPtr(id)
			}
			if pID != "" {
				parentPtr = strPtr(pID)
			}
			if rootPostID != "" {
				rootPtr = strPtr(rootPostID)
			}
			out = append(out, model.Source{
				Provider:          model.ProviderReddit,
				AdapterSlug:       redditLocalSlug,
				AdapterBackend:    backend,
				AdapterVersion:    strPtr(VersionMonid),
				AvailabilityClass: model.AvailabilityBestEffort,
				ProviderItemID:    idPtr,
				CanonicalURL:      validURL,
				LinkKind:          model.LinkOriginal,
				BodyExcerpt:       body,
				PublishedAt:       pickTime(m, "created_utc", "created_at", "timestamp", "published_at"),
				RetrievedAt:       retrievedAt,
				EvidenceKind:      model.EvidenceKindRedditComment,
				ParentProviderID:  parentPtr,
				RootProviderID:    rootPtr,
				ReplyDepth:        &d,
				Engagement:        eng,
				EvidenceLabel:     model.EvidenceCommunityAnecdote,
				PermissionScope:   security.DefaultLivePermissionScope(),
			})
			if repliesArr, ok := m["replies"].([]any); ok && len(repliesArr) > 0 {
				walk(mapsFromSlice(repliesArr), id, depth+1)
			}
		}
	}
	walk(items, rootPostID, 1)
	return out
}

func parseMonidXPosts(raw []byte, backend string, limit int, retrievedAt time.Time) []model.Source {
	items := extractMonidItems(raw, "tweets", "posts", "results", "items", "data")
	out := make([]model.Source, 0, len(items))
	for _, m := range items {
		if limit > 0 && len(out) >= limit {
			break
		}
		text := truncateRunes(security.SanitizeTerminal(strings.TrimSpace(pickString(m, "text", "full_text", "body", "content", "snippet"))), defaultMaxExcerpt)
		if text == "" {
			continue
		}
		id := pickString(m, "id", "id_str", "tweet_id", "rest_id")
		rawURL := pickString(m, "url", "tweet_url", "link", "permalink")
		if rawURL == "" && id != "" {
			handle := strings.TrimPrefix(pickString(m, "username", "screen_name", "author_username", "handle"), "@")
			if handle == "" {
				handle = "i"
			}
			rawURL = fmt.Sprintf("https://x.com/%s/status/%s", url.PathEscape(handle), url.PathEscape(id))
		}
		validURL, err := security.ValidateHTTPURL(rawURL)
		if err != nil {
			continue
		}
		if id == "" {
			id = xPostURLID(validURL)
		}
		convID := pickString(m, "conversation_id", "conversationId", "root_id")
		if convID == "" {
			convID = id
		}
		eng := map[string]int{}
		if v, ok := pickInt(m, "likes", "like_count", "favorite_count"); ok {
			eng["likes"] = v
		}
		if v, ok := pickInt(m, "retweets", "retweet_count", "reposts"); ok {
			eng["retweets"] = v
		}
		if v, ok := pickInt(m, "replies", "reply_count"); ok {
			eng["replies"] = v
		}
		rank := len(out) + 1
		var idPtr, rootPtr *string
		if id != "" {
			idPtr = strPtr(id)
		}
		if convID != "" {
			rootPtr = strPtr(convID)
		}
		out = append(out, model.Source{
			Provider:          model.ProviderX,
			AdapterSlug:       xLocalSlug,
			AdapterBackend:    backend,
			AdapterVersion:    strPtr(VersionMonid),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    idPtr,
			CanonicalURL:      validURL,
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       text,
			PublishedAt:       pickTime(m, "created_at", "timestamp", "published_at", "date"),
			RetrievedAt:       retrievedAt,
			EvidenceKind:      model.EvidenceKindXPost,
			RootProviderID:    rootPtr,
			Engagement:        eng,
			ProviderRank:      intPtr(rank),
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   security.DefaultLivePermissionScope(),
		})
	}
	return out
}

func parseMonidXReplies(raw []byte, rootURL, rootTweetID, backend string, limit int, retrievedAt time.Time) []model.Source {
	items := extractMonidItems(raw, "replies", "tweets", "posts", "results", "items", "data")
	out := make([]model.Source, 0, len(items))
	for _, m := range items {
		if limit > 0 && len(out) >= limit {
			break
		}
		text := truncateRunes(security.SanitizeTerminal(strings.TrimSpace(pickString(m, "text", "full_text", "body", "content"))), defaultMaxExcerpt)
		if text == "" {
			continue
		}
		id := pickString(m, "id", "id_str", "tweet_id", "rest_id")
		rawURL := pickString(m, "url", "tweet_url", "link", "permalink")
		validURL, err := security.ValidateHTTPURL(rawURL)
		if err != nil {
			validURL = rootURL
		}
		parentID := pickString(m, "in_reply_to_status_id", "parent_id", "parentId")
		if parentID == "" {
			parentID = rootTweetID
		}
		depth := 1
		var idPtr, parentPtr, rootPtr *string
		if id != "" {
			idPtr = strPtr(id)
		}
		if parentID != "" {
			parentPtr = strPtr(parentID)
		}
		if rootTweetID != "" {
			rootPtr = strPtr(rootTweetID)
		}
		out = append(out, model.Source{
			Provider:          model.ProviderX,
			AdapterSlug:       xLocalSlug,
			AdapterBackend:    backend,
			AdapterVersion:    strPtr(VersionMonid),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    idPtr,
			CanonicalURL:      validURL,
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       text,
			PublishedAt:       pickTime(m, "created_at", "timestamp", "published_at", "date"),
			RetrievedAt:       retrievedAt,
			EvidenceKind:      model.EvidenceKindXReply,
			ParentProviderID:  parentPtr,
			RootProviderID:    rootPtr,
			ReplyDepth:        &depth,
			Engagement:        map[string]int{},
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   security.DefaultLivePermissionScope(),
		})
	}
	return out
}

func normalizeSubreddit(raw, rawURL string) string {
	s := strings.TrimSpace(raw)
	if s != "" {
		s = strings.TrimPrefix(strings.TrimPrefix(s, "r/"), "R/")
		return "r/" + s
	}
	if m := monidSubredditPattern.FindStringSubmatch(rawURL); len(m) >= 2 {
		return "r/" + m[1]
	}
	return ""
}

func extractRedditPostID(rawURL string) string {
	m := monidRedditPostIDPattern.FindStringSubmatch(rawURL)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func pickString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func pickInt(m map[string]any, keys ...string) (int, bool) {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch n := v.(type) {
		case float64:
			return int(n), true
		case int:
			return n, true
		case string:
			if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
				return parsed, true
			}
		}
	}
	return 0, false
}

func pickTime(m map[string]any, keys ...string) *time.Time {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case float64:
			if t > 1e9 {
				parsed := time.Unix(int64(t), 0).UTC()
				return &parsed
			}
		case string:
			s := strings.TrimSpace(t)
			for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RubyDate, "2006-01-02 15:04:05"} {
				if parsed, err := time.Parse(layout, s); err == nil {
					utc := parsed.UTC()
					return &utc
				}
			}
		}
	}
	return nil
}

func errCodeLabel(err error) string {
	if err == nil {
		return "error"
	}
	return errorCode(err)
}
