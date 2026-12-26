package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

// Only support public post listings. No comment expansion or anonymous fallback.
type redditOAuthAdapter struct {
	client *http.Client
	scope  model.PermissionScope
}

func (a *redditOAuthAdapter) Meta() model.AdapterMeta {
	return model.AdapterMeta{Slug: redditLocalSlug, Provider: model.ProviderReddit, Backend: config.RedditBackendOAuth,
		Version: VersionRedditLocal, AvailabilityClass: model.AvailabilityBestEffort, SupportsSearch: true, Notes: "Approved Reddit OAuth search · public posts only"}
}

// RedditOAuthConfigured checks presence only. Credentials never enter TOML or diagnostics.
func RedditOAuthConfigured() bool {
	return strings.TrimSpace(os.Getenv("REDDIT_ACCESS_TOKEN")) != "" && strings.TrimSpace(os.Getenv("REDDIT_USER_AGENT")) != ""
}

func (a *redditOAuthAdapter) disabledReason() string {
	if !a.scope.Collect {
		return "Reddit OAuth requires explicit collection permission"
	}
	if !RedditOAuthConfigured() {
		return "set REDDIT_ACCESS_TOKEN and REDDIT_USER_AGENT for approved Reddit access"
	}
	return ""
}

func (a *redditOAuthAdapter) HealthCheck(context.Context) (model.SmokeTestRun, error) {
	now := time.Now()
	run := model.SmokeTestRun{ID: newSmokeID(redditLocalSlug, now), AdapterSlug: redditLocalSlug, Backend: config.RedditBackendOAuth, StartedAt: now, Result: "partial", Detail: "OAuth configured · token validity checked at search time"}
	if why := a.disabledReason(); why != "" {
		run.Detail = "unsupported_by_config: " + why
	}
	return run, nil
}

func (a *redditOAuthAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (st model.ProviderStatus, err error) {
	start := time.Now()
	st = model.ProviderStatus{Provider: model.ProviderReddit, AdapterSlug: redditLocalSlug, AdapterBackend: config.RedditBackendOAuth, Stage: "search", AvailabilityClass: model.AvailabilityBestEffort, CircuitState: model.CircuitClosed, CostUSD: zeroMicroUSD(), CostState: model.CostZeroLocal}
	defer func() {
		st.ElapsedMS = time.Since(start).Milliseconds()
		if err != nil {
			st.State = model.ProviderDegraded
			if errors.Is(err, context.DeadlineExceeded) {
				st.State = model.ProviderTimeout
			}
			if errors.Is(err, context.Canceled) {
				st.State = model.ProviderCancelled
			}
			st.ErrorCode = strPtr(errorCode(err))
			st.DegradedReason = strPtr(err.Error())
		}
		if emit != nil {
			emit(model.AdapterEvent{Status: &st})
		}
	}()
	if why := a.disabledReason(); why != "" {
		st.State = model.ProviderUnsupportedByConfig
		st.ErrorCode = strPtr("unsupported_by_config")
		st.DegradedReason = strPtr(why)
		return st, nil
	}
	limit := limits.RedditDistinctPosts
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 25)
	tr := req.TimeRange
	if !tr.Valid() {
		tr = model.TimeRangeAll
	}
	st.FiltersApplied = map[string]any{"limit": limit, "time_range": string(tr), "type": "link"}
	q := url.Values{"q": {req.Query}, "sort": {"relevance"}, "type": {"link"}, "t": {string(tr)}, "limit": {strconv.Itoa(limit)}, "raw_json": {"1"}}
	ctx, cancel := withBoundedTimeout(ctx, defaultHTTPTimeout)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://oauth.reddit.com/search?"+q.Encode(), nil)
	if err != nil {
		return st, err
	}
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(os.Getenv("REDDIT_ACCESS_TOKEN")))
	r.Header.Set("User-Agent", strings.TrimSpace(os.Getenv("REDDIT_USER_AGENT")))
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		return st, &TypedAdapterError{Code: "network_error", Message: "Reddit OAuth request failed"}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return st, &TypedAdapterError{Code: "401", Block: true, Message: "Reddit rejected the access token. Check expiry and permissions."}
	}
	if resp.StatusCode != http.StatusOK {
		return st, httpStatusToTypedError("Reddit OAuth", resp.StatusCode)
	}
	body, err := readBoundedBody(resp.Body, defaultMaxBodyBytes)
	if err != nil {
		return st, &TypedAdapterError{Code: "invalid_response", Message: "Could not read Reddit listing"}
	}
	var listing struct {
		Data struct {
			Children []struct {
				Kind string
				Data struct {
					reddrixPost
					SubredditType string `json:"subreddit_type"`
				}
			}
		}
	}
	if json.Unmarshal(body, &listing) != nil || listing.Data.Children == nil {
		return st, &TypedAdapterError{Code: "invalid_response", Message: "Expected a Reddit post listing"}
	}
	var out reddrixOutput
	for _, child := range listing.Data.Children {
		post := child.Data.reddrixPost
		if child.Kind != "t3" || child.Data.SubredditType != "public" || !strings.HasPrefix(post.Permalink, "/r/") || post.ID == "" {
			st.SkippedCount++
			continue
		}
		out.Posts = append(out.Posts, post)
		if len(out.Posts) >= limit {
			break
		}
	}
	sources, skipped := normalizeReddit(out, config.RedditBackendOAuth, limit, 0, 0, 0, time.Now())
	st.SkippedCount += skipped
	st.State = model.ProviderOK
	st.ResultCount = len(sources)
	for i := range sources {
		sources[i].PermissionScope = a.scope
		if emit != nil {
			emit(model.AdapterEvent{Source: &sources[i]})
		}
	}
	return st, nil
}
