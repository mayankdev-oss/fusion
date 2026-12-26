package research

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func TestFailedTrendIsNotEvidence(t *testing.T) {
	req := model.SearchRequest{SearchID: uuid.New(), Query: "test", Mode: model.ModeQuick}
	trend := &model.TopicTrendReport{Keyword: "test", Geo: "IN", DataStatus: model.TrendDataFailed}
	status := model.ProviderStatus{Provider: model.ProviderTopicTrends, State: model.ProviderDegraded}
	snap, byID, err := BuildSnapshot(req, nil, trend, []model.ProviderStatus{status}, time.Now())
	if err != nil || snap.TopicTrendSourceID != nil || len(byID) != 0 || len(snap.DegradedProviders) != 1 {
		t.Fatalf("failed trend must appear only as degraded: %+v, %v", snap, err)
	}
}

func TestNormalizeDedupeAndThreadResolution(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	searchID := uuid.New()

	raw := []model.Source{
		// ANSI/OSC sanitization + tracking param URL dedupe pair.
		{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       "searxng",
			AdapterBackend:    "searxng:json",
			AvailabilityClass: model.AvailabilityReliable,
			ProviderItemID:    strPtr("w-1"),
			CanonicalURL:      "https://example.com/article?b=2&utm_source=x&a=1&fbclid=abc",
			Title:             strPtr("Go \x1b[31mTUI\x1b[0m Guide"),
			BodyExcerpt:       "Useful \x1b]0;evil\x07comparison of Go TUI libraries",
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   security.DemoPermissionScope(),
		},
		{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       "searxng",
			AdapterBackend:    "searxng:json",
			AvailabilityClass: model.AvailabilityReliable,
			ProviderItemID:    strPtr("w-2"),
			CanonicalURL:      "https://example.com/article?a=1&b=2&gclid=xyz",
			Title:             strPtr("Go TUI Guide"),
			BodyExcerpt:       "Useful comparison of Go TUI libraries with more detail here.",
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   security.DemoPermissionScope(),
		},
		// Invalid URL must be dropped.
		{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       "searxng",
			AdapterBackend:    "searxng:json",
			AvailabilityClass: model.AvailabilityReliable,
			CanonicalURL:      "javascript:alert(1)",
			BodyExcerpt:       "evil",
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   security.DemoPermissionScope(),
		},
		// Reddit root post + two distinct comments sharing the same thread URL (both must survive!).
		{
			ID:                "R1",
			Provider:          model.ProviderReddit,
			AdapterSlug:       "reddit_local",
			AdapterBackend:    "reddrix:adaptive",
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("post1"),
			CanonicalURL:      "https://reddit.com/r/golang/comments/post1",
			Title:             strPtr("Best Go TUI?"),
			BodyExcerpt:       "Looking for recommendations.",
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindRedditPost,
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   security.DemoPermissionScope(),
		},
		{
			ID:                "C1",
			Provider:          model.ProviderReddit,
			AdapterSlug:       "reddit_local",
			AdapterBackend:    "reddrix:adaptive",
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("c1"),
			ParentProviderID:  strPtr("post1"),
			RootProviderID:    strPtr("post1"),
			CanonicalURL:      "https://reddit.com/r/golang/comments/post1",
			BodyExcerpt:       "Bubble Tea works great for structured state.",
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindRedditComment,
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   security.DemoPermissionScope(),
		},
		// Dissenting comment with missing/deleted parent!
		{
			ID:                "C2",
			Provider:          model.ProviderReddit,
			AdapterSlug:       "reddit_local",
			AdapterBackend:    "reddrix:adaptive",
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("c2"),
			ParentProviderID:  strPtr("deleted_parent_999"),
			RootProviderID:    strPtr("post1"),
			CanonicalURL:      "https://reddit.com/r/golang/comments/post1",
			BodyExcerpt:       "I disagree; tview is simpler for tables.",
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindRedditComment,
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   security.DemoPermissionScope(),
		},
		// Exact duplicate provider item ID must collapse.
		{
			ID:                "C3",
			Provider:          model.ProviderReddit,
			AdapterSlug:       "reddit_local",
			AdapterBackend:    "reddrix:adaptive",
			AvailabilityClass: model.AvailabilityBestEffort,
			ProviderItemID:    strPtr("c1"),
			ParentProviderID:  strPtr("post1"),
			RootProviderID:    strPtr("post1"),
			CanonicalURL:      "https://reddit.com/r/golang/comments/post1",
			BodyExcerpt:       "Bubble Tea works great for structured state.",
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindRedditComment,
			EvidenceLabel:     model.EvidenceCommunityAnecdote,
			PermissionScope:   security.DemoPermissionScope(),
		},
	}

	norm, stats := NormalizeAndDedupe(raw)
	if stats.DroppedInvalidURL != 1 {
		t.Fatalf("expected 1 dropped invalid URL, got %d", stats.DroppedInvalidURL)
	}
	if stats.DeduplicatedURL != 1 {
		t.Fatalf("expected 1 URL dedupe, got %d", stats.DeduplicatedURL)
	}
	if stats.DeduplicatedID != 1 {
		t.Fatalf("expected 1 ID dedupe, got %d", stats.DeduplicatedID)
	}
	if len(norm) != 4 {
		t.Fatalf("expected 4 normalized sources (1 web + 1 post + 2 distinct comments), got %d", len(norm))
	}
	// ANSI escapes must be stripped.
	if strings.Contains(*norm[0].Title, "\x1b") || strings.Contains(norm[0].BodyExcerpt, "\x1b") {
		t.Fatalf("expected ANSI/OSC stripped, got title=%q body=%q", *norm[0].Title, norm[0].BodyExcerpt)
	}
	// Kept web excerpt should merge the longer body.
	if !strings.Contains(norm[0].BodyExcerpt, "more detail") {
		t.Fatalf("expected longer body preserved on merge, got %q", norm[0].BodyExcerpt)
	}

	// Thread resolution.
	linked, edges, missing := ResolveThreads(searchID, norm)
	if missing != 1 {
		t.Fatalf("expected 1 missing parent, got %d", missing)
	}
	if len(edges) != 2 {
		t.Fatalf("expected 2 source edges, got %d", len(edges))
	}

	var foundC1, foundC2 model.Source
	for _, s := range linked {
		if s.ID == "C1" {
			foundC1 = s
		}
		if s.ID == "C2" {
			foundC2 = s
		}
	}
	if foundC1.ParentSourceID == nil || *foundC1.ParentSourceID != "R1" {
		t.Fatalf("expected C1 parent linked to R1, got %v", foundC1.ParentSourceID)
	}
	if foundC2.ParentSourceID != nil {
		t.Fatalf("expected C2 missing parent to remain nil, got %v", foundC2.ParentSourceID)
	}
	if !strings.Contains(strings.ToLower(foundC2.BodyExcerpt), "context unavailable") {
		t.Fatalf("expected missing parent marked context unavailable, got %q", foundC2.BodyExcerpt)
	}
}

func TestScoreSourceWeightsAndRenormalization(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	tokens := TokenizeQuery("go tui")

	// All 4 components present.
	full := model.Source{
		Title:        strPtr("go tui"),
		BodyExcerpt:  "comparison",
		PublishedAt:  &now, // recency = 1.0
		ProviderRank: intPtr(1),
		Engagement:   map[string]int{"score": 500}, // engagement = 1.0
	}
	scoreFull, compFull := ScoreSource(tokens, full, 10, now)
	if math.Abs(compFull.TotalWeight-1.0) > 1e-9 {
		t.Fatalf("expected full weight 1.0, got %f", compFull.TotalWeight)
	}
	if math.Abs(scoreFull-1.0) > 1e-6 {
		t.Fatalf("expected full perfect score 1.0, got %f", scoreFull)
	}

	// Only lexical (0.60) and provider_rank (0.15) present -> total weight 0.75 renormalized!
	// lexical = 0.5 (1/2 tokens), provider_rank = 1.0 (rank 1/5)
	// expected = (0.60*0.5 + 0.15*1.0) / 0.75 = 0.45 / 0.75 = 0.60
	partial := model.Source{
		Title:        strPtr("go only"),
		BodyExcerpt:  "nothing else",
		ProviderRank: intPtr(1),
	}
	scorePartial, compPartial := ScoreSource(tokens, partial, 5, now)
	if compPartial.HasRecency || compPartial.HasEngagement {
		t.Fatalf("expected recency and engagement omitted, got %+v", compPartial)
	}
	if math.Abs(compPartial.TotalWeight-0.75) > 1e-9 {
		t.Fatalf("expected total weight 0.75, got %f", compPartial.TotalWeight)
	}
	if math.Abs(scorePartial-0.60) > 1e-6 {
		t.Fatalf("expected renormalized score 0.60, got %f", scorePartial)
	}
}

func TestBuildSnapshotDeterministicHashBudgetAndDegraded(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	searchID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	req := model.SearchRequest{
		SearchID:  searchID,
		Query:     "go tui frameworks",
		Mode:      model.ModeQuick,
		Geo:       "IN",
		Locale:    "en-IN",
		TimeRange: model.TimeRangeMonth,
		Limits: model.ModeLimits{
			MaxEvidenceGroups: 18,
			InputTokenBudget:  8000,
		},
	}

	// Build many large sources to trigger token-budget trimming.
	var sources []model.Source
	bigBody := strings.Repeat("go tui benchmark framework evidence text ", 120) // ~4800 chars each (~1200 tokens)
	for i := 1; i <= 15; i++ {
		sources = append(sources, model.Source{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       "searxng",
			AdapterBackend:    "searxng:json",
			AvailabilityClass: model.AvailabilityReliable,
			ProviderItemID:    strPtr(uuid.NewString()),
			CanonicalURL:      "https://example.com/p/" + string(rune('a'+i)),
			Title:             strPtr("Result"),
			BodyExcerpt:       bigBody,
			ProviderRank:      intPtr(i),
			RetrievedAt:       now,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   security.DemoPermissionScope(),
		})
	}

	interest50 := 50
	interest80 := 80
	var timeline []model.TopicTrendPoint
	for i := 0; i < 20; i++ {
		pt := model.TopicTrendPoint{
			Timestamp: now.AddDate(0, 0, -20+i),
		}
		if i == 5 {
			pt.Interest = nil // unknown must stay "unknown", never "0"
		} else if i == 10 {
			pt.Interest = &interest80
		} else {
			pt.Interest = &interest50
		}
		timeline = append(timeline, pt)
	}
	trend := &model.TopicTrendReport{
		Keyword:       "go tui",
		Geo:           "IN",
		RangeStart:    now.AddDate(0, 0, -20),
		RangeEnd:      now,
		Normalization: "relative_0_100",
		Timeline:      timeline,
		DataStatus:    model.TrendDataAvailable,
	}
	summary := FormatTrendSummary(trend, 12)
	if !strings.Contains(summary, "relative_0_100") {
		t.Fatalf("expected relative_0_100 in trend summary, got %q", summary)
	}
	if !strings.Contains(summary, ":80") {
		t.Fatalf("expected peak value 80 preserved in sampled summary, got %q", summary)
	}
	// Check nil point formatted as unknown directly on short timeline.
	shortTrend := *trend
	shortTrend.Timeline = []model.TopicTrendPoint{{Timestamp: now, Interest: nil}}
	if s := FormatTrendSummary(&shortTrend, 12); !strings.Contains(s, "unknown") {
		t.Fatalf("expected nil trend interest formatted as 'unknown', got %q", s)
	}

	reason := "circuit open after 403"
	statuses := []model.ProviderStatus{
		{Provider: model.ProviderReddit, AdapterSlug: "reddit_local", AdapterBackend: "reddrix:adaptive", State: model.ProviderSkippedCircuitOpen, DegradedReason: &reason, AvailabilityClass: model.AvailabilityBestEffort},
		{Provider: model.ProviderGoogle, AdapterSlug: "searxng", AdapterBackend: "searxng:json", State: model.ProviderOK, AvailabilityClass: model.AvailabilityReliable},
	}

	snap1, byID1, err := BuildSnapshot(req, sources, trend, statuses, now)
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	snap2, _, err := BuildSnapshot(req, sources, trend, statuses, now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("BuildSnapshot 2 failed: %v", err)
	}

	if snap1.SnapshotHash == "" || snap1.SnapshotHash != snap2.SnapshotHash {
		t.Fatalf("expected deterministic SnapshotHash across calls, got %q vs %q", snap1.SnapshotHash, snap2.SnapshotHash)
	}
	if snap1.TopicTrendSourceID == nil || *snap1.TopicTrendSourceID != "T1" {
		t.Fatalf("expected T1 trend source reserved in snapshot, got %v", snap1.TopicTrendSourceID)
	}
	if _, ok := byID1["T1"]; !ok {
		t.Fatal("expected T1 present in sourcesByID")
	}
	if len(snap1.DegradedProviders) != 1 || !strings.Contains(snap1.DegradedProviders[0], "reddit") {
		t.Fatalf("expected reddit in DegradedProviders, got %v", snap1.DegradedProviders)
	}

	totalTok := reservedPromptOverheadTokens
	for _, s := range snap1.SourcesForModel {
		totalTok += EstimateSourceTokens(s)
	}
	if totalTok > 8000 {
		t.Fatalf("expected token budget <= 8000 enforced, got %d", totalTok)
	}
	if len(snap1.SourcesForModel) >= len(sources)+1 {
		t.Fatalf("expected low-priority sources trimmed under token budget, retained %d", len(snap1.SourcesForModel))
	}
}
