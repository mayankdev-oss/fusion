package research

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

func TestExportMarkdownAndJSONPermissionGated(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	ver := "1.2.3"
	web := model.Source{
		ID:                "W1",
		Provider:          model.ProviderGoogle,
		AdapterSlug:       "searxng",
		AdapterBackend:    "searxng:json",
		AdapterVersion:    &ver,
		AvailabilityClass: model.AvailabilityReliable,
		CanonicalURL:      "https://example.com/public",
		LinkKind:          model.LinkOriginal,
		Title:             strPtr("Public Web Guide"),
		BodyExcerpt:       "Permitted snippet text.",
		RetrievedAt:       now,
		EvidenceKind:      model.EvidenceKindSERPSnippet,
		EvidenceLabel:     model.EvidenceSearchSnippet,
		PermissionScope:   model.PermissionScope{Collect: true, Display: true, InferenceLocal: true, Export: true},
	}
	restricted := model.Source{
		ID:                "R1",
		Provider:          model.ProviderReddit,
		AdapterSlug:       "reddit_local",
		AdapterBackend:    "reddrix:adaptive",
		AvailabilityClass: model.AvailabilityBestEffort,
		CanonicalURL:      "https://reddit.com/r/private/secret",
		LinkKind:          model.LinkOriginal,
		Title:             strPtr("Restricted Post Title"),
		BodyExcerpt:       "RESTRICTED_SECRET_EXCERPT",
		RetrievedAt:       now,
		EvidenceKind:      model.EvidenceKindRedditPost,
		EvidenceLabel:     model.EvidenceCommunityAnecdote,
		PermissionScope:   model.PermissionScope{Collect: true, Display: true, InferenceLocal: true, Export: false},
	}
	trend := model.Source{
		ID:                "T1",
		Provider:          model.ProviderTopicTrends,
		AdapterSlug:       "trends_local",
		AdapterBackend:    "trendspyg:explore",
		AvailabilityClass: model.AvailabilityBestEffort,
		CanonicalURL:      "https://trends.google.com/trends/explore?q=go+tui",
		LinkKind:          model.LinkConstructedTrendsExplore,
		Title:             strPtr("Google Trends: go tui"),
		BodyExcerpt:       "normalization=relative_0_100",
		RetrievedAt:       now,
		EvidenceKind:      model.EvidenceKindTrendReport,
		EvidenceLabel:     model.EvidenceNormalizedTrend,
		PermissionScope:   model.PermissionScope{Collect: true, Display: true, InferenceLocal: true, Export: true},
	}

	snap := model.EvidenceSnapshot{
		SearchID:          uuid.MustParse("22222222-2222-2222-2222-222222222222"),
		SnapshotHash:      "deadbeef",
		SourceIDs:         []string{"R1", "T1", "W1"},
		SourcesForModel:   []model.Source{web, restricted, trend},
		DegradedProviders: []string{"x: unsupported_by_config (requires Nitter)"},
		ProviderStatuses: []model.ProviderStatus{
			{Provider: model.ProviderGoogle, AdapterSlug: "searxng", AdapterBackend: "searxng:json", AvailabilityClass: model.AvailabilityReliable, State: model.ProviderOK, ResultCount: 1},
		},
		GeneratedAt: now,
	}

	report := &model.Report{
		ShortAnswer: model.CitedStatement{Text: "Summary based on permitted web source.", CitationIDs: []string{"W1", "R1"}},
		Findings: []model.CitedStatement{
			{Text: "Permitted finding.", CitationIDs: []string{"W1"}},
			{Text: "Should be redacted because only R1 cited.", CitationIDs: []string{"R1"}},
		},
		Disagreements: []model.CitedStatement{},
		TrendContext:  model.TrendContext{Text: "Normalized trend context.", CitationIDs: []string{"T1"}, Status: model.TrendContextAvailable},
		Limitations: []string{
			"X is unsupported_by_config (requires Nitter).",
			"Synthesized locally by gemma3:4b (local model quality may vary).",
		},
		Conclusion: model.CitedStatement{Text: "Concluded from W1.", CitationIDs: []string{"W1"}},
		Coverage:   model.CoverageLimited,
	}

	byID := map[string]model.Source{"W1": web, "R1": restricted, "T1": trend}
	policy := security.NewPolicy(nil, false)

	md, err := ExportMarkdown(snap, report, byID, policy)
	if err != nil {
		t.Fatalf("ExportMarkdown failed: %v", err)
	}
	for _, mustContain := range []string{
		"2026-12-25T12:00:00Z",
		"limited",
		"searxng",
		"v1.2.3",
		"reliable",
		"best_effort",
		"unsupported_by_config",
		"Synthesized locally by gemma3:4b",
		"constructed Trends Explore link",
		"[omitted: cited source not permitted for export]",
		"[W1]",
		"[T1]",
	} {
		if !strings.Contains(md, mustContain) {
			t.Fatalf("expected Markdown export to contain %q, got:\n%s", mustContain, md)
		}
	}
	for _, mustNotContain := range []string{
		"RESTRICTED_SECRET_EXCERPT",
		"Restricted Post Title",
		"https://reddit.com/r/private/secret",
		"Should be redacted because only R1 cited",
	} {
		if strings.Contains(md, mustNotContain) {
			t.Fatalf("Markdown export leaked unpermitted content %q:\n%s", mustNotContain, md)
		}
	}

	rawJSON, err := ExportJSON(snap, report, byID, policy)
	if err != nil {
		t.Fatalf("ExportJSON failed: %v", err)
	}
	var payload ExportPayload
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		t.Fatalf("invalid JSON export: %v", err)
	}
	if payload.OmittedSourceCount != 1 {
		t.Fatalf("expected OmittedSourceCount=1, got %d", payload.OmittedSourceCount)
	}
	if len(payload.Sources) != 2 {
		t.Fatalf("expected 2 permitted sources in JSON export, got %d", len(payload.Sources))
	}
	if payload.LocalModelNotice == "" {
		t.Fatal("expected LocalModelNotice populated in JSON export")
	}
	if strings.Contains(string(rawJSON), "RESTRICTED_SECRET_EXCERPT") || strings.Contains(string(rawJSON), "https://reddit.com/r/private/secret") {
		t.Fatalf("JSON export leaked unpermitted content:\n%s", string(rawJSON))
	}
}
