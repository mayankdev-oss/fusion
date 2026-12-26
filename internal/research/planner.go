package research

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	// QuickDefaultDeadline is the TRD §9.1 total deadline for Quick mode.
	QuickDefaultDeadline = 65 * time.Second
	// DeepDefaultDeadline is the TRD §9.1 total deadline for Deep mode.
	DeepDefaultDeadline = 110 * time.Second
	// MaxPrimaryStageDeadline caps primary retrieval stage per TRD §9.1.
	MaxPrimaryStageDeadline = 40 * time.Second
	// MaxEnrichStageDeadline caps Deep second-stage enrichment per TRD §9.1.
	MaxEnrichStageDeadline = 40 * time.Second
	// MaxSynthesisDeadline caps the reserved synthesis window per TRD §9.1.
	MaxSynthesisDeadline = 20 * time.Second

	// Conservative Groq token pricing rates (micro-USD per 1,000 tokens) used solely
	// for preflight estimates when Groq is explicitly requested.
	groqInputMicroUSDPer1K  model.MicroUSD = 150 // $0.00015 / 1k input tokens
	groqOutputMicroUSDPer1K model.MicroUSD = 600 // $0.00060 / 1k output tokens
)

// SearchProviders returns a fresh selection. Trends Explore is opt-in for live
// searches and independent of the Trending Now dashboard.
func SearchProviders(includeTrends bool) []model.Provider {
	providers := []model.Provider{model.ProviderGoogle, model.ProviderReddit, model.ProviderX}
	if includeTrends {
		providers = append(providers, model.ProviderTopicTrends)
	}
	return providers
}

// ExecutionPlan is the validated, permission-checked execution blueprint produced
// before any adapter or LLM call begins.
type ExecutionPlan struct {
	Request               model.SearchRequest
	AllowedProviders      []model.Provider
	DeniedProviders       map[model.Provider]string
	EffectiveTrendKeyword string
	TotalDeadline         time.Duration
	PrimaryStageDeadline  time.Duration
	EnrichStageDeadline   time.Duration
	SynthesisDeadline     time.Duration
	EstimatedCost         model.MicroUSD
	CostState             model.CostState
	Warnings              []string
}

// EstimateGroqCost returns a conservative exact MicroUSD cost estimate for a single
// Groq synthesis call (plus optional 1 repair call multiplier when includeRepair is true).
func EstimateGroqCost(inputTokens, completionTokens int, includeRepair bool) model.MicroUSD {
	if inputTokens < 0 {
		inputTokens = 0
	}
	if completionTokens < 0 {
		completionTokens = 0
	}
	inCost := model.MicroUSD((int64(inputTokens)+999)/1000) * groqInputMicroUSDPer1K
	outCost := model.MicroUSD((int64(completionTokens)+999)/1000) * groqOutputMicroUSDPer1K
	total := inCost.Add(outCost)
	if includeRepair {
		total = total.Add(total)
	}
	return total
}

// Plan validates req, resolves ModeLimits and stage deadlines, checks policy
// permissions for ScopeCollect, derives the effective trend keyword, and
// computes the preflight cost estimate ($0.00 for local, explicit estimate for Groq).
func Plan(req model.SearchRequest, cfg config.Config, policy *security.Policy) (ExecutionPlan, error) {
	if err := model.ValidateQuery(req.Query); err != nil {
		return ExecutionPlan{}, err
	}
	req.Query = strings.TrimSpace(req.Query)

	if req.SearchID == uuid.Nil {
		req.SearchID = uuid.New()
	}

	if req.Mode == "" {
		req.Mode = cfg.Search.Mode
	}
	if !req.Mode.Valid() {
		return ExecutionPlan{}, fmt.Errorf("invalid mode %q: must be quick or deep", req.Mode)
	}

	if req.TimeRange == "" {
		req.TimeRange = cfg.Search.TimeRange
	}
	if !req.TimeRange.Valid() {
		return ExecutionPlan{}, fmt.Errorf("invalid time_range %q", req.TimeRange)
	}

	if strings.TrimSpace(req.Geo) == "" {
		req.Geo = cfg.Search.Geo
	}
	if strings.TrimSpace(req.Locale) == "" {
		req.Locale = cfg.Search.Locale
	}

	if req.InferenceBackend == "" {
		req.InferenceBackend = cfg.Inference.Backend
	}
	if !req.InferenceBackend.Valid() {
		return ExecutionPlan{}, fmt.Errorf("invalid inference_backend %q", req.InferenceBackend)
	}

	limits, err := resolveLimits(req.Mode, req.Limits, cfg)
	if err != nil {
		return ExecutionPlan{}, err
	}
	req.Limits = limits

	// Default Deep mode enrichment to enabled when Reddit enrichment cap is positive.
	if req.Mode == model.ModeDeep && limits.RedditEnrichmentPosts > 0 {
		req.EnrichmentEnabled = true
	}

	hasKeyword := req.TrendKeyword != nil && strings.TrimSpace(*req.TrendKeyword) != ""
	requestedProviders := dedupeProviders(req.Providers)
	if len(requestedProviders) == 0 {
		requestedProviders = SearchProviders(hasKeyword)
	}
	for _, p := range requestedProviders {
		if !p.Valid() {
			return ExecutionPlan{}, fmt.Errorf("unknown provider %q", p)
		}
	}

	plan := ExecutionPlan{
		Request:         req,
		DeniedProviders: make(map[model.Provider]string),
	}

	for _, p := range requestedProviders {
		if p == model.ProviderTopicTrends && !cfg.Trends.TopicReportEnabled {
			plan.DeniedProviders[p] = "topic trend reports are disabled in configuration"
			continue
		}
		if err := policy.Check(p, security.ScopeCollect); err != nil {
			plan.DeniedProviders[p] = err.Error()
			continue
		}
		plan.AllowedProviders = append(plan.AllowedProviders, p)
	}

	if len(plan.AllowedProviders) == 0 {
		return ExecutionPlan{}, errors.New("no requested providers are authorized for collection")
	}

	// An index-only query is a link lookup. Do not start or bill an LLM
	// when the configured providers only allow displaying the results.
	if req.AIEnabled {
		displayOnly := true
		for _, p := range plan.AllowedProviders {
			if !cfg.Adapters.UsesHNLinks(p) || policy.Allowed(p, security.ScopeInferenceLocal) || policy.Allowed(p, security.ScopeInferenceGroq) {
				displayOnly = false
				break
			}
		}
		if displayOnly {
			req.AIEnabled = false
			plan.Request.AIEnabled = false
			plan.Warnings = append(plan.Warnings, "Social results are display only. AI report skipped.")
		}
	}

	// Derive effective trend keyword (explicit value wins; otherwise sanitized hint).
	plan.Request.TrendKeyword = nil
	if slices.Contains(plan.AllowedProviders, model.ProviderTopicTrends) {
		if hasKeyword {
			cleaned := sanitizeTrendKeyword(*req.TrendKeyword)
			if cleaned == "" {
				return ExecutionPlan{}, errors.New("trend_keyword must contain usable text after sanitization")
			}
			plan.EffectiveTrendKeyword = cleaned
		} else {
			plan.EffectiveTrendKeyword = deriveTrendKeywordHint(req.Query)
		}
		if plan.EffectiveTrendKeyword != "" {
			kw := plan.EffectiveTrendKeyword
			plan.Request.TrendKeyword = &kw
		}
	}

	// Compute stage deadlines per TRD §9.1:
	// Quick 65s, Deep 110s, primary <=40s, enrichment <=40s (Deep only), synthesis <=20s.
	total := time.Duration(limits.DeadlineSeconds) * time.Second
	if total <= 0 {
		if req.Mode == model.ModeDeep {
			total = DeepDefaultDeadline
		} else {
			total = QuickDefaultDeadline
		}
	}
	plan.TotalDeadline = total

	synth := time.Duration(0)
	if req.AIEnabled {
		synth = MaxSynthesisDeadline
		if synth > total {
			synth = total
		}
	}
	plan.SynthesisDeadline = synth

	remaining := total - synth
	if remaining < 0 {
		remaining = 0
	}
	primary := MaxPrimaryStageDeadline
	if primary > remaining {
		primary = remaining
	}
	plan.PrimaryStageDeadline = primary

	if req.Mode == model.ModeDeep && req.EnrichmentEnabled && limits.RedditEnrichmentPosts > 0 {
		enrich := remaining - primary
		if enrich < 0 {
			enrich = 0
		}
		if enrich > MaxEnrichStageDeadline {
			enrich = MaxEnrichStageDeadline
		}
		// Ensure Deep mode still has a meaningful bounded enrichment window when total allows.
		if enrich == 0 && remaining > 0 {
			if remaining > MaxEnrichStageDeadline {
				enrich = MaxEnrichStageDeadline
			} else {
				enrich = remaining
			}
		}
		plan.EnrichStageDeadline = enrich
	}

	// Cost estimate: $0.00 for local baseline; explicit estimate only when Groq is selected.
	if !req.AIEnabled || req.InferenceBackend == model.InferenceLocal {
		plan.EstimatedCost = model.ZeroUSD
		plan.CostState = model.CostZeroLocal
		plan.Request.MaxEstimatedCostUSD = model.ZeroUSD
	} else {
		// Groq is explicit opt-in only.
		if !cfg.Inference.GroqEnabled {
			return ExecutionPlan{}, errors.New("groq inference requested but inference.groq_enabled is false")
		}
		if strings.TrimSpace(cfg.GroqAPIKey()) == "" {
			return ExecutionPlan{}, errors.New("groq inference requested but GROQ_API_KEY is not set")
		}
		estimate := EstimateGroqCost(limits.InputTokenBudget, limits.MaxCompletionTokens, true)
		plan.EstimatedCost = estimate
		plan.CostState = model.CostEstimated
		plan.Request.MaxEstimatedCostUSD = estimate

		softLimit, err := cfg.Budget.DailySoftLimit()
		if err != nil {
			return ExecutionPlan{}, fmt.Errorf("invalid daily soft limit: %w", err)
		}
		if estimate > softLimit {
			return ExecutionPlan{}, fmt.Errorf("estimated groq cost %s exceeds daily soft limit %s", estimate.String(), softLimit.String())
		}
		allowedForGroq := 0
		for _, p := range plan.AllowedProviders {
			if policy.Allowed(p, security.ScopeInferenceGroq) {
				allowedForGroq++
			}
		}
		if allowedForGroq == 0 {
			return ExecutionPlan{}, errors.New("groq inference requested but no allowed provider authorizes inference_groq scope")
		}
	}

	plan.Request.Providers = append([]model.Provider(nil), plan.AllowedProviders...)
	plan.Warnings = append(plan.Warnings, cfg.Warnings()...)

	return plan, nil
}

func resolveLimits(mode model.Mode, requested model.ModeLimits, cfg config.Config) (model.ModeLimits, error) {
	defaults := cfg.ModeLimits(mode)
	if requested == (model.ModeLimits{}) {
		return defaults, nil
	}
	if err := validateNonNegativeLimits(requested); err != nil {
		return model.ModeLimits{}, err
	}
	out := requested
	if out.DeadlineSeconds == 0 {
		out.DeadlineSeconds = defaults.DeadlineSeconds
	}
	if out.InputTokenBudget == 0 {
		out.InputTokenBudget = defaults.InputTokenBudget
	}
	if out.MaxCompletionTokens == 0 {
		out.MaxCompletionTokens = defaults.MaxCompletionTokens
	}
	return out, nil
}

func validateNonNegativeLimits(l model.ModeLimits) error {
	fields := []struct {
		name string
		val  int
	}{
		{"reddit_distinct_posts", l.RedditDistinctPosts},
		{"reddit_comments", l.RedditComments},
		{"reddit_comments_per_post", l.RedditCommentsPerPost},
		{"reddit_enrichment_posts", l.RedditEnrichmentPosts},
		{"reddit_reply_depth", l.RedditReplyDepth},
		{"x_items", l.XItems},
		{"x_initial_items", l.XInitialItems},
		{"x_conversation_items", l.XConversationItems},
		{"x_conversations", l.XConversations},
		{"searxng_results", l.SearXNGResults},
		{"keyword_terms", l.KeywordTerms},
		{"keyword_regions", l.KeywordRegions},
		{"max_evidence_groups", l.MaxEvidenceGroups},
		{"deadline_seconds", l.DeadlineSeconds},
		{"input_token_budget", l.InputTokenBudget},
		{"max_completion_tokens", l.MaxCompletionTokens},
	}
	for _, f := range fields {
		if f.val < 0 {
			return fmt.Errorf("limit %s must be >= 0, got %d", f.name, f.val)
		}
	}
	return nil
}

func dedupeProviders(providers []model.Provider) []model.Provider {
	if len(providers) == 0 {
		return nil
	}
	seen := make(map[model.Provider]bool, len(providers))
	out := make([]model.Provider, 0, len(providers))
	for _, p := range providers {
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func sanitizeTrendKeyword(raw string) string {
	s := security.SanitizeTerminal(raw)
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 80 {
		runes := []rune(s)
		s = strings.TrimSpace(string(runes[:80]))
	}
	return s
}

var hintStopWords = map[string]bool{
	"a": true, "an": true, "the": true, "is": true, "are": true, "was": true,
	"were": true, "be": true, "been": true, "being": true, "of": true, "for": true,
	"to": true, "in": true, "on": true, "at": true, "by": true, "with": true,
	"about": true, "and": true, "or": true, "but": true, "not": true, "if": true,
	"what": true, "which": true, "who": true, "whom": true, "whose": true,
	"where": true, "when": true, "why": true, "how": true, "should": true,
	"would": true, "could": true, "can": true, "do": true, "does": true, "did": true,
	"i": true, "we": true, "you": true, "they": true, "it": true, "my": true,
	"use": true, "vs": false,
}

func deriveTrendKeywordHint(query string) string {
	cleaned := security.SanitizeTerminal(query)
	var b strings.Builder
	for _, r := range cleaned {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '+' || r == '.' || unicode.IsSpace(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	words := strings.Fields(b.String())
	if len(words) == 0 {
		return ""
	}
	kept := make([]string, 0, 5)
	for _, w := range words {
		low := strings.ToLower(w)
		if hintStopWords[low] {
			continue
		}
		kept = append(kept, w)
		if len(kept) >= 5 {
			break
		}
	}
	if len(kept) == 0 {
		limit := len(words)
		if limit > 5 {
			limit = 5
		}
		kept = words[:limit]
	}
	return sanitizeTrendKeyword(strings.Join(kept, " "))
}
