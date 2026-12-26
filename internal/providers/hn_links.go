package providers

import (
	"context"
	"encoding/json"
	"errors"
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

// hnLinks discovers links in public Hacker News submissions. The title belongs
// to the submission. It is not a quotation or a native social search result.
type hnLinks struct {
	provider model.Provider
	client   *http.Client
	scope    model.PermissionScope
	fx       *XLocalAdapter
}

func newHNLinks(cfg config.Config, p model.Provider, client *http.Client) *hnLinks {
	a := &hnLinks{provider: p, client: client, scope: cfg.Permissions[p]}
	if p == model.ProviderX {
		a.fx = NewXLocalAdapter(cfg.Adapters, client)
	}
	return a
}

func (a *hnLinks) Meta() model.AdapterMeta {
	slug, version := redditLocalSlug, VersionRedditLocal
	if a.provider == model.ProviderX {
		slug, version = xLocalSlug, VersionXLocal
	}
	return model.AdapterMeta{Slug: slug, Version: version, Provider: a.provider, Backend: config.SocialBackendHNLinks,
		AvailabilityClass: model.AvailabilityBestEffort, SupportsSearch: true, Notes: "Hacker News submission titles and links only. Search dates refer to submission times."}
}

type hnHit struct {
	Title     string
	URL       string
	Submitted int64 `json:"created_at_i"`
}

var redditDiscussion = regexp.MustCompile("(?i)^/r/[a-z0-9_]+/comments/([a-z0-9]+)(/|$)")

// Only allow direct discussion links. Do not follow arbitrary HN URLs.
func (a *hnLinks) target(raw string) (id, link string) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", ""
	}
	if a.provider == model.ProviderX {
		id = xPostURLID(raw)
		if id == "" {
			return "", ""
		}
		return id, "https://x.com" + u.EscapedPath()
	}
	switch strings.ToLower(u.Host) {
	case "reddit.com", "www.reddit.com", "old.reddit.com", "np.reddit.com", "new.reddit.com":
		if match := redditDiscussion.FindStringSubmatch(u.EscapedPath()); len(match) > 1 {
			return strings.ToLower(match[1]), "https://www.reddit.com" + strings.TrimSuffix(match[0], "/") + "/"
		}
	}
	return "", ""
}

func (a *hnLinks) lookup(ctx context.Context, query, domain string, since time.Time, limit int) ([]hnHit, error) {
	params := url.Values{"query": {domain + " " + query}, "tags": {"story"}, "hitsPerPage": {strconv.Itoa(limit)},
		"restrictSearchableAttributes": {"title,url"}, "attributesToRetrieve": {"title,url,created_at_i"}, "attributesToHighlight": {""}}
	if !since.IsZero() {
		params.Set("numericFilters", "created_at_i>="+strconv.FormatInt(since.Unix(), 10))
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://hn.algolia.com/api/v1/search?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", defaultUserAgent)
	r.Header.Set("Accept", "application/json")
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &TypedAdapterError{Code: "network_error", Message: "Hacker News search could not be reached"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpStatusToTypedError("Hacker News search", resp.StatusCode)
	}
	raw, err := readBoundedBody(resp.Body, defaultMaxBodyBytes)
	var data struct{ Hits []hnHit }
	if err != nil || json.Unmarshal(raw, &data) != nil || data.Hits == nil {
		return nil, &TypedAdapterError{Code: "invalid_response", Message: "Expected a Hacker News search listing"}
	}
	return data.Hits, nil
}

func (a *hnLinks) domains() []string {
	if a.provider == model.ProviderX {
		return []string{"twitter.com", "x.com"}
	}
	return []string{"reddit.com"}
}

func (a *hnLinks) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (st model.ProviderStatus, err error) {
	start := time.Now()
	meta := a.Meta()
	st = model.ProviderStatus{Provider: a.provider, AdapterSlug: meta.Slug, AdapterBackend: meta.Backend, Stage: "search", AvailabilityClass: meta.AvailabilityClass,
		CircuitState: model.CircuitClosed, CostUSD: zeroMicroUSD(), CostState: model.CostZeroLocal}
	defer func() {
		st.ElapsedMS = time.Since(start).Milliseconds()
		if err != nil {
			st.ErrorCode = strPtr(errorCode(err))
			st.DegradedReason = strPtr(err.Error())
			st.State = model.ProviderDegraded
			switch {
			case errors.Is(err, context.Canceled):
				st.State = model.ProviderCancelled
			case st.ResultCount > 0:
				st.State = model.ProviderPartial
			case errors.Is(err, context.DeadlineExceeded):
				st.State = model.ProviderTimeout
			}
		}
		if emit != nil {
			emit(model.AdapterEvent{Status: &st})
		}
	}()
	if !a.scope.Collect {
		st.State = model.ProviderDisabled
		st.DegradedReason = strPtr("Collection disabled in config")
		return st, nil
	}
	ctx, cancel := withBoundedTimeout(ctx, defaultHTTPTimeout)
	defer cancel()
	if a.fx != nil && xPostURLID(req.Query) != "" {
		src, status, fetchErr := a.fx.FetchTweet(ctx, xPostURLID(req.Query))
		if fetchErr == nil && emit != nil {
			src.PermissionScope = a.scope
			src.Upstream = strPtr("FxTwitter")
			emit(model.AdapterEvent{Source: &src})
		}
		return status, fetchErr
	}
	limit := limits.RedditDistinctPosts
	if a.provider == model.ProviderX {
		limit = limits.XItems
	}
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 25)
	since, _ := trendsRangeBounds(start, req.TimeRange)
	st.FiltersApplied = map[string]any{"index": "Hacker News", "date_field": "submission", "time_range": string(req.TimeRange), "limit": limit}
	seen := map[string]bool{}
	for _, domain := range a.domains() {
		hits, lookupErr := a.lookup(ctx, req.Query, domain, since, min(100, limit*3))
		if lookupErr != nil {
			return st, lookupErr
		}
		for _, hit := range hits {
			id, link := a.target(hit.URL)
			title := truncateRunes(strings.Join(strings.Fields(security.SanitizeTerminal(hit.Title)), " "), 300)
			if id == "" || seen[id] || title == "" || (!since.IsZero() && hit.Submitted < since.Unix()) {
				continue
			}
			seen[id] = true
			st.ResultCount++
			src := model.Source{Provider: a.provider, AdapterSlug: meta.Slug, AdapterBackend: meta.Backend, AdapterVersion: strPtr(meta.Version),
				Upstream: strPtr("HN index"), ProviderItemID: strPtr(id), AvailabilityClass: meta.AvailabilityClass, LinkKind: model.LinkOriginal,
				CanonicalURL: link, Title: strPtr(title), BodyExcerpt: "Hacker News link title: " + title, RetrievedAt: start.UTC(),
				EvidenceKind: model.EvidenceKindSERPSnippet, EvidenceLabel: model.EvidenceSearchSnippet, ProviderRank: intPtr(st.ResultCount), PermissionScope: a.scope}
			if emit != nil {
				emit(model.AdapterEvent{Source: &src})
			}
			if st.ResultCount == limit {
				break
			}
		}
		if st.ResultCount == limit {
			break
		}
	}
	st.State = model.ProviderOK
	return st, nil
}

func (a *hnLinks) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	now := time.Now()
	meta := a.Meta()
	run := model.SmokeTestRun{ID: newSmokeID(meta.Slug, now), AdapterSlug: meta.Slug, Backend: meta.Backend, StartedAt: now, Result: "partial", Detail: "Collection disabled"}
	if !a.scope.Collect {
		return run, nil
	}
	ctx, cancel := withBoundedTimeout(ctx, defaultHTTPTimeout)
	defer cancel()
	hits, err := a.lookup(ctx, "linux", a.domains()[0], time.Time{}, 5)
	run.ElapsedMS = time.Since(now).Milliseconds()
	if err != nil {
		run.Result = "fail"
		run.Detail = err.Error()
		return run, err
	}
	run.Detail = "Hacker News search reachable, no matching post links in sample"
	for _, hit := range hits {
		if id, _ := a.target(hit.URL); id != "" {
			run.Result = "ok"
			run.Detail = "Hacker News link index reachable (limited coverage)"
			break
		}
	}
	return run, nil
}
