package research

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

func TestPlanValidationAndDefaults(t *testing.T) {
	cfg := config.Default()
	policy := security.DefaultPolicy()

	// Empty query rejected.
	if _, err := Plan(model.SearchRequest{Query: "   "}, cfg, policy); err == nil {
		t.Fatal("expected error for empty query")
	}

	// Over 500 runes rejected.
	longQ := strings.Repeat("a", 501)
	if _, err := Plan(model.SearchRequest{Query: longQ}, cfg, policy); err == nil {
		t.Fatal("expected error for >500 rune query")
	}

	// Control character rejected.
	if _, err := Plan(model.SearchRequest{Query: "hello\x07world"}, cfg, policy); err == nil {
		t.Fatal("expected error for control character in query")
	}

	// Quick mode defaults.
	plan, err := Plan(model.SearchRequest{
		Query:     "Which Go TUI framework should I use?",
		Mode:      model.ModeQuick,
		AIEnabled: true,
	}, cfg, policy)
	if err != nil {
		t.Fatalf("unexpected quick plan error: %v", err)
	}
	if plan.TotalDeadline != 65*time.Second {
		t.Fatalf("expected Quick total deadline 65s, got %v", plan.TotalDeadline)
	}
	if plan.PrimaryStageDeadline != 40*time.Second {
		t.Fatalf("expected Quick primary deadline 40s, got %v", plan.PrimaryStageDeadline)
	}
	if plan.SynthesisDeadline != 20*time.Second {
		t.Fatalf("expected Quick synthesis deadline 20s, got %v", plan.SynthesisDeadline)
	}
	if plan.EnrichStageDeadline != 0 {
		t.Fatalf("expected Quick enrich deadline 0, got %v", plan.EnrichStageDeadline)
	}
	if plan.EstimatedCost != model.ZeroUSD || plan.CostState != model.CostZeroLocal {
		t.Fatalf("expected $0.00 zero_local cost, got %s (%s)", plan.EstimatedCost, plan.CostState)
	}
	if slices.Contains(plan.AllowedProviders, model.ProviderTopicTrends) || plan.Request.TrendKeyword != nil || plan.EffectiveTrendKeyword != "" {
		t.Fatal("ordinary questions must not request Trends or derive a keyword")
	}
	if plan.Request.Limits.RedditDistinctPosts != 10 || plan.Request.Limits.MaxEvidenceGroups != 18 {
		t.Fatalf("unexpected Quick limits: %+v", plan.Request.Limits)
	}
}

func TestTrendsRequiresOptIn(t *testing.T) {
	cfg := config.Default()
	cfg.Trends.TopicReportEnabled = true
	req := model.SearchRequest{Query: "Which Go TUI framework should I use?", Mode: model.ModeDeep}
	plan, err := Plan(req, cfg, security.DefaultPolicy())
	if err != nil || slices.Contains(plan.AllowedProviders, model.ProviderTopicTrends) || plan.Request.TrendKeyword != nil {
		t.Fatalf("unexpected deep search providers: %v, %v", plan.AllowedProviders, err)
	}
	req.Providers = []model.Provider{model.ProviderTopicTrends}
	plan, err = Plan(req, cfg, security.DefaultPolicy())
	if err != nil || plan.EffectiveTrendKeyword == "" || strings.Contains(strings.ToLower(plan.EffectiveTrendKeyword), "should") {
		t.Fatalf("explicit Trends selection should derive a sanitized keyword, got %q, %v", plan.EffectiveTrendKeyword, err)
	}
	req.Providers = []model.Provider{model.ProviderGoogle}
	kw := "Go TUI"
	req.TrendKeyword = &kw
	plan, err = Plan(req, cfg, security.DefaultPolicy())
	if err != nil || plan.Request.TrendKeyword != nil || slices.Contains(plan.AllowedProviders, model.ProviderTopicTrends) {
		t.Fatalf("explicit sources must be respected, got %v, %v", plan.AllowedProviders, err)
	}
}

func TestPlanDeepModeAndExplicitTrendKeyword(t *testing.T) {
	cfg := config.Default()
	policy := security.DefaultPolicy()
	kw := "  Bubble Tea\x1b[31m  "

	plan, err := Plan(model.SearchRequest{
		Query:        "compare bubbletea and tview for dashboards",
		Mode:         model.ModeDeep,
		TrendKeyword: &kw,
		AIEnabled:    true,
	}, cfg, policy)
	if err != nil {
		t.Fatalf("unexpected deep plan error: %v", err)
	}
	if plan.TotalDeadline != 110*time.Second {
		t.Fatalf("expected Deep total deadline 110s, got %v", plan.TotalDeadline)
	}
	if plan.PrimaryStageDeadline > 40*time.Second {
		t.Fatalf("primary deadline exceeded 40s: %v", plan.PrimaryStageDeadline)
	}
	if plan.EnrichStageDeadline <= 0 || plan.EnrichStageDeadline > 40*time.Second {
		t.Fatalf("expected Deep enrich deadline in (0, 40s], got %v", plan.EnrichStageDeadline)
	}
	if plan.SynthesisDeadline > 20*time.Second {
		t.Fatalf("synthesis deadline exceeded 20s: %v", plan.SynthesisDeadline)
	}
	if !slices.Contains(plan.AllowedProviders, model.ProviderTopicTrends) || plan.EffectiveTrendKeyword != "Bubble Tea" {
		t.Fatalf("expected sanitized explicit trend keyword 'Bubble Tea', got %q", plan.EffectiveTrendKeyword)
	}
	if plan.Request.Limits.RedditDistinctPosts != 25 || plan.Request.Limits.RedditEnrichmentPosts != 5 || plan.Request.Limits.MaxEvidenceGroups != 24 {
		t.Fatalf("unexpected Deep limits: %+v", plan.Request.Limits)
	}
}

func TestPlanPolicyCollectDenialAndGroqGuards(t *testing.T) {
	cfg := config.Default()
	overrides := map[model.Provider]model.PermissionScope{
		model.ProviderReddit: {Collect: false, Display: true, InferenceLocal: true, Export: true},
		model.ProviderGoogle: {Collect: true, Display: true, InferenceLocal: true, InferenceGroq: true, Export: true},
	}
	policy := security.NewPolicy(overrides, false)

	plan, err := Plan(model.SearchRequest{
		Query:     "local llm benchmarks",
		Providers: []model.Provider{model.ProviderReddit, model.ProviderGoogle},
	}, cfg, policy)
	if err != nil {
		t.Fatalf("unexpected plan error: %v", err)
	}
	if len(plan.AllowedProviders) != 1 || plan.AllowedProviders[0] != model.ProviderGoogle {
		t.Fatalf("expected only google allowed, got %v", plan.AllowedProviders)
	}
	if _, denied := plan.DeniedProviders[model.ProviderReddit]; !denied {
		t.Fatalf("expected reddit in DeniedProviders, got %v", plan.DeniedProviders)
	}

	// Strict policy denying all collect must fail planning.
	strict := security.NewStrictPolicy(nil, false)
	if _, err := Plan(model.SearchRequest{Query: "test"}, cfg, strict); err == nil {
		t.Fatal("expected error when all providers denied for collect")
	}

	// Groq requested while disabled must fail.
	if _, err := Plan(model.SearchRequest{
		Query:            "test",
		AIEnabled:        true,
		InferenceBackend: model.InferenceGroq,
	}, cfg, policy); err == nil {
		t.Fatal("expected error when groq requested while disabled")
	}

	// Groq enabled with key + permitted scope returns explicit non-zero estimate.
	cfg.Inference.GroqEnabled = true
	cfg.SetGroqAPIKey("gsk_test_fake_key_1234567890")
	groqPlan, err := Plan(model.SearchRequest{
		Query:            "test",
		Providers:        []model.Provider{model.ProviderGoogle},
		AIEnabled:        true,
		InferenceBackend: model.InferenceGroq,
	}, cfg, policy)
	if err != nil {
		t.Fatalf("unexpected groq plan error: %v", err)
	}
	if groqPlan.EstimatedCost <= 0 || groqPlan.CostState != model.CostEstimated {
		t.Fatalf("expected positive estimated Groq cost, got %s (%s)", groqPlan.EstimatedCost, groqPlan.CostState)
	}
}
