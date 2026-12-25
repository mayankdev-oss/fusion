// Package research implements query planning, normalization, thread linking,
// ranking, frozen evidence snapshots, bounded LLM synthesis with strict
// citation validation, concurrent orchestration, and permission-gated exports
// for fusion v0.3.
package research

import (
	"context"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
)

// AdapterLookup resolves a registered provider adapter without coupling
// internal/research to internal/providers.
type AdapterLookup interface {
	Get(provider model.Provider) (model.Adapter, bool)
}

// ThreadEnricher is an optional capability implemented by adapters (such as
// Reddit in Deep mode) that support a bounded second-stage enrichment pass
// for selected post URLs.
type ThreadEnricher interface {
	EnrichThreads(
		ctx context.Context,
		req model.SearchRequest,
		postURLs []string,
		maxCommentsPerPost int,
		maxDepth int,
		emit func(model.AdapterEvent),
	) (model.ProviderStatus, error)
}

// HealthGate matches internal/storage.CircuitBreaker so the CLI can wire
// persistent circuit-breaker state without introducing a package dependency.
type HealthGate interface {
	Allow(slug, backend string, now time.Time) (allowed bool, state model.CircuitState, reason string)
	RecordSuccess(slug, backend string, now time.Time) error
	RecordFailure(slug, backend, errCode string, openImmediately bool, now time.Time) (model.AdapterHealth, error)
}

// SpendRecorder matches internal/storage.DB budget methods for local ($0.00)
// and optional Groq reservation/reconciliation tracking.
type SpendRecorder interface {
	RecordLocalZero(day, provider string) error
	Reserve(ctx context.Context, day, provider string, estimate, softLimit model.MicroUSD) (string, error)
	Reconcile(reservationID string, actual *model.MicroUSD, status string) error
}

// LLMRequest represents a single bounded, non-streaming, tool-free completion request.
type LLMRequest struct {
	SystemPrompt        string         `json:"system_prompt"`
	UserPrompt          string         `json:"user_prompt"`
	MaxCompletionTokens int            `json:"max_completion_tokens"`
	Temperature         float64        `json:"temperature"`
	JSONSchema          map[string]any `json:"json_schema,omitempty"`
}

// LLMResponse captures the raw completion text and optional provider usage receipt.
// ActualCostUSD is nil when the provider did not report exact cost (never guessed as zero for cloud).
type LLMResponse struct {
	Text             string          `json:"text"`
	Model            string          `json:"model"`
	PromptTokens     int             `json:"prompt_tokens,omitempty"`
	CompletionTokens int             `json:"completion_tokens,omitempty"`
	ActualCostUSD    *model.MicroUSD `json:"actual_cost_usd,omitempty"`
	ElapsedMS        int64           `json:"elapsed_ms,omitempty"`
}

// LLMClient abstracts a non-streaming OpenAI-compatible or local stub synthesis client.
// No model tool calls and no streaming tokens are used in v0.3.
type LLMClient interface {
	Name() string
	Backend() model.InferenceBackend
	Model() string
	Complete(ctx context.Context, req LLMRequest) (LLMResponse, error)
}
