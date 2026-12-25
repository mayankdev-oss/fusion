package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
)

// ModeLimits defines bounded retrieval and context caps for a single search (TRD §5, §9.2).
// A value of 0 means that dimension is disabled.
type ModeLimits struct {
	RedditDistinctPosts   int `json:"reddit_distinct_posts"`
	RedditComments        int `json:"reddit_comments"`
	RedditCommentsPerPost int `json:"reddit_comments_per_post,omitempty"`
	RedditEnrichmentPosts int `json:"reddit_enrichment_posts"`
	RedditReplyDepth      int `json:"reddit_reply_depth"`
	XItems                int `json:"x_items"`
	XInitialItems         int `json:"x_initial_items,omitempty"`
	XConversationItems    int `json:"x_conversation_items,omitempty"`
	XConversations        int `json:"x_conversations"`
	SearXNGResults        int `json:"searxng_results"`
	KeywordTerms          int `json:"keyword_terms"`
	KeywordRegions        int `json:"keyword_regions"`
	MaxEvidenceGroups     int `json:"max_evidence_groups"`
	DeadlineSeconds       int `json:"deadline_seconds,omitempty"`
	InputTokenBudget      int `json:"input_token_budget,omitempty"`
	MaxCompletionTokens   int `json:"max_completion_tokens,omitempty"`
}

// DefaultModeLimits returns the exact v0.3 TRD §9.2 / §10 caps for the given mode.
// Unknown modes fall back to ModeQuick defaults.
func DefaultModeLimits(mode Mode) ModeLimits {
	switch mode {
	case ModeDeep:
		return ModeLimits{
			RedditDistinctPosts:   25,
			RedditComments:        50,
			RedditCommentsPerPost: 10,
			RedditEnrichmentPosts: 5,
			RedditReplyDepth:      3,
			XItems:                50,
			XInitialItems:         35,
			XConversationItems:    15,
			XConversations:        2,
			SearXNGResults:        20,
			KeywordTerms:          1,
			KeywordRegions:        1,
			MaxEvidenceGroups:     24,
			DeadlineSeconds:       110,
			InputTokenBudget:      8000,
			MaxCompletionTokens:   1500,
		}
	default:
		return ModeLimits{
			RedditDistinctPosts:   10,
			RedditComments:        20,
			RedditCommentsPerPost: 2,
			RedditEnrichmentPosts: 0,
			RedditReplyDepth:      2,
			XItems:                25,
			XInitialItems:         25,
			XConversationItems:    0,
			XConversations:        0,
			SearXNGResults:        20,
			KeywordTerms:          1,
			KeywordRegions:        1,
			MaxEvidenceGroups:     18,
			DeadlineSeconds:       65,
			InputTokenBudget:      8000,
			MaxCompletionTokens:   1500,
		}
	}
}

// PermissionScope records explicit per-provider authorization flags for each operation.
// Self-hosting and having no API key do not grant rights (PRD §3, TRD §8).
type PermissionScope struct {
	Collect        bool   `json:"collect" toml:"collect"`
	Display        bool   `json:"display" toml:"display"`
	Cache          bool   `json:"cache" toml:"cache"`
	InferenceLocal bool   `json:"inference_local" toml:"inference_local"`
	InferenceGroq  bool   `json:"inference_groq" toml:"inference_groq"`
	Export         bool   `json:"export" toml:"export"`
	Notes          string `json:"notes,omitempty" toml:"notes,omitempty"`
}

// SearchRequest describes a single bounded research request (TRD §5).
type SearchRequest struct {
	SearchID            uuid.UUID        `json:"search_id"`
	Query               string           `json:"query"`
	Mode                Mode             `json:"mode"`
	Providers           []Provider       `json:"providers"`
	Geo                 string           `json:"geo"`
	Locale              string           `json:"locale"`
	TimeRange           TimeRange        `json:"time_range"`
	TrendKeyword        *string          `json:"trend_keyword"`
	Limits              ModeLimits       `json:"limits"`
	AIEnabled           bool             `json:"ai_enabled"`
	InferenceBackend    InferenceBackend `json:"inference_backend"`
	EnrichmentEnabled   bool             `json:"enrichment_enabled"`
	MaxEstimatedCostUSD MicroUSD         `json:"max_estimated_cost_usd"`
}

// Source represents a normalized, attributed piece of evidence (TRD §5).
type Source struct {
	ID                string            `json:"id"`
	Provider          Provider          `json:"provider"`
	AdapterSlug       string            `json:"adapter_slug"`
	AdapterBackend    string            `json:"adapter_backend"`
	AdapterVersion    *string           `json:"adapter_version"`
	AvailabilityClass AvailabilityClass `json:"availability_class"`
	ProviderItemID    *string           `json:"provider_item_id"`
	Upstream          *string           `json:"upstream"`
	CanonicalURL      string            `json:"canonical_url"`
	LinkKind          LinkKind          `json:"link_kind"`
	Title             *string           `json:"title"`
	BodyExcerpt       string            `json:"body_excerpt"`
	PublishedAt       *time.Time        `json:"published_at"`
	RetrievedAt       time.Time         `json:"retrieved_at"`
	EvidenceKind      EvidenceKind      `json:"evidence_kind"`
	ParentProviderID  *string           `json:"parent_provider_id"`
	RootProviderID    *string           `json:"root_provider_id"`
	ParentSourceID    *string           `json:"parent_source_id"`
	RootSourceID      *string           `json:"root_source_id"`
	ReplyDepth        *int              `json:"reply_depth"`
	Community         *string           `json:"community"`
	Engagement        map[string]int    `json:"engagement"`
	ProviderRank      *int              `json:"provider_rank"`
	Rank              *float64          `json:"rank"`
	EvidenceLabel     EvidenceLabel     `json:"evidence_label"`
	PermissionScope   PermissionScope   `json:"permission_scope"`
	IsDemo            bool              `json:"is_demo,omitempty"`
}

// TopicTrendPoint is a single normalized observation in a Google Trends time series.
// Interest is nil when missing/unavailable; unknown is never converted to zero.
type TopicTrendPoint struct {
	Timestamp time.Time `json:"timestamp"`
	Interest  *int      `json:"interest"`
	Partial   *bool     `json:"partial"`
}

// RelatedQuery represents a related top or rising search term returned by Trends Explore.
type RelatedQuery struct {
	Query string `json:"query"`
	Value *int   `json:"value,omitempty"`
	Label string `json:"label,omitempty"`
}

// RegionInterest represents relative search interest for a single subregion/country.
type RegionInterest struct {
	Region   string `json:"region"`
	Interest *int   `json:"interest"`
}

// TopicTrendReport captures normalized query-specific interest-over-time data (TRD §5).
type TopicTrendReport struct {
	SourceID       string            `json:"source_id"`
	Keyword        string            `json:"keyword"`
	Geo            string            `json:"geo"`
	RangeStart     time.Time         `json:"range_start"`
	RangeEnd       time.Time         `json:"range_end"`
	SearchType     string            `json:"search_type"`
	RetrievedAt    time.Time         `json:"retrieved_at"`
	Normalization  string            `json:"normalization"`
	Timeline       []TopicTrendPoint `json:"timeline"`
	RelatedTop     []RelatedQuery    `json:"related_top,omitempty"`
	RelatedRising  []RelatedQuery    `json:"related_rising,omitempty"`
	RegionInterest []RegionInterest  `json:"region_interest,omitempty"`
	DataStatus     TrendDataStatus   `json:"data_status"`
	ReportURL      string            `json:"report_url,omitempty"`
	LinkKind       LinkKind          `json:"link_kind,omitempty"`
}

// TrendingNowItem represents one discovery entry from the Trending Now RSS dashboard (TRD §5).
type TrendingNowItem struct {
	Keyword        string     `json:"keyword"`
	Geo            string     `json:"geo"`
	ObservedAt     time.Time  `json:"observed_at"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	ReportedVolume *string    `json:"reported_volume,omitempty"`
	GrowthPct      *float64   `json:"growth_pct,omitempty"`
	RelatedQueries []string   `json:"related_queries,omitempty"`
	NewsLinks      []string   `json:"news_links,omitempty"`
	OriginalURL    *string    `json:"original_url,omitempty"`
}

// ProviderStatus reports execution outcome, availability, circuit state, and cost for one adapter run.
type ProviderStatus struct {
	Provider          Provider          `json:"provider"`
	AdapterSlug       string            `json:"adapter_slug"`
	AdapterBackend    string            `json:"adapter_backend"`
	Stage             string            `json:"stage"`
	State             ProviderState     `json:"state"`
	ResultCount       int               `json:"result_count"`
	SkippedCount      int               `json:"skipped_count"`
	AvailabilityClass AvailabilityClass `json:"availability_class"`
	ErrorCode         *string           `json:"error_code,omitempty"`
	DegradedReason    *string           `json:"degraded_reason,omitempty"`
	CircuitState      CircuitState      `json:"circuit_state"`
	ElapsedMS         int64             `json:"elapsed_ms"`
	CostUSD           *MicroUSD         `json:"cost_usd,omitempty"`
	CostState         CostState         `json:"cost_state"`
	FiltersApplied    map[string]any    `json:"filters_applied,omitempty"`
}

// EvidenceSnapshot freezes the authorized evidence set fed to synthesis (TRD §5).
// DegradedProviders must be reflected in Report.Limitations and UI banners (BR-11).
type EvidenceSnapshot struct {
	SearchID           uuid.UUID        `json:"search_id"`
	SnapshotHash       string           `json:"snapshot_hash"`
	SourceIDs          []string         `json:"source_ids"`
	SourcesForModel    []Source         `json:"sources_for_model"`
	ProviderStatuses   []ProviderStatus `json:"provider_statuses"`
	DegradedProviders  []string         `json:"degraded_providers"`
	TopicTrendSourceID *string          `json:"topic_trend_source_id,omitempty"`
	RetrievalFilters   map[string]any   `json:"retrieval_filters,omitempty"`
	GeneratedAt        time.Time        `json:"generated_at"`
}

// CitedStatement is a statement paired with its verified snapshot citation IDs.
type CitedStatement struct {
	Text        string   `json:"text"`
	CitationIDs []string `json:"citation_ids"`
}

// UnmarshalJSON enforces strict object decoding (all fields required, additionalProperties: false).
func (c *CitedStatement) UnmarshalJSON(data []byte) error {
	var raw struct {
		Text        *string   `json:"text"`
		CitationIDs *[]string `json:"citation_ids"`
	}
	if err := decodeStrictObject(data, &raw); err != nil {
		return fmt.Errorf("invalid CitedStatement: %w", err)
	}
	if raw.Text == nil {
		return errors.New("invalid CitedStatement: missing required field \"text\"")
	}
	if raw.CitationIDs == nil {
		return errors.New("invalid CitedStatement: missing required field \"citation_ids\"")
	}
	c.Text = *raw.Text
	c.CitationIDs = *raw.CitationIDs
	return nil
}

// TrendContext holds the report's query-specific Google Trends commentary and status.
type TrendContext struct {
	Text        string             `json:"text"`
	CitationIDs []string           `json:"citation_ids"`
	Status      TrendContextStatus `json:"status"`
}

// UnmarshalJSON enforces strict object decoding (all fields required, additionalProperties: false).
func (t *TrendContext) UnmarshalJSON(data []byte) error {
	var raw struct {
		Text        *string             `json:"text"`
		CitationIDs *[]string           `json:"citation_ids"`
		Status      *TrendContextStatus `json:"status"`
	}
	if err := decodeStrictObject(data, &raw); err != nil {
		return fmt.Errorf("invalid TrendContext: %w", err)
	}
	if raw.Text == nil {
		return errors.New("invalid TrendContext: missing required field \"text\"")
	}
	if raw.CitationIDs == nil {
		return errors.New("invalid TrendContext: missing required field \"citation_ids\"")
	}
	if raw.Status == nil {
		return errors.New("invalid TrendContext: missing required field \"status\"")
	}
	if !raw.Status.Valid() {
		return fmt.Errorf("invalid TrendContext: unknown status %q", *raw.Status)
	}
	t.Text = *raw.Text
	t.CitationIDs = *raw.CitationIDs
	t.Status = *raw.Status
	return nil
}

// Report is the strict JSON synthesis output schema defined in TRD §5.
// All fields are required and additionalProperties are rejected during decoding.
type Report struct {
	ShortAnswer          CitedStatement   `json:"short_answer"`
	Findings             []CitedStatement `json:"findings"`
	Disagreements        []CitedStatement `json:"disagreements"`
	TrendContext         TrendContext     `json:"trend_context"`
	Limitations          []string         `json:"limitations"`
	Conclusion           CitedStatement   `json:"conclusion"`
	Coverage             CoverageLevel    `json:"coverage"`
	InsufficientEvidence bool             `json:"insufficient_evidence"`
}

// UnmarshalJSON enforces strict TRD §5 schema decoding (all fields required, no extra keys).
func (r *Report) UnmarshalJSON(data []byte) error {
	var raw struct {
		ShortAnswer          *CitedStatement   `json:"short_answer"`
		Findings             *[]CitedStatement `json:"findings"`
		Disagreements        *[]CitedStatement `json:"disagreements"`
		TrendContext         *TrendContext     `json:"trend_context"`
		Limitations          *[]string         `json:"limitations"`
		Conclusion           *CitedStatement   `json:"conclusion"`
		Coverage             *CoverageLevel    `json:"coverage"`
		InsufficientEvidence *bool             `json:"insufficient_evidence"`
	}
	if err := decodeStrictObject(data, &raw); err != nil {
		return fmt.Errorf("invalid Report: %w", err)
	}
	switch {
	case raw.ShortAnswer == nil:
		return errors.New("invalid Report: missing required field \"short_answer\"")
	case raw.Findings == nil:
		return errors.New("invalid Report: missing required field \"findings\"")
	case raw.Disagreements == nil:
		return errors.New("invalid Report: missing required field \"disagreements\"")
	case raw.TrendContext == nil:
		return errors.New("invalid Report: missing required field \"trend_context\"")
	case raw.Limitations == nil:
		return errors.New("invalid Report: missing required field \"limitations\"")
	case raw.Conclusion == nil:
		return errors.New("invalid Report: missing required field \"conclusion\"")
	case raw.Coverage == nil:
		return errors.New("invalid Report: missing required field \"coverage\"")
	case raw.InsufficientEvidence == nil:
		return errors.New("invalid Report: missing required field \"insufficient_evidence\"")
	}
	if !raw.Coverage.Valid() {
		return fmt.Errorf("invalid Report: unknown coverage %q", *raw.Coverage)
	}

	r.ShortAnswer = *raw.ShortAnswer
	r.Findings = *raw.Findings
	r.Disagreements = *raw.Disagreements
	r.TrendContext = *raw.TrendContext
	r.Limitations = *raw.Limitations
	r.Conclusion = *raw.Conclusion
	r.Coverage = *raw.Coverage
	r.InsufficientEvidence = *raw.InsufficientEvidence
	return nil
}

// decodeStrictObject decodes a single JSON object into dst, rejecting unknown fields,
// null values where an object is expected, and trailing JSON tokens.
func decodeStrictObject(data []byte, dst any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

// AdapterManifestEntry records pinned adapter versions and tested metadata (BR-12, TRD §8).
type AdapterManifestEntry struct {
	AdapterSlug       string            `json:"adapter_slug"`
	Version           string            `json:"version"`
	AvailabilityClass AvailabilityClass `json:"availability_class"`
	Permissions       PermissionScope   `json:"permissions"`
	SmokeTestAt       *time.Time        `json:"smoke_test_at,omitempty"`
	Notes             string            `json:"notes,omitempty"`
}

// AdapterHealth persists circuit-breaker and consecutive-failure tracking per adapter/backend (BR-4, TRD §8).
type AdapterHealth struct {
	AdapterSlug         string       `json:"adapter_slug"`
	Backend             string       `json:"backend"`
	LastSuccessAt       *time.Time   `json:"last_success_at,omitempty"`
	LastFailureAt       *time.Time   `json:"last_failure_at,omitempty"`
	ConsecutiveFailures int          `json:"consecutive_failures"`
	CircuitState        CircuitState `json:"circuit_state"`
	CooldownUntil       *time.Time   `json:"cooldown_until,omitempty"`
	LastErrorCode       *string      `json:"last_error_code,omitempty"`
}

// SmokeTestRun records one minimal probe execution for an adapter (BR-3, TRD §8).
type SmokeTestRun struct {
	ID          string    `json:"id"`
	AdapterSlug string    `json:"adapter_slug"`
	Backend     string    `json:"backend"`
	StartedAt   time.Time `json:"started_at"`
	Result      string    `json:"result"`
	Detail      string    `json:"detail,omitempty"`
	ElapsedMS   int64     `json:"elapsed_ms,omitempty"`
}

// SpendLedgerEntry records local ($0.00) or optional Groq budget reservations and receipts (TRD §8).
type SpendLedgerEntry struct {
	ReservationID string    `json:"reservation_id"`
	Day           string    `json:"day"`
	Provider      string    `json:"provider"`
	Estimate      MicroUSD  `json:"estimate"`
	Actual        *MicroUSD `json:"actual,omitempty"`
	Status        CostState `json:"status"`
}

// SearchRecord represents a persisted search header row in SQLite (TRD §8).
type SearchRecord struct {
	ID          uuid.UUID `json:"id"`
	Query       string    `json:"query"`
	FiltersJSON string    `json:"filters_json"`
	CreatedAt   time.Time `json:"created_at"`
	Status      string    `json:"status"`
}

// SourceEdge represents a parent/root relationship between normalized discussion sources (TRD §8).
type SourceEdge struct {
	SearchID       uuid.UUID `json:"search_id"`
	ChildSourceID  string    `json:"child_source_id"`
	ParentSourceID *string   `json:"parent_source_id,omitempty"`
	RootSourceID   *string   `json:"root_source_id,omitempty"`
	Relation       string    `json:"relation"`
}
