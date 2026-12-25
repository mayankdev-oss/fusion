package providers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

// DemoScenario selects which deterministic zero-network fixture profile to return (BR-9).
type DemoScenario string

const (
	DemoScenarioDefault        DemoScenario = "default"
	DemoScenarioDegradedReddit DemoScenario = "degraded_reddit_403"
	DemoScenarioXUnsupported   DemoScenario = "x_unsupported_by_config"
	DemoScenarioLowTrends      DemoScenario = "low_volume_trends"
)

// DemoAdapter serves realistic synthetic fixtures for a single provider with zero network access.
type DemoAdapter struct {
	Provider model.Provider
	Scenario DemoScenario
	Now      func() time.Time
}

// BuildDemoRegistryWithScenario constructs a zero-network Registry for scenario (BR-9).
func BuildDemoRegistryWithScenario(scenario DemoScenario) *Registry {
	reg := NewRegistry()
	for _, p := range []model.Provider{
		model.ProviderReddit,
		model.ProviderX,
		model.ProviderGoogle,
		model.ProviderTopicTrends,
	} {
		reg.Register(p, &DemoAdapter{
			Provider: p,
			Scenario: scenario,
		})
	}
	return reg
}

// Meta returns static metadata for the demo fixture adapter.
func (d *DemoAdapter) Meta() model.AdapterMeta {
	switch d.Provider {
	case model.ProviderReddit:
		return model.AdapterMeta{
			Slug:                 redditLocalSlug,
			Provider:             model.ProviderReddit,
			Backend:              "reddrix:adaptive",
			Version:              VersionRedditLocal,
			AvailabilityClass:    model.AvailabilityBestEffort,
			SupportsSearch:       true,
			SupportsThreadEnrich: true,
			Notes:                "Synthetic demo fixture (zero network, BR-9).",
		}
	case model.ProviderX:
		return model.AdapterMeta{
			Slug:                 xLocalSlug,
			Provider:             model.ProviderX,
			Backend:              "fxtwitter",
			Version:              VersionXLocal,
			AvailabilityClass:    model.AvailabilityBestEffort,
			SupportsSearch:       d.Scenario != DemoScenarioXUnsupported,
			SupportsThreadEnrich: false,
			Notes:                "Synthetic demo fixture (zero network, BR-9).",
		}
	case model.ProviderGoogle:
		return model.AdapterMeta{
			Slug:                 searXNGSlug,
			Provider:             model.ProviderGoogle,
			Backend:              searXNGBackend,
			Version:              VersionSearXNG,
			AvailabilityClass:    model.AvailabilityReliable,
			SupportsSearch:       true,
			SupportsThreadEnrich: false,
			Notes:                "Synthetic demo fixture (zero network, BR-9).",
		}
	default:
		return model.AdapterMeta{
			Slug:                 trendsLocalSlug,
			Provider:             model.ProviderTopicTrends,
			Backend:              trendsExploreBackend,
			Version:              VersionTrendsLocal,
			AvailabilityClass:    model.AvailabilityBestEffort,
			SupportsSearch:       true,
			SupportsThreadEnrich: false,
			Notes:                "Synthetic demo fixture (zero network, BR-9).",
		}
	}
}

// Search emits deterministic synthetic sources/trends/status without touching the network.
func (d *DemoAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	_ = ctx
	_ = limits
	now := d.now()
	query := strings.TrimSpace(req.Query)
	if query == "" {
		query = "Go TUI frameworks"
	}

	switch d.Provider {
	case model.ProviderReddit:
		return d.searchReddit(query, now, emit)
	case model.ProviderX:
		return d.searchX(query, now, emit)
	case model.ProviderGoogle:
		return d.searchGoogle(query, now, emit)
	case model.ProviderTopicTrends:
		return d.searchTrends(req, query, now, emit)
	default:
		return model.ProviderStatus{
			Provider:          d.Provider,
			AdapterSlug:       "demo",
			AdapterBackend:    "fixture",
			Stage:             "search",
			State:             model.ProviderDisabled,
			AvailabilityClass: model.AvailabilityBestEffort,
			CircuitState:      model.CircuitClosed,
			CostUSD:           zeroMicroUSD(),
			CostState:         model.CostZeroLocal,
		}, nil
	}
}

func (d *DemoAdapter) searchReddit(query string, now time.Time, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	status := model.ProviderStatus{
		Provider:          model.ProviderReddit,
		AdapterSlug:       redditLocalSlug,
		AdapterBackend:    "reddrix:adaptive",
		Stage:             "search",
		State:             model.ProviderOK,
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied:    map[string]any{"demo": true, "stealth": "adaptive"},
	}

	if d.Scenario == DemoScenarioDegradedReddit {
		tErr := &TypedAdapterError{
			Code:    "403",
			Message: "Reddit/reddrix blocked (HTTP 403); simulated demo degradation",
			Block:   true,
		}
		status.State = model.ProviderDegraded
		status.ErrorCode = strPtr(tErr.Code)
		status.DegradedReason = strPtr(tErr.Message)
		status.CircuitState = model.CircuitOpen
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, tErr
	}

	scope := security.DemoPermissionScope()
	ver := VersionRedditLocal
	sources := []model.Source{
		{
			Provider:          model.ProviderReddit,
			AdapterSlug:       redditLocalSlug,
			AdapterBackend:    "reddrix:adaptive",
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("t3_demo_post_1"),
			CanonicalURL:      "https://www.reddit.com/r/golang/comments/demo1/terminal_ui_libraries/",
			LinkKind:          model.LinkOriginal,
			Title:             strPtr(fmt.Sprintf("Experiences building %s with zero-auth local tools", query)),
			BodyExcerpt:       "We tested local-first terminal workflows on mid-range laptops. Startup stayed fast with pure-Go SQLite and zero daemon overhead.",
			PublishedAt:       timePtr(now.Add(-48 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindRedditPost,
			RootProviderID:    strPtr("t3_demo_post_1"),
			ReplyDepth:        intPtr(0),
			Community:         strPtr("golang"),
			Engagement:        map[string]int{"score": 142, "num_comments": 38},
			ProviderRank:      intPtr(1),
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   scope,
			IsDemo:            true,
		},
		{
			Provider:          model.ProviderReddit,
			AdapterSlug:       redditLocalSlug,
			AdapterBackend:    "reddrix:adaptive",
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("t1_demo_c1"),
			CanonicalURL:      "https://www.reddit.com/r/golang/comments/demo1/terminal_ui_libraries/c1/",
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       "The Elm architecture makes keyboard focus predictable, though wide-vs-narrow terminal resizing still takes careful testing.",
			PublishedAt:       timePtr(now.Add(-40 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindRedditComment,
			ParentProviderID:  strPtr("t3_demo_post_1"),
			RootProviderID:    strPtr("t3_demo_post_1"),
			ReplyDepth:        intPtr(1),
			Community:         strPtr("golang"),
			Engagement:        map[string]int{"score": 57},
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   scope,
			IsDemo:            true,
		},
		{
			Provider:          model.ProviderReddit,
			AdapterSlug:       redditLocalSlug,
			AdapterBackend:    "reddrix:adaptive",
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("t1_demo_c2"),
			CanonicalURL:      "https://www.reddit.com/r/golang/comments/demo1/terminal_ui_libraries/c2/",
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       "Agree on predictable state updates, but watch out for memory growth if you render unbounded chat logs without virtualization.",
			PublishedAt:       timePtr(now.Add(-36 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindRedditComment,
			ParentProviderID:  strPtr("t1_demo_c1"),
			RootProviderID:    strPtr("t3_demo_post_1"),
			ReplyDepth:        intPtr(2),
			Community:         strPtr("golang"),
			Engagement:        map[string]int{"score": 29},
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   scope,
			IsDemo:            true,
		},
		{
			Provider:          model.ProviderReddit,
			AdapterSlug:       redditLocalSlug,
			AdapterBackend:    "reddrix:adaptive",
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("t1_demo_orphan"),
			CanonicalURL:      "https://www.reddit.com/r/golang/comments/demo1/terminal_ui_libraries/orphan/",
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       "That's a fair counterpoint on cold-start latency—our team saw similar delays until we cached the local model in RAM.",
			PublishedAt:       timePtr(now.Add(-30 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindRedditComment,
			// Intentionally missing parent to exercise "context unavailable" handling.
			ParentProviderID: strPtr("t1_deleted_parent_missing"),
			RootProviderID:   strPtr("t3_demo_post_1"),
			ReplyDepth:       intPtr(2),
			Community:        strPtr("golang"),
			Engagement:       map[string]int{"score": 14},
			EvidenceLabel:    model.EvidenceCommunityAnecdote,
			PermissionScope:  scope,
			IsDemo:           true,
		},
	}

	for i := range sources {
		if emit != nil {
			s := sources[i]
			emit(model.AdapterEvent{Source: &s})
		}
	}
	status.ResultCount = len(sources)
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

func (d *DemoAdapter) searchX(query string, now time.Time, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	status := model.ProviderStatus{
		Provider:          model.ProviderX,
		AdapterSlug:       xLocalSlug,
		AdapterBackend:    "fxtwitter",
		Stage:             "search",
		State:             model.ProviderOK,
		AvailabilityClass: model.AvailabilityBestEffort,
		CircuitState:      model.CircuitClosed,
		CostUSD:           zeroMicroUSD(),
		CostState:         model.CostZeroLocal,
		FiltersApplied:    map[string]any{"demo": true, "browser_fallback": false},
	}

	if d.Scenario == DemoScenarioXUnsupported {
		status.State = model.ProviderUnsupportedByConfig
		status.ErrorCode = strPtr("unsupported_by_config")
		status.DegradedReason = strPtr(xSearchUnsupportedMsg)
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, nil
	}

	scope := security.DemoPermissionScope()
	ver := VersionXLocal
	sources := []model.Source{
		{
			Provider:          model.ProviderX,
			AdapterSlug:       xLocalSlug,
			AdapterBackend:    "fxtwitter",
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityReliable,
			ProviderItemID:    strPtr("1900000000000000101"),
			CanonicalURL:      "https://x.com/devbuilder/status/1900000000000000101",
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       fmt.Sprintf("Quick benchmark note on %s: single-binary builds and explicit degraded-mode status beat silent retries every time.", query),
			PublishedAt:       timePtr(now.Add(-20 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindXPost,
			RootProviderID:    strPtr("1900000000000000101"),
			ReplyDepth:        intPtr(0),
			Community:         strPtr("@devbuilder"),
			Engagement:        map[string]int{"likes": 88, "retweets": 19, "replies": 7},
			ProviderRank:      intPtr(1),
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   scope,
			IsDemo:            true,
		},
		{
			Provider:          model.ProviderX,
			AdapterSlug:       xLocalSlug,
			AdapterBackend:    "fxtwitter",
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("1900000000000000102"),
			CanonicalURL:      "https://x.com/skeptic_eng/status/1900000000000000102",
			LinkKind:          model.LinkOriginal,
			BodyExcerpt:       "Disagree slightly: small 4B local models still struggle with multi-hop synthesis compared to larger cloud models, so citation checks are mandatory.",
			PublishedAt:       timePtr(now.Add(-18 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindXReply,
			ParentProviderID:  strPtr("1900000000000000101"),
			RootProviderID:    strPtr("1900000000000000101"),
			ReplyDepth:        intPtr(1),
			Community:         strPtr("@skeptic_eng"),
			Engagement:        map[string]int{"likes": 41, "retweets": 4, "replies": 2},
			ProviderRank:      intPtr(2),
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   scope,
			IsDemo:            true,
		},
	}

	for i := range sources {
		if emit != nil {
			s := sources[i]
			emit(model.AdapterEvent{Source: &s})
		}
	}
	status.ResultCount = len(sources)
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

func (d *DemoAdapter) searchGoogle(query string, now time.Time, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	scope := security.DemoPermissionScope()
	ver := VersionSearXNG
	allSources := []model.Source{
		{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       searXNGSlug,
			AdapterBackend:    searXNGBackend,
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityReliable,
			Upstream:          strPtr("google"),
			CanonicalURL:      "https://docs.searxng.org/",
			LinkKind:          model.LinkOriginal,
			Title:             strPtr("SearXNG Documentation — Self-hosted metasearch engine"),
			BodyExcerpt:       "SearXNG aggregates results from 70+ upstream search engines with JSON output support and configurable rate limiting.",
			PublishedAt:       timePtr(now.Add(-72 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			Engagement:        map[string]int{},
			ProviderRank:      intPtr(1),
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   scope,
			IsDemo:            true,
		},
		{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       searXNGSlug,
			AdapterBackend:    searXNGBackend,
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityReliable,
			Upstream:          strPtr("bing"),
			CanonicalURL:      "https://example.org/local-first-research-guide",
			LinkKind:          model.LinkOriginal,
			Title:             strPtr(fmt.Sprintf("Guide to %s in 2026", query)),
			BodyExcerpt:       "Comparing local-first CLI tools, pure-Go SQLite persistence, and honest citation verification pipelines.",
			PublishedAt:       timePtr(now.Add(-96 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			Engagement:        map[string]int{},
			ProviderRank:      intPtr(2),
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   scope,
			IsDemo:            true,
		},
		{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       searXNGSlug,
			AdapterBackend:    searXNGBackend,
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityReliable,
			Upstream:          strPtr("duckduckgo"),
			CanonicalURL:      "https://example.net/citation-validation-patterns",
			LinkKind:          model.LinkOriginal,
			Title:             strPtr("Citation Validation Patterns for Local LLMs"),
			BodyExcerpt:       "Strict JSON schemas paired with a single bounded repair call keep smaller local models from emitting invented IDs.",
			PublishedAt:       timePtr(now.Add(-120 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			Engagement:        map[string]int{},
			ProviderRank:      intPtr(3),
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   scope,
			IsDemo:            true,
		},
		{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       searXNGSlug,
			AdapterBackend:    searXNGBackend,
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityReliable,
			Upstream:          strPtr("google"),
			CanonicalURL:      "https://ollama.com/",
			LinkKind:          model.LinkOriginal,
			Title:             strPtr("Ollama — Local model runtime"),
			BodyExcerpt:       "Run open models locally with an OpenAI-compatible HTTP endpoint on localhost:11434.",
			PublishedAt:       timePtr(now.Add(-144 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			Engagement:        map[string]int{},
			ProviderRank:      intPtr(4),
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   scope,
			IsDemo:            true,
		},
		{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       searXNGSlug,
			AdapterBackend:    searXNGBackend,
			AdapterVersion:    strPtr(ver),
			AvailabilityClass: model.AvailabilityReliable,
			Upstream:          strPtr("bing"),
			CanonicalURL:      "https://sqlite.org/wal.html",
			LinkKind:          model.LinkOriginal,
			Title:             strPtr("SQLite Write-Ahead Logging"),
			BodyExcerpt:       "WAL mode improves concurrency for local desktop and CLI applications storing metadata and caches.",
			PublishedAt:       timePtr(now.Add(-200 * time.Hour)),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			Engagement:        map[string]int{},
			ProviderRank:      intPtr(5),
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   scope,
			IsDemo:            true,
		},
	}

	sources := allSources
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
		FiltersApplied:    map[string]any{"demo": true, "engines": []string{"google", "bing", "duckduckgo"}},
	}

	if d.Scenario == DemoScenarioLowTrends {
		sources = allSources[:3]
		status.State = model.ProviderPartial
		status.DegradedReason = strPtr("SearXNG returned 3 valid results (< 5); continuing without paid fallback")
	}

	for i := range sources {
		if emit != nil {
			s := sources[i]
			emit(model.AdapterEvent{Source: &s})
		}
	}
	status.ResultCount = len(sources)
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

func (d *DemoAdapter) searchTrends(req model.SearchRequest, query string, now time.Time, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	keyword := query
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
		FiltersApplied:    map[string]any{"demo": true, "keyword": keyword, "geo": geo},
	}

	if d.Scenario == DemoScenarioLowTrends {
		report := model.TopicTrendReport{
			Keyword:       keyword,
			Geo:           geo,
			RangeStart:    rangeStart,
			RangeEnd:      rangeEnd,
			SearchType:    "web",
			RetrievedAt:   now,
			Normalization: "relative_0_100",
			Timeline:      nil,
			DataStatus:    model.TrendDataInsufficient,
			ReportURL:     exploreURL,
			LinkKind:      model.LinkConstructedTrendsExplore,
		}
		if emit != nil {
			emit(model.AdapterEvent{Trend: &report})
		}
		status.State = model.ProviderPartial
		status.DegradedReason = strPtr("Simulated low-volume Trends report (insufficient data; unknown is not zero)")
		if emit != nil {
			emit(model.AdapterEvent{Status: &status})
		}
		return status, nil
	}

	partialTrue := true
	partialFalse := false
	report := model.TopicTrendReport{
		Keyword:       keyword,
		Geo:           geo,
		RangeStart:    rangeStart,
		RangeEnd:      rangeEnd,
		SearchType:    "web",
		RetrievedAt:   now,
		Normalization: "relative_0_100",
		Timeline: []model.TopicTrendPoint{
			{Timestamp: now.AddDate(0, 0, -28), Interest: intPtr(32), Partial: &partialFalse},
			{Timestamp: now.AddDate(0, 0, -21), Interest: intPtr(45), Partial: &partialFalse},
			{Timestamp: now.AddDate(0, 0, -14), Interest: nil, Partial: &partialTrue}, // unknown != 0
			{Timestamp: now.AddDate(0, 0, -7), Interest: intPtr(78), Partial: &partialFalse},
			{Timestamp: now.AddDate(0, 0, -1), Interest: intPtr(91), Partial: &partialTrue},
		},
		RelatedTop: []model.RelatedQuery{
			{Query: "local llm cli", Value: intPtr(100)},
			{Query: "searxng docker", Value: intPtr(64)},
		},
		RelatedRising: []model.RelatedQuery{
			{Query: "gemma3 4b ollama", Label: "+180%"},
		},
		DataStatus: model.TrendDataPartial,
		ReportURL:  exploreURL,
		LinkKind:   model.LinkConstructedTrendsExplore,
	}

	ver := VersionTrendsLocal
	src := model.Source{
		Provider:          model.ProviderTopicTrends,
		AdapterSlug:       trendsLocalSlug,
		AdapterBackend:    trendsExploreBackend,
		AdapterVersion:    strPtr(ver),
		AvailabilityClass: model.AvailabilityBestEffort,
		CanonicalURL:      exploreURL,
		LinkKind:          model.LinkConstructedTrendsExplore,
		Title:             strPtr(fmt.Sprintf("Google Trends (%s, %s, %s): %s", geo, trendsDateParam(tr), report.DataStatus, keyword)),
		BodyExcerpt:       formatTrendExcerpt(report),
		RetrievedAt:       now,
		EvidenceKind:      model.EvidenceKindTrendReport,
		Engagement:        map[string]int{},
		EvidenceLabel:     model.EvidenceNormalizedTrend,
		PermissionScope:   security.DemoPermissionScope(),
		IsDemo:            true,
	}

	if emit != nil {
		emit(model.AdapterEvent{Source: &src, Trend: &report})
	}
	status.ResultCount = 1
	status.State = model.ProviderPartial
	status.DegradedReason = strPtr("Simulated Trends timeline contains one unknown (nil) point; unknown is not zero")
	if emit != nil {
		emit(model.AdapterEvent{Status: &status})
	}
	return status, nil
}

// HealthCheck reports synthetic ok status (or fail for the degraded Reddit demo scenario).
func (d *DemoAdapter) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	_ = ctx
	now := d.now()
	meta := d.Meta()
	run := model.SmokeTestRun{
		ID:          newSmokeID(meta.Slug, now),
		AdapterSlug: meta.Slug,
		Backend:     meta.Backend,
		StartedAt:   now,
		Result:      "ok",
		Detail:      "demo fixture ready (no network)",
		ElapsedMS:   0,
	}
	if d.Provider == model.ProviderReddit && d.Scenario == DemoScenarioDegradedReddit {
		run.Result = "fail"
		run.Detail = "[403] simulated Reddit 403 degradation"
		return run, &TypedAdapterError{Code: "403", Message: run.Detail, Block: true}
	}
	return run, nil
}

// DemoTrendingNow returns synthetic Trending Now discovery entries requiring zero network (BR-9).
func DemoTrendingNow(geo string) []model.TrendingNowItem {
	if strings.TrimSpace(geo) == "" {
		geo = "IN"
	}
	geo = strings.ToUpper(strings.TrimSpace(geo))
	now := time.Now().UTC()
	return []model.TrendingNowItem{
		{
			Keyword:        "local LLM benchmarks",
			Geo:            geo,
			ObservedAt:     now,
			StartedAt:      timePtr(now.Add(-3 * time.Hour)),
			ReportedVolume: strPtr("20K+"),
			GrowthPct:      floatPtr(180),
			NewsLinks:      []string{"https://example.org/news/local-llm-benchmarks"},
			OriginalURL:    strPtr("https://trends.google.com/trends/explore?geo=" + geo + "&q=local+LLM+benchmarks"),
		},
		{
			Keyword:        "Go 1.26 release notes",
			Geo:            geo,
			ObservedAt:     now,
			StartedAt:      timePtr(now.Add(-5 * time.Hour)),
			ReportedVolume: strPtr("10K+"),
			GrowthPct:      floatPtr(120),
			NewsLinks:      []string{"https://example.org/news/go-126"},
			OriginalURL:    strPtr("https://trends.google.com/trends/explore?geo=" + geo + "&q=Go+1.26"),
		},
		{
			Keyword:        "SearXNG self-hosting",
			Geo:            geo,
			ObservedAt:     now,
			StartedAt:      timePtr(now.Add(-8 * time.Hour)),
			ReportedVolume: strPtr("5K+"),
			GrowthPct:      floatPtr(90),
			NewsLinks:      []string{"https://example.net/news/searxng-guide"},
			OriginalURL:    strPtr("https://trends.google.com/trends/explore?geo=" + geo + "&q=SearXNG"),
		},
	}
}

func (d *DemoAdapter) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}
