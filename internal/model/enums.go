// Package model defines the v0.3 domain types, enums, money arithmetic,
// strict report JSON decoding, and replaceable adapter contracts for fusion.
package model

// Mode selects the research preset and bounded retrieval caps.
type Mode string

const (
	ModeQuick Mode = "quick"
	ModeDeep  Mode = "deep"
)

// Valid reports whether m is a supported research mode.
func (m Mode) Valid() bool {
	return m == ModeQuick || m == ModeDeep
}

// Provider identifies a logical evidence source platform.
type Provider string

const (
	ProviderReddit      Provider = "reddit"
	ProviderX           Provider = "x"
	ProviderGoogle      Provider = "google"
	ProviderTopicTrends Provider = "topic_trends"
)

// Valid reports whether p is a supported provider identifier.
func (p Provider) Valid() bool {
	switch p {
	case ProviderReddit, ProviderX, ProviderGoogle, ProviderTopicTrends:
		return true
	default:
		return false
	}
}

// TimeRange represents the requested publication or trend lookback window.
type TimeRange string

const (
	TimeRangeDay   TimeRange = "day"
	TimeRangeWeek  TimeRange = "week"
	TimeRangeMonth TimeRange = "month"
	TimeRangeYear  TimeRange = "year"
	TimeRangeAll   TimeRange = "all"
)

// Valid reports whether t is a supported time range value.
func (t TimeRange) Valid() bool {
	switch t {
	case TimeRangeDay, TimeRangeWeek, TimeRangeMonth, TimeRangeYear, TimeRangeAll:
		return true
	default:
		return false
	}
}

// AvailabilityClass labels the honest operational reliability of an adapter (BR-2).
type AvailabilityClass string

const (
	AvailabilityReliable   AvailabilityClass = "reliable"
	AvailabilityBestEffort AvailabilityClass = "best_effort"
)

// Valid reports whether a is a valid availability class.
func (a AvailabilityClass) Valid() bool {
	return a == AvailabilityReliable || a == AvailabilityBestEffort
}

// CircuitState represents the per-adapter circuit breaker state (BR-4).
type CircuitState string

const (
	CircuitClosed   CircuitState = "closed"
	CircuitOpen     CircuitState = "open"
	CircuitHalfOpen CircuitState = "half_open"
)

// Valid reports whether c is a valid circuit breaker state.
func (c CircuitState) Valid() bool {
	switch c {
	case CircuitClosed, CircuitOpen, CircuitHalfOpen:
		return true
	default:
		return false
	}
}

// InferenceBackend selects local synthesis (default) or explicit opt-in Groq.
type InferenceBackend string

const (
	InferenceLocal InferenceBackend = "local"
	InferenceGroq  InferenceBackend = "groq"
)

// Valid reports whether b is a supported inference backend.
func (b InferenceBackend) Valid() bool {
	return b == InferenceLocal || b == InferenceGroq
}

// LocalRuntime selects the local inference execution engine.
type LocalRuntime string

const (
	RuntimeLlamaCpp LocalRuntime = "llama_cpp"
	RuntimeOllama   LocalRuntime = "ollama"
)

// Valid reports whether r is a supported local runtime.
func (r LocalRuntime) Valid() bool {
	return r == RuntimeLlamaCpp || r == RuntimeOllama
}

// LinkKind distinguishes provider-supplied URLs from app-constructed Trends links.
type LinkKind string

const (
	LinkOriginal                 LinkKind = "original"
	LinkConstructedTrendsExplore LinkKind = "constructed_trends_explore"
)

// Valid reports whether k is a valid link kind.
func (k LinkKind) Valid() bool {
	return k == LinkOriginal || k == LinkConstructedTrendsExplore
}

// EvidenceKind identifies the concrete form of a normalized Source record.
type EvidenceKind string

const (
	EvidenceKindRedditPost    EvidenceKind = "reddit_post"
	EvidenceKindRedditComment EvidenceKind = "reddit_comment"
	EvidenceKindXPost         EvidenceKind = "x_post"
	EvidenceKindXReply        EvidenceKind = "x_reply"
	EvidenceKindSERPSnippet   EvidenceKind = "serp_snippet"
	EvidenceKindTrendReport   EvidenceKind = "trend_report"
)

// Valid reports whether k is a valid evidence kind.
func (k EvidenceKind) Valid() bool {
	switch k {
	case EvidenceKindRedditPost,
		EvidenceKindRedditComment,
		EvidenceKindXPost,
		EvidenceKindXReply,
		EvidenceKindSERPSnippet,
		EvidenceKindTrendReport:
		return true
	default:
		return false
	}
}

// EvidenceLabel provides a provenance hint (not a truth rating) for a Source.
type EvidenceLabel string

const (
	EvidenceOfficialFirstParty   EvidenceLabel = "official/first_party"
	EvidenceIndependentReporting EvidenceLabel = "independent_reporting"
	EvidenceCommunityAnecdote    EvidenceLabel = "community_anecdote"
	EvidenceSearchSnippet        EvidenceLabel = "search_snippet"
	EvidenceNormalizedTrend      EvidenceLabel = "normalized_trend"
)

// Valid reports whether l is a valid evidence provenance label.
func (l EvidenceLabel) Valid() bool {
	switch l {
	case EvidenceOfficialFirstParty,
		EvidenceIndependentReporting,
		EvidenceCommunityAnecdote,
		EvidenceSearchSnippet,
		EvidenceNormalizedTrend:
		return true
	default:
		return false
	}
}

// TrendDataStatus reports the completeness of a TopicTrendReport.
type TrendDataStatus string

const (
	TrendDataAvailable    TrendDataStatus = "available"
	TrendDataPartial      TrendDataStatus = "partial"
	TrendDataInsufficient TrendDataStatus = "insufficient"
	TrendDataFailed       TrendDataStatus = "failed"
)

// Valid reports whether s is a valid trend data status.
func (s TrendDataStatus) Valid() bool {
	switch s {
	case TrendDataAvailable, TrendDataPartial, TrendDataInsufficient, TrendDataFailed:
		return true
	default:
		return false
	}
}

// TrendContextStatus reports how Trends context applies to a synthesized Report.
type TrendContextStatus string

const (
	TrendContextAvailable    TrendContextStatus = "available"
	TrendContextInsufficient TrendContextStatus = "insufficient"
	TrendContextNotRequested TrendContextStatus = "not_requested"
	TrendContextFailed       TrendContextStatus = "failed"
	TrendContextNotRelevant  TrendContextStatus = "not_relevant"
)

// Valid reports whether s is a valid trend context status.
func (s TrendContextStatus) Valid() bool {
	switch s {
	case TrendContextAvailable,
		TrendContextInsufficient,
		TrendContextNotRequested,
		TrendContextFailed,
		TrendContextNotRelevant:
		return true
	default:
		return false
	}
}

// ProviderState reports the final or intermediate execution state of a provider adapter.
type ProviderState string

const (
	ProviderOK                  ProviderState = "ok"
	ProviderPartial             ProviderState = "partial"
	ProviderDegraded            ProviderState = "degraded"
	ProviderFailed              ProviderState = "failed"
	ProviderSkippedCircuitOpen  ProviderState = "skipped_circuit_open"
	ProviderUnsupportedByConfig ProviderState = "unsupported_by_config"
	ProviderDisabled            ProviderState = "disabled"
	ProviderCancelled           ProviderState = "cancelled"
	ProviderTimeout             ProviderState = "timeout"
)

// Valid reports whether s is a valid provider state.
func (s ProviderState) Valid() bool {
	switch s {
	case ProviderOK,
		ProviderPartial,
		ProviderDegraded,
		ProviderFailed,
		ProviderSkippedCircuitOpen,
		ProviderUnsupportedByConfig,
		ProviderDisabled,
		ProviderCancelled,
		ProviderTimeout:
		return true
	default:
		return false
	}
}

// IsDegraded reports whether s represents a non-OK degraded/unavailable provider outcome
// that must be surfaced in EvidenceSnapshot.DegradedProviders and report limitations (BR-11).
func (s ProviderState) IsDegraded() bool {
	switch s {
	case ProviderPartial,
		ProviderDegraded,
		ProviderFailed,
		ProviderSkippedCircuitOpen,
		ProviderUnsupportedByConfig,
		ProviderTimeout:
		return true
	default:
		return false
	}
}

// CostState tracks whether a spend value is zero-local, estimated, reconciled, or unknown.
type CostState string

const (
	CostZeroLocal  CostState = "zero_local"
	CostEstimated  CostState = "estimated"
	CostReconciled CostState = "reconciled"
	CostUnknown    CostState = "unknown"
)

// Valid reports whether c is a valid cost state.
func (c CostState) Valid() bool {
	switch c {
	case CostZeroLocal, CostEstimated, CostReconciled, CostUnknown:
		return true
	default:
		return false
	}
}

// CoverageLevel is the qualitative evidence coverage rating reported by synthesis.
type CoverageLevel string

const (
	CoverageGood         CoverageLevel = "good"
	CoverageLimited      CoverageLevel = "limited"
	CoverageMinimal      CoverageLevel = "minimal"
	CoverageInsufficient CoverageLevel = "insufficient"
)

// Valid reports whether c is a valid coverage level.
func (c CoverageLevel) Valid() bool {
	switch c {
	case CoverageGood, CoverageLimited, CoverageMinimal, CoverageInsufficient:
		return true
	default:
		return false
	}
}
