package model

import "context"

// AdapterEvent carries an incremental result or status emitted during Adapter.Search.
// At least one pointer field is populated per event.
type AdapterEvent struct {
	Source *Source           `json:"source,omitempty"`
	Trend  *TopicTrendReport `json:"trend,omitempty"`
	Status *ProviderStatus   `json:"status,omitempty"`
}

// AdapterMeta describes a registered provider adapter and its honest availability (BR-1, BR-2).
type AdapterMeta struct {
	Slug                 string            `json:"slug"`
	Provider             Provider          `json:"provider"`
	Backend              string            `json:"backend"`
	Version              string            `json:"version"`
	AvailabilityClass    AvailabilityClass `json:"availability_class"`
	SupportsSearch       bool              `json:"supports_search"`
	SupportsThreadEnrich bool              `json:"supports_thread_enrich"`
	Notes                string            `json:"notes,omitempty"`
}

// Adapter defines the replaceable provider contract (BR-1).
// Swapping a backend implementation must not require changes to the orchestrator, schema, or report pipeline.
type Adapter interface {
	// Meta returns static descriptor and availability metadata for this adapter instance.
	Meta() AdapterMeta
	// Search executes a bounded query and streams optional events via emit (which may be nil).
	// It returns the authoritative final ProviderStatus for the run.
	Search(ctx context.Context, req SearchRequest, limits ModeLimits, emit func(AdapterEvent)) (ProviderStatus, error)
	// HealthCheck performs a minimal probe against the adapter backend for daily smoke tests (BR-3).
	HealthCheck(ctx context.Context) (SmokeTestRun, error)
}

// GoogleAIModeBackend identifies the optional Browserless-backed Python client.
const GoogleAIModeBackend = "google-ai-mode-py"

// IsGoogleAIAnswer distinguishes the answer from the accompanying references.
func (s Source) IsGoogleAIAnswer() bool {
	return s.AdapterBackend == GoogleAIModeBackend && s.Upstream != nil && *s.Upstream == "google_ai_mode" && s.BodyExcerpt != ""
}
