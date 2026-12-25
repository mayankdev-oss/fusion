package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestEnumValidation(t *testing.T) {
	if !ModeQuick.Valid() || !ModeDeep.Valid() || Mode("turbo").Valid() {
		t.Fatal("Mode.Valid mismatch")
	}
	for _, p := range []Provider{ProviderReddit, ProviderX, ProviderGoogle, ProviderTopicTrends} {
		if !p.Valid() {
			t.Fatalf("expected provider %q valid", p)
		}
	}
	if Provider("apify").Valid() {
		t.Fatal("apify must not be a valid v0.3 provider")
	}
	if !AvailabilityReliable.Valid() || !AvailabilityBestEffort.Valid() || AvailabilityClass("maybe").Valid() {
		t.Fatal("AvailabilityClass.Valid mismatch")
	}
	for _, c := range []CircuitState{CircuitClosed, CircuitOpen, CircuitHalfOpen} {
		if !c.Valid() {
			t.Fatalf("expected circuit state %q valid", c)
		}
	}
	if !InferenceLocal.Valid() || !InferenceGroq.Valid() || InferenceBackend("openai").Valid() {
		t.Fatal("InferenceBackend.Valid mismatch")
	}
	if !RuntimeLlamaCpp.Valid() || !RuntimeOllama.Valid() || LocalRuntime("vllm").Valid() {
		t.Fatal("LocalRuntime.Valid mismatch")
	}
	if !LinkOriginal.Valid() || !LinkConstructedTrendsExplore.Valid() || LinkKind("fake").Valid() {
		t.Fatal("LinkKind.Valid mismatch")
	}
	for _, k := range []EvidenceKind{
		EvidenceKindRedditPost, EvidenceKindRedditComment,
		EvidenceKindXPost, EvidenceKindXReply,
		EvidenceKindSERPSnippet, EvidenceKindTrendReport,
	} {
		if !k.Valid() {
			t.Fatalf("expected evidence kind %q valid", k)
		}
	}
	for _, l := range []EvidenceLabel{
		EvidenceOfficialFirstParty, EvidenceIndependentReporting,
		EvidenceCommunityAnecdote, EvidenceSearchSnippet, EvidenceNormalizedTrend,
	} {
		if !l.Valid() {
			t.Fatalf("expected evidence label %q valid", l)
		}
	}
	if EvidenceOfficialFirstParty != "official/first_party" {
		t.Fatalf("unexpected EvidenceOfficialFirstParty value: %q", EvidenceOfficialFirstParty)
	}
	for _, s := range []TrendDataStatus{TrendDataAvailable, TrendDataPartial, TrendDataInsufficient, TrendDataFailed} {
		if !s.Valid() {
			t.Fatalf("expected trend data status %q valid", s)
		}
	}
	for _, s := range []TrendContextStatus{
		TrendContextAvailable, TrendContextInsufficient, TrendContextNotRequested,
		TrendContextFailed, TrendContextNotRelevant,
	} {
		if !s.Valid() {
			t.Fatalf("expected trend context status %q valid", s)
		}
	}
	for _, s := range []ProviderState{
		ProviderOK, ProviderPartial, ProviderDegraded, ProviderFailed,
		ProviderSkippedCircuitOpen, ProviderUnsupportedByConfig,
		ProviderDisabled, ProviderCancelled, ProviderTimeout,
	} {
		if !s.Valid() {
			t.Fatalf("expected provider state %q valid", s)
		}
	}
	if ProviderOK.IsDegraded() || ProviderDisabled.IsDegraded() || ProviderCancelled.IsDegraded() {
		t.Fatal("ok/disabled/cancelled should not be flagged degraded")
	}
	for _, s := range []ProviderState{
		ProviderPartial, ProviderDegraded, ProviderFailed,
		ProviderSkippedCircuitOpen, ProviderUnsupportedByConfig, ProviderTimeout,
	} {
		if !s.IsDegraded() {
			t.Fatalf("expected provider state %q to be flagged degraded", s)
		}
	}
	for _, c := range []CostState{CostZeroLocal, CostEstimated, CostReconciled, CostUnknown} {
		if !c.Valid() {
			t.Fatalf("expected cost state %q valid", c)
		}
	}
	for _, c := range []CoverageLevel{CoverageGood, CoverageLimited, CoverageMinimal, CoverageInsufficient} {
		if !c.Valid() {
			t.Fatalf("expected coverage level %q valid", c)
		}
	}
	for _, tr := range []TimeRange{TimeRangeDay, TimeRangeWeek, TimeRangeMonth, TimeRangeYear, TimeRangeAll} {
		if !tr.Valid() {
			t.Fatalf("expected time range %q valid", tr)
		}
	}
}

func TestMicroUSDExactArithmetic(t *testing.T) {
	tests := []struct {
		in      string
		want    MicroUSD
		decimal string
		pretty  string
	}{
		{"0", 0, "0.00", "$0.00"},
		{"0.00", 0, "0.00", "$0.00"},
		{"$0.00", 0, "0.00", "$0.00"},
		{"0.50", 500_000, "0.50", "$0.50"},
		{"$0.50", 500_000, "0.50", "$0.50"},
		{"0.1", 100_000, "0.10", "$0.10"},
		{"0.2", 200_000, "0.20", "$0.20"},
		{"0.000125", 125, "0.000125", "$0.000125"},
		{"12.345000", 12_345_000, "12.345", "$12.345"},
		{"-0.10", -100_000, "-0.10", "-$0.10"},
		{"-$0.25", -250_000, "-0.25", "-$0.25"},
		{".05", 50_000, "0.05", "$0.05"},
		{"2", 2_000_000, "2.00", "$2.00"},
	}
	for _, tc := range tests {
		got, err := ParseMicroUSD(tc.in)
		if err != nil {
			t.Fatalf("ParseMicroUSD(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseMicroUSD(%q) = %d, want %d", tc.in, got, tc.want)
		}
		if got.DecimalString() != tc.decimal {
			t.Fatalf("DecimalString(%q) = %q, want %q", tc.in, got.DecimalString(), tc.decimal)
		}
		if got.String() != tc.pretty {
			t.Fatalf("String(%q) = %q, want %q", tc.in, got.String(), tc.pretty)
		}
	}

	// Verify classic float64 bug (0.1 + 0.2 != 0.3) is exact in MicroUSD.
	a, _ := ParseMicroUSD("0.10")
	b, _ := ParseMicroUSD("0.20")
	c, _ := ParseMicroUSD("0.30")
	if a.Add(b) != c {
		t.Fatalf("0.10 + 0.20 = %s, want 0.30", a.Add(b))
	}

	// Invalid inputs.
	for _, bad := range []string{"", "$", "abc", "1.2.3", "0.0000001", "1e-5", "-$"} {
		if _, err := ParseMicroUSD(bad); err == nil {
			t.Fatalf("expected error for ParseMicroUSD(%q)", bad)
		}
	}

	// JSON round-trip with both string and numeric JSON tokens.
	type wrapper struct {
		Cost MicroUSD `json:"cost"`
	}
	var w wrapper
	if err := json.Unmarshal([]byte(`{"cost":"0.50"}`), &w); err != nil {
		t.Fatalf("unmarshal string MicroUSD: %v", err)
	}
	if w.Cost != 500_000 {
		t.Fatalf("got %d, want 500000", w.Cost)
	}
	encoded, err := json.Marshal(w)
	if err != nil {
		t.Fatalf("marshal MicroUSD: %v", err)
	}
	if string(encoded) != `{"cost":"0.50"}` {
		t.Fatalf("got JSON %s, want {\"cost\":\"0.50\"}", encoded)
	}
	if err := json.Unmarshal([]byte(`{"cost":0.123456}`), &w); err != nil {
		t.Fatalf("unmarshal number MicroUSD: %v", err)
	}
	if w.Cost != 123_456 {
		t.Fatalf("got %d, want 123456", w.Cost)
	}
}

func TestDefaultModeLimits(t *testing.T) {
	quick := DefaultModeLimits(ModeQuick)
	if quick.RedditDistinctPosts != 10 || quick.RedditComments != 20 || quick.RedditCommentsPerPost != 2 ||
		quick.RedditEnrichmentPosts != 0 || quick.RedditReplyDepth != 2 || quick.XItems != 25 ||
		quick.SearXNGResults != 20 || quick.KeywordTerms != 1 || quick.KeywordRegions != 1 ||
		quick.MaxEvidenceGroups != 18 || quick.DeadlineSeconds != 65 ||
		quick.InputTokenBudget != 8000 || quick.MaxCompletionTokens != 1500 {
		t.Fatalf("unexpected Quick mode limits: %+v", quick)
	}

	deep := DefaultModeLimits(ModeDeep)
	if deep.RedditDistinctPosts != 25 || deep.RedditComments != 50 || deep.RedditCommentsPerPost != 10 ||
		deep.RedditEnrichmentPosts != 5 || deep.RedditReplyDepth != 3 || deep.XItems != 50 ||
		deep.XInitialItems != 35 || deep.XConversationItems != 15 || deep.XConversations != 2 ||
		deep.SearXNGResults != 20 || deep.KeywordTerms != 1 || deep.KeywordRegions != 1 ||
		deep.MaxEvidenceGroups != 24 || deep.DeadlineSeconds != 110 ||
		deep.InputTokenBudget != 8000 || deep.MaxCompletionTokens != 1500 {
		t.Fatalf("unexpected Deep mode limits: %+v", deep)
	}
}

func TestValidateQuery(t *testing.T) {
	if err := ValidateQuery("Go TUI frameworks"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := ValidateQuery(strings.Repeat("é", 500)); err != nil {
		t.Fatalf("expected 500-rune query valid, got: %v", err)
	}
	if err := ValidateQuery(""); !errors.Is(err, ErrQueryEmpty) {
		t.Fatalf("expected ErrQueryEmpty, got %v", err)
	}
	if err := ValidateQuery("   \t  "); !errors.Is(err, ErrQueryControlChar) && !errors.Is(err, ErrQueryEmpty) {
		t.Fatalf("expected empty/control error for whitespace, got %v", err)
	}
	if err := ValidateQuery("   "); !errors.Is(err, ErrQueryEmpty) {
		t.Fatalf("expected ErrQueryEmpty, got %v", err)
	}
	if err := ValidateQuery(strings.Repeat("a", 501)); !errors.Is(err, ErrQueryTooLong) {
		t.Fatalf("expected ErrQueryTooLong, got %v", err)
	}
	if err := ValidateQuery("hello\x1b[31mworld"); !errors.Is(err, ErrQueryControlChar) {
		t.Fatalf("expected ErrQueryControlChar, got %v", err)
	}
	if err := ValidateQuery("hello\nworld"); !errors.Is(err, ErrQueryControlChar) {
		t.Fatalf("expected ErrQueryControlChar for newline, got %v", err)
	}
}

func TestReportStrictJSON(t *testing.T) {
	validJSON := `{
		"short_answer":{"text":"Answer","citation_ids":["R1","W2"]},
		"findings":[{"text":"Finding","citation_ids":["C1","W2"]}],
		"disagreements":[{"text":"Disagreement","citation_ids":["X2","C2"]}],
		"trend_context":{"text":"Relative interest rose.","citation_ids":["T1"],"status":"available"},
		"limitations":["Reddit: degraded (403)"],
		"conclusion":{"text":"Conclusion","citation_ids":["W2"]},
		"coverage":"limited",
		"insufficient_evidence":false
	}`

	var r Report
	if err := json.Unmarshal([]byte(validJSON), &r); err != nil {
		t.Fatalf("valid report rejected: %v", err)
	}
	if err := ValidateReportStructure(r); err != nil {
		t.Fatalf("valid report structure rejected: %v", err)
	}
	if r.Coverage != CoverageLimited || r.TrendContext.Status != TrendContextAvailable {
		t.Fatalf("unexpected decoded report: %+v", r)
	}

	// Reject unknown top-level field (additionalProperties: false).
	extraTop := strings.Replace(validJSON, `"insufficient_evidence":false`, `"insufficient_evidence":false,"extra":1`, 1)
	if err := json.Unmarshal([]byte(extraTop), &r); err == nil {
		t.Fatal("expected error for unknown top-level field")
	}

	// Reject unknown nested field in CitedStatement.
	extraNested := strings.Replace(validJSON, `"citation_ids":["R1","W2"]`, `"citation_ids":["R1","W2"],"url":"https://evil.example"`, 1)
	if err := json.Unmarshal([]byte(extraNested), &r); err == nil {
		t.Fatal("expected error for unknown nested field")
	}

	// Reject missing required field.
	missing := `{
		"short_answer":{"text":"Answer","citation_ids":["R1"]},
		"findings":[],
		"disagreements":[],
		"trend_context":{"text":"Not requested","citation_ids":[],"status":"not_requested"},
		"limitations":[],
		"coverage":"minimal",
		"insufficient_evidence":true
	}`
	if err := json.Unmarshal([]byte(missing), &r); err == nil {
		t.Fatal("expected error for missing conclusion field")
	}

	// Reject trailing content.
	if err := json.Unmarshal([]byte(validJSON+` {}`), &r); err == nil {
		t.Fatal("expected error for trailing JSON content")
	}

	// Reject invalid enum values.
	badCoverage := strings.Replace(validJSON, `"coverage":"limited"`, `"coverage":"complete"`, 1)
	if err := json.Unmarshal([]byte(badCoverage), &r); err == nil {
		t.Fatal("expected error for invalid coverage enum")
	}
	badTrendStatus := strings.Replace(validJSON, `"status":"available"`, `"status":"unknown"`, 1)
	if err := json.Unmarshal([]byte(badTrendStatus), &r); err == nil {
		t.Fatal("expected error for invalid trend status")
	}

	// ValidateReportStructure rejects available trend with no citation IDs.
	badTrend := r
	badTrend.TrendContext.Status = TrendContextAvailable
	badTrend.TrendContext.CitationIDs = []string{}
	if err := ValidateReportStructure(badTrend); err == nil {
		t.Fatal("expected error when available trend has no citation IDs")
	}
}

func TestTopicTrendPointNilUnknown(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	pt := TopicTrendPoint{Timestamp: now, Interest: nil, Partial: nil}
	b, err := json.Marshal(pt)
	if err != nil {
		t.Fatalf("marshal TopicTrendPoint: %v", err)
	}
	if !strings.Contains(string(b), `"interest":null`) {
		t.Fatalf("expected unknown interest encoded as null, got %s", b)
	}
}
