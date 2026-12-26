package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	redditLocalSlug   = "reddit_local"
	defaultReddrix    = "reddrix"
	ddgRedditFallback = "ddg_reddit_fallback"
)

var redditSubredditURLPattern = regexp.MustCompile(`(?i)/r/([A-Za-z0-9_]+)(?:/|$|\?)`)

// RedditLocalAdapter invokes the optional external `reddrix` helper CLI via CommandRunner
// (no shell interpolation). Reddit retrieval is explicitly best_effort (BR-2, BR-5).
type RedditLocalAdapter struct {
	Binary          string
	Stealth         string // adaptive (default) | false | true — never silently escalated to true
	Runner          CommandRunner
	Client          *http.Client // used when falling back to SearchDDGFallback
	FallbackBaseURL string       // optional override for DuckDuckGo fallback (used in tests)
	DisableFallback bool         // disables DuckDuckGo site:reddit.com fallback when reddrix is missing
	Timeout         time.Duration
	Now             func() time.Time
}

// NewRedditLocalAdapter constructs a RedditLocalAdapter defaulting stealth to "adaptive" (BR-5).
func NewRedditLocalAdapter(cfg config.AdaptersConfig, runner CommandRunner) *RedditLocalAdapter {
	stealth := strings.TrimSpace(cfg.RedditStealth)
	switch stealth {
	case config.RedditStealthAdaptive, config.RedditStealthFalse, config.RedditStealthTrue:
	default:
		stealth = config.RedditStealthAdaptive
	}
	if runner == nil {
		runner = ExecCommandRunner{}
	}
	return &RedditLocalAdapter{
		Binary:  defaultReddrix,
		Stealth: stealth,
		Runner:  runner,
		Timeout: 35 * time.Second,
		Now:     func() time.Time { return time.Now().UTC() },
	}
}

func (a *RedditLocalAdapter) backendName() string {
	stealth := a.Stealth
	if stealth == "" {
		stealth = config.RedditStealthAdaptive
	}
	return "reddrix:" + stealth
}

// Meta returns static descriptor and honest best_effort availability metadata.
func (a *RedditLocalAdapter) Meta() model.AdapterMeta {
	return model.AdapterMeta{
		Slug:                 redditLocalSlug,
		Provider:             model.ProviderReddit,
		Backend:              a.backendName(),
		Version:              VersionRedditLocal,
		AvailabilityClass:    model.AvailabilityBestEffort,
		SupportsSearch:       true,
		SupportsThreadEnrich: true,
		Notes:                "Optional external reddrix helper (stealth=adaptive default); intermittent 403/init failures expected.",
	}
}

type reddrixOutput struct {
	Posts    []reddrixPost    `json:"posts"`
	Comments []reddrixComment `json:"comments"`
}

type reddrixPost struct {
	ID          string           `json:"id"`
	Title       string           `json:"title"`
	Body        string           `json:"body"`
	Selftext    string           `json:"selftext"`
	URL         string           `json:"url"`
	Permalink   string           `json:"permalink"`
	Subreddit   string           `json:"subreddit"`
	Score       int              `json:"score"`
	NumComments int              `json:"num_comments"`
	CreatedAt   string           `json:"created_at"`
	CreatedUTC  float64          `json:"created_utc"`
	Comments    []reddrixComment `json:"comments"`
}

type reddrixComment struct {
	ID         string           `json:"id"`
	Body       string           `json:"body"`
	Permalink  string           `json:"permalink"`
	URL        string           `json:"url"`
	ParentID   string           `json:"parent_id"`
	RootID     string           `json:"root_id"`
	Depth      int              `json:"depth"`
	Subreddit  string           `json:"subreddit"`
	Score      int              `json:"score"`
	CreatedAt  string           `json:"created_at"`
	CreatedUTC float64          `json:"created_utc"`
	Replies    []reddrixComment `json:"replies"`
}

// Search retrieves Reddit posts (and bounded comments in Quick mode) via reddrix.
// Deep mode returns initial posts first; callers invoke EnrichThreads for up to 5 selected permalinks.
func (a *RedditLocalAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	now := a.now()
	start := time.Now()

	maxPosts := limits.RedditDistinctPosts
	if maxPosts <= 0 {
		maxPosts = 10
	}
	maxDepth := limits.RedditReplyDepth
	if maxDepth <= 0 {
		maxDepth = 2
	}
	commentsPerPost := limits.RedditCommentsPerPost
	maxComments := limits.RedditComments
	if req.Mode == model.ModeDeep && limits.RedditEnrichmentPosts > 0 {
		// Deep two-stage mode: initial pass fetches posts only so caller can rank & selectively enrich.
		commentsPerPost = 0
		maxComments = 0
	} else if commentsPerPost <= 0 && maxComments > 0 && maxPosts > 0 {
		commentsPerPost = maxComments / maxPosts
		if commentsPerPost == 0 {
			commentsPerPost = 1
		}
	}

	status := model.ProviderStatus{
		Provider:          model.ProviderReddit,
		AdapterSlug:       redditLocalSlug,
		AdapterBackend:    a.backendName(),
		Stage:             "search",
		State:             model.ProviderOK,
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied: map[string]any{
			"stealth":           a.Stealth,
			"max_posts":         maxPosts,
			"comments_per_post": commentsPerPost,
			"max_depth":         maxDepth,
			"time_range":        string(req.TimeRange),
		},
	}

	bin := a.Binary
	if bin == "" {
		bin = defaultReddrix
	}
	fallback := func(reason string, err error) (model.ProviderStatus, error) {
		if !a.DisableFallback && ctx.Err() == nil {
			fbQuery := "site:reddit.com " + req.Query
			fbSources, fbErr := SearchDDGFallback(ctx, a.Client, a.FallbackBaseURL, fbQuery, maxPosts)
			status.ElapsedMS = time.Since(start).Milliseconds()
			if fbErr == nil {
				for i := range fbSources {
					src := fbSources[i]
					src.Provider = model.ProviderReddit
					src.AdapterSlug = redditLocalSlug
					src.AdapterBackend = ddgRedditFallback
					src.AdapterVersion = strPtr(VersionRedditLocal)
					src.AvailabilityClass = model.AvailabilityBestEffort
					src.EvidenceKind = model.EvidenceKindRedditPost
					src.EvidenceLabel = model.EvidenceCommunityAnecdote
					if m := redditSubredditURLPattern.FindStringSubmatch(src.CanonicalURL); len(m) == 2 {
						src.Community = strPtr("r/" + m[1])
					}
					fbSources[i] = src
					if emit != nil {
						s := src
						emit(model.AdapterEvent{Source: &s})
					}
				}
				status.AdapterBackend = ddgRedditFallback
				status.AvailabilityClass = model.AvailabilityBestEffort
				status.State = model.ProviderPartial
				status.ResultCount = len(fbSources)
				status.DegradedReason = strPtr(reason + " — used DuckDuckGo site:reddit.com fallback")
				status.FiltersApplied["fallback"] = ddgRedditFallback
				if emit != nil {
					emit(model.AdapterEvent{Status: &status})
				}
				return status, nil
			}
			status.State = model.ProviderDegraded
			status.ErrorCode = strPtr(errorCode(fbErr))
			status.DegradedReason = strPtr(reason + "; DuckDuckGo site:reddit.com fallback failed: " + fbErr.Error())
			if emit != nil {
				emit(model.AdapterEvent{Status: &status})
			}
			return status, fbErr
		}
		tErr := &TypedAdapterError{
			Code:      "init_failed",
			Message:   reason + "; Reddit is best_effort",
			Block:     true,
			Retryable: false,
			Err:       err,
		}
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		status.ElapsedMS = time.Since(start).Milliseconds()
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, tErr
	}
	if _, err := a.Runner.LookPath(bin); err != nil {
		return fallback("reddrix not installed", err)
	}

	args := []string{
		"search",
		"--query", req.Query,
		"--stealth", a.Stealth,
		"--max-posts", strconv.Itoa(maxPosts),
		"--comments-per-post", strconv.Itoa(commentsPerPost),
		"--max-depth", strconv.Itoa(maxDepth),
		"--format", "json",
	}
	if req.TimeRange.Valid() && req.TimeRange != model.TimeRangeAll {
		args = append(args, "--time-filter", string(req.TimeRange))
	}

	reqCtx, cancel := withBoundedTimeout(ctx, a.Timeout)
	defer cancel()

	raw, err := a.Runner.Run(reqCtx, bin, args...)
	status.ElapsedMS = time.Since(start).Milliseconds()
	if err != nil {
		// The PyPI installer-only CLI rejects "search" locally. Only fall
		// back on this usage error, never on a provider block or timeout.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 &&
			strings.Contains(string(exitErr.Stderr), "invalid choice: 'search' (choose from 'install')") {
			return fallback("installed reddrix CLI lacks search", err)
		}
		tErr := classifyReddrixError(err, raw, reqCtx.Err())
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		if tErr.Code == "timeout" {
			status.State = model.ProviderTimeout
		} else if errors.Is(ctx.Err(), context.Canceled) {
			status.State = model.ProviderCancelled
		} else {
			status.State = model.ProviderDegraded
		}
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, tErr
	}

	sources, skipped, err := parseReddrixPayload(raw, a.backendName(), maxPosts, maxComments, commentsPerPost, maxDepth, now)
	if err != nil {
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(errorCode(err))
		status.DegradedReason = strPtr(err.Error())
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
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

// EnrichThreads runs the bounded Deep-mode second stage to fetch nested comments for
// selected Reddit post permalinks (maxDepth capped at 3). Missing parents are never reconstructed.
// Matches research.ThreadEnricher so Deep-mode orchestration invokes it seamlessly.
func (a *RedditLocalAdapter) EnrichThreads(ctx context.Context, req model.SearchRequest, postURLs []string, maxCommentsPerPost, maxDepth int, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	now := a.now()
	start := time.Now()
	_ = req

	if maxDepth <= 0 {
		maxDepth = 3
	}
	if maxCommentsPerPost <= 0 {
		maxCommentsPerPost = 10
	}

	validURLs := make([]string, 0, len(postURLs))
	skipped := 0
	for _, u := range postURLs {
		norm, err := security.ValidateHTTPURL(u)
		if err != nil {
			skipped++
			continue
		}
		validURLs = append(validURLs, norm)
	}

	status := model.ProviderStatus{
		Provider:          model.ProviderReddit,
		AdapterSlug:       redditLocalSlug,
		AdapterBackend:    a.backendName(),
		Stage:             "enrich_threads",
		State:             model.ProviderOK,
		SkippedCount:      skipped,
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied: map[string]any{
			"stealth":               a.Stealth,
			"post_count":            len(validURLs),
			"max_comments_per_post": maxCommentsPerPost,
			"max_depth":             maxDepth,
		},
	}

	if len(validURLs) == 0 {
		status.ElapsedMS = time.Since(start).Milliseconds()
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, nil
	}

	bin := a.Binary
	if bin == "" {
		bin = defaultReddrix
	}
	if _, err := a.Runner.LookPath(bin); err != nil {
		tErr := &TypedAdapterError{
			Code:      "init_failed",
			Message:   "optional external helper 'reddrix' is not installed on PATH; thread enrichment unavailable",
			Block:     true,
			Retryable: false,
			Err:       err,
		}
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		status.ElapsedMS = time.Since(start).Milliseconds()
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, tErr
	}

	args := []string{
		"enrich",
		"--stealth", a.Stealth,
		"--comments-per-post", strconv.Itoa(maxCommentsPerPost),
		"--max-depth", strconv.Itoa(maxDepth),
		"--format", "json",
	}
	for _, u := range validURLs {
		args = append(args, "--url", u)
	}

	reqCtx, cancel := withBoundedTimeout(ctx, a.Timeout)
	defer cancel()

	raw, err := a.Runner.Run(reqCtx, bin, args...)
	status.ElapsedMS = time.Since(start).Milliseconds()
	if err != nil {
		tErr := classifyReddrixError(err, raw, reqCtx.Err())
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, tErr
	}

	maxTotal := len(validURLs) * maxCommentsPerPost
	sources, parseSkipped, err := parseReddrixPayload(raw, a.backendName(), len(validURLs), maxTotal, maxCommentsPerPost, maxDepth, now)
	if err != nil {
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(errorCode(err))
		status.DegradedReason = strPtr(err.Error())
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
	status.SkippedCount += parseSkipped
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

func parseReddrixPayload(raw []byte, backend string, maxPosts, maxComments, commentsPerPost, maxDepth int, retrievedAt time.Time) ([]model.Source, int, error) {
	var out reddrixOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, 0, &TypedAdapterError{
			Code:    "invalid_response",
			Message: "failed to parse reddrix JSON output",
			Err:     err,
		}
	}

	sources, skipped := normalizeReddit(out, backend, maxPosts, maxComments, commentsPerPost, maxDepth, retrievedAt)
	return sources, skipped, nil
}

func normalizeReddit(out reddrixOutput, backend string, maxPosts, maxComments, commentsPerPost, maxDepth int, retrievedAt time.Time) ([]model.Source, int) {
	scope := security.DefaultLivePermissionScope()
	version := VersionRedditLocal
	sources := make([]model.Source, 0, len(out.Posts))
	skipped := 0
	commentCount := 0

	var addComment func(c reddrixComment, fallbackRootID, fallbackSub, fallbackPostURL string, depth int, perPostRemaining *int)
	addComment = func(c reddrixComment, fallbackRootID, fallbackSub, fallbackPostURL string, depth int, perPostRemaining *int) {
		if (maxComments > 0 && commentCount >= maxComments) || (perPostRemaining != nil && *perPostRemaining <= 0) {
			return
		}
		if maxComments == 0 && commentsPerPost == 0 && len(out.Posts) > 0 && len(out.Comments) == 0 {
			return
		}
		effectiveDepth := c.Depth
		if effectiveDepth <= 0 {
			effectiveDepth = depth
		}
		if maxDepth > 0 && effectiveDepth > maxDepth {
			skipped++
			return
		}

		rawURL := c.Permalink
		if rawURL == "" {
			rawURL = c.URL
		}
		if strings.HasPrefix(rawURL, "/") {
			rawURL = "https://www.reddit.com" + rawURL
		}
		if rawURL == "" {
			rawURL = fallbackPostURL
		}
		validURL, err := security.ValidateHTTPURL(rawURL)
		if err != nil {
			skipped++
			return
		}

		body := truncateRunes(strings.TrimSpace(security.SanitizeTerminal(c.Body)), defaultMaxExcerpt)
		if body == "" {
			skipped++
			return
		}

		sub := strings.TrimSpace(security.SanitizeTerminal(c.Subreddit))
		if sub == "" {
			sub = fallbackSub
		}
		rootID := strings.TrimSpace(c.RootID)
		if rootID == "" {
			rootID = fallbackRootID
		}
		parentID := strings.TrimSpace(c.ParentID)

		var itemIDPtr, parentPtr, rootPtr, subPtr *string
		if id := strings.TrimSpace(c.ID); id != "" {
			itemIDPtr = strPtr(id)
		}
		if parentID != "" {
			parentPtr = strPtr(parentID)
		}
		if rootID != "" {
			rootPtr = strPtr(rootID)
		}
		if sub != "" {
			subPtr = strPtr(sub)
		}

		eng := map[string]int{}
		if c.Score != 0 {
			eng["score"] = c.Score
		}

		sources = append(sources, model.Source{
			Provider:          model.ProviderReddit,
			AdapterSlug:       redditLocalSlug,
			AdapterBackend:    backend,
			AdapterVersion:    strPtr(version),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    itemIDPtr,
			CanonicalURL:      validURL,
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       body,
			PublishedAt:       parseRedditTime(c.CreatedAt, c.CreatedUTC),
			RetrievedAt:       retrievedAt,
			EvidenceKind:      model.EvidenceKindRedditComment,
			ParentProviderID:  parentPtr,
			RootProviderID:    rootPtr,
			ReplyDepth:        intPtr(effectiveDepth),
			Community:         subPtr,
			Engagement:        eng,
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   scope,
		})
		commentCount++
		if perPostRemaining != nil {
			*perPostRemaining--
		}

		for _, reply := range c.Replies {
			addComment(reply, rootID, sub, validURL, effectiveDepth+1, perPostRemaining)
		}
	}

	postCount := 0
	for idx, p := range out.Posts {
		if maxPosts > 0 && postCount >= maxPosts {
			break
		}
		rawURL := p.Permalink
		if rawURL == "" {
			rawURL = p.URL
		}
		if strings.HasPrefix(rawURL, "/") {
			rawURL = "https://www.reddit.com" + rawURL
		}
		validURL, err := security.ValidateHTTPURL(rawURL)
		if err != nil {
			skipped++
			continue
		}

		title := strings.TrimSpace(security.SanitizeTerminal(p.Title))
		bodyRaw := p.Body
		if bodyRaw == "" {
			bodyRaw = p.Selftext
		}
		body := truncateRunes(strings.TrimSpace(security.SanitizeTerminal(bodyRaw)), defaultMaxExcerpt)
		if title == "" && body == "" {
			skipped++
			continue
		}

		sub := strings.TrimSpace(security.SanitizeTerminal(p.Subreddit))
		postID := strings.TrimSpace(p.ID)
		var itemIDPtr, rootPtr, titlePtr, subPtr *string
		if postID != "" {
			itemIDPtr = strPtr(postID)
			rootPtr = strPtr(postID)
		}
		if title != "" {
			titlePtr = strPtr(title)
		}
		if sub != "" {
			subPtr = strPtr(sub)
		}

		eng := map[string]int{}
		if p.Score != 0 {
			eng["score"] = p.Score
		}
		if p.NumComments != 0 {
			eng["num_comments"] = p.NumComments
		}

		sources = append(sources, model.Source{
			Provider:          model.ProviderReddit,
			AdapterSlug:       redditLocalSlug,
			AdapterBackend:    backend,
			AdapterVersion:    strPtr(version),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    itemIDPtr,
			CanonicalURL:      validURL,
			LinkKind:          model.LinkOriginal,
			Title:             titlePtr,
			BodyExcerpt:       body,
			PublishedAt:       parseRedditTime(p.CreatedAt, p.CreatedUTC),
			RetrievedAt:       retrievedAt,
			EvidenceKind:      model.EvidenceKindRedditPost,
			RootProviderID:    rootPtr,
			ReplyDepth:        intPtr(0),
			Community:         subPtr,
			Engagement:        eng,
			ProviderRank:      intPtr(idx + 1),
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   scope,
		})
		postCount++

		if commentsPerPost > 0 {
			rem := commentsPerPost
			for _, c := range p.Comments {
				addComment(c, postID, sub, validURL, 1, &rem)
			}
		}
	}

	// Top-level flat comments array (used by thread enrichment outputs).
	for _, c := range out.Comments {
		if maxComments > 0 && commentCount >= maxComments {
			break
		}
		addComment(c, c.RootID, c.Subreddit, "", 1, nil)
	}

	return sources, skipped
}

func classifyReddrixError(err error, stdout []byte, ctxErr error) *TypedAdapterError {
	if errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return &TypedAdapterError{
			Code:      "timeout",
			Message:   "reddrix timed out",
			Block:     false,
			Retryable: true,
			Err:       err,
		}
	}
	if errors.Is(err, exec.ErrNotFound) {
		return &TypedAdapterError{
			Code:      "init_failed",
			Message:   "optional external helper 'reddrix' not found on PATH",
			Block:     true,
			Retryable: false,
			Err:       err,
		}
	}

	combined := strings.ToLower(security.SanitizeTerminal(err.Error() + " " + string(stdout)))
	switch {
	case strings.Contains(combined, "403") || strings.Contains(combined, "forbidden"):
		return &TypedAdapterError{
			Code:      "403",
			Message:   "Reddit/reddrix blocked (HTTP 403); opening circuit breaker",
			Block:     true,
			Retryable: false,
			Err:       err,
		}
	case strings.Contains(combined, "cloudflare") || strings.Contains(combined, "challenge") || strings.Contains(combined, "captcha"):
		return &TypedAdapterError{
			Code:      "403",
			Message:   "Reddit/reddrix hit Cloudflare/anti-bot challenge; opening circuit breaker",
			Block:     true,
			Retryable: false,
			Err:       err,
		}
	case strings.Contains(combined, "429") || strings.Contains(combined, "rate limit") || strings.Contains(combined, "too many requests"):
		return &TypedAdapterError{
			Code:      "429",
			Message:   "Reddit/reddrix rate limited (HTTP 429); opening circuit breaker",
			Block:     true,
			Retryable: false,
			Err:       err,
		}
	case strings.Contains(combined, "init") || strings.Contains(combined, "not installed") || strings.Contains(combined, "module not found"):
		return &TypedAdapterError{
			Code:      "init_failed",
			Message:   "reddrix failed to initialize; opening circuit breaker",
			Block:     true,
			Retryable: false,
			Err:       err,
		}
	default:
		return &TypedAdapterError{
			Code:      "network",
			Message:   truncateRunes(security.SanitizeTerminal(err.Error()), 300),
			Block:     false,
			Retryable: true,
			Err:       err,
		}
	}
}

func parseRedditTime(iso string, unixSec float64) *time.Time {
	if ts := parseFlexibleTime(iso); ts != nil {
		return ts
	}
	if unixSec > 0 {
		t := time.Unix(int64(unixSec), 0).UTC()
		return &t
	}
	return nil
}

// HealthCheck checks whether the optional reddrix helper is installed and responsive.
func (a *RedditLocalAdapter) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	now := a.now()
	start := time.Now()
	run := model.SmokeTestRun{
		ID:          newSmokeID(redditLocalSlug, now),
		AdapterSlug: redditLocalSlug,
		Backend:     a.backendName(),
		StartedAt:   now,
	}

	bin := a.Binary
	if bin == "" {
		bin = defaultReddrix
	}
	path, err := a.Runner.LookPath(bin)
	if err != nil {
		tErr := &TypedAdapterError{
			Code:    "init_failed",
			Message: "optional external helper 'reddrix' not installed on PATH (Reddit is best_effort)",
			Block:   true,
			Err:     err,
		}
		run.Result = "fail"
		run.Detail = tErr.Message
		run.ElapsedMS = time.Since(start).Milliseconds()
		return run, tErr
	}

	reqCtx, cancel := withBoundedTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := a.Runner.Run(reqCtx, bin, "--version")
	run.ElapsedMS = time.Since(start).Milliseconds()
	if err != nil {
		tErr := classifyReddrixError(err, out, reqCtx.Err())
		run.Result = "fail"
		run.Detail = tErr.Message
		return run, tErr
	}

	ver := strings.TrimSpace(security.SanitizeTerminal(string(out)))
	run.Result = "ok"
	if ver != "" {
		run.Detail = fmt.Sprintf("reddrix available at %s (%s); stealth=%s", path, truncateRunes(ver, 80), a.Stealth)
	} else {
		run.Detail = fmt.Sprintf("reddrix available at %s; stealth=%s", path, a.Stealth)
	}
	return run, nil
}

func (a *RedditLocalAdapter) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}
