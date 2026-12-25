package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/providers"
	"github.com/mayankdev-oss/fusion/internal/research"
	"github.com/mayankdev-oss/fusion/internal/security"
	"github.com/mayankdev-oss/fusion/internal/storage"
)

// Compile-time assertions confirming upstream packages directly satisfy research interfaces.
var (
	_ research.AdapterLookup  = (*providers.Registry)(nil)
	_ research.ThreadEnricher = (*providers.RedditLocalAdapter)(nil)
	_ research.HealthGate     = (*storage.CircuitBreaker)(nil)
	_ research.HealthGate     = demoHealthGate{}
	_ research.SpendRecorder  = (*storage.DB)(nil)
)

// demoHealthGate isolates --demo runs from persistent SQLite adapter_health so
// simulated demo degradations (e.g. degraded-reddit 403) never open real circuit breakers.
type demoHealthGate struct{}

func (demoHealthGate) Allow(slug, backend string, now time.Time) (bool, model.CircuitState, string) {
	_, _, _ = slug, backend, now
	return true, model.CircuitClosed, ""
}

func (demoHealthGate) RecordSuccess(slug, backend string, now time.Time) error {
	_, _, _ = slug, backend, now
	return nil
}

func (demoHealthGate) RecordFailure(slug, backend, errCode string, openImmediately bool, now time.Time) (model.AdapterHealth, error) {
	_, _ = errCode, openImmediately
	return model.AdapterHealth{
		AdapterSlug:  slug,
		Backend:      backend,
		CircuitState: model.CircuitClosed,
	}, nil
}

// SearchMetadata is persisted inside searches.filters_json so export and resynth
// can faithfully reconstruct a frozen EvidenceSnapshot from SQLite.
type SearchMetadata struct {
	Mode               model.Mode             `json:"mode"`
	Geo                string                 `json:"geo"`
	Locale             string                 `json:"locale"`
	TimeRange          model.TimeRange        `json:"time_range"`
	TrendKeyword       *string                `json:"trend_keyword,omitempty"`
	Providers          []model.Provider       `json:"providers"`
	IsDemo             bool                   `json:"is_demo,omitempty"`
	DemoScenario       string                 `json:"demo_scenario,omitempty"`
	AIEnabled          bool                   `json:"ai_enabled"`
	InferenceBackend   model.InferenceBackend `json:"inference_backend"`
	SnapshotHash       string                 `json:"snapshot_hash,omitempty"`
	SourceIDs          []string               `json:"source_ids,omitempty"`
	DegradedProviders  []string               `json:"degraded_providers,omitempty"`
	ProviderStatuses   []model.ProviderStatus `json:"provider_statuses,omitempty"`
	TopicTrendSourceID *string                `json:"topic_trend_source_id,omitempty"`
	LocalModelNotice   string                 `json:"local_model_notice,omitempty"`
	EstimatedCost      model.MicroUSD         `json:"estimated_cost"`
	CostState          model.CostState        `json:"cost_state"`
	GeneratedAt        time.Time              `json:"generated_at,omitempty"`
}

// HelperStatus describes the availability of an optional external Python helper binary.
type HelperStatus struct {
	Name      string `json:"name"`
	Adapter   string `json:"adapter"`
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
	Note      string `json:"note"`
}

// DoctorCheckRow summarizes one adapter's health, availability, manifest version check, and alert status.
type DoctorCheckRow struct {
	Provider          model.Provider          `json:"provider"`
	AdapterSlug       string                  `json:"adapter_slug"`
	Backend           string                  `json:"backend"`
	Version           string                  `json:"version"`
	AvailabilityClass model.AvailabilityClass `json:"availability_class"`
	Result            string                  `json:"result"`
	StatusLabel       string                  `json:"status_label"`
	Detail            string                  `json:"detail"`
	ElapsedMS         int64                   `json:"elapsed_ms"`
	ConsecutiveFails  int                     `json:"consecutive_failures"`
	CircuitState      model.CircuitState      `json:"circuit_state"`
	Alert             bool                    `json:"alert"`
	VersionMismatch   bool                    `json:"version_mismatch,omitempty"`
	VersionWarning    string                  `json:"version_warning,omitempty"`
}

// DoctorReport aggregates doctor check output for text or JSON rendering.
type DoctorReport struct {
	Demo     bool             `json:"demo"`
	Local    bool             `json:"local"`
	DBPath   string           `json:"db_path"`
	Checks   []DoctorCheckRow `json:"checks"`
	Helpers  []HelperStatus   `json:"optional_helpers"`
	Warnings []string         `json:"warnings,omitempty"`
}

// HealthReport aggregates health/circuit/manifest/smoke output for text or JSON rendering.
type HealthReport struct {
	DBPath            string                       `json:"db_path"`
	FailureThreshold  int                          `json:"failure_threshold"`
	Alerts            []string                     `json:"alerts,omitempty"`
	AdapterHealth     []model.AdapterHealth        `json:"adapter_health"`
	Manifest          []model.AdapterManifestEntry `json:"manifest"`
	RecentSmokeTests  []model.SmokeTestRun         `json:"recent_smoke_tests"`
}

func loadConfigAndPolicy(configPath string, demo bool) (config.Config, *security.Policy, bool, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return config.Config{}, nil, false, err
	}
	if demo {
		cfg.Demo = true
	}
	_, envDBSet := os.LookupEnv("FUSION_DB_PATH")
	explicitDB := strings.TrimSpace(configPath) != "" || envDBSet
	policy := security.NewPolicy(cfg.Permissions, demo || cfg.Demo)
	return cfg, policy, explicitDB, nil
}

func openStorage(dbPath string, inMemory bool) (*storage.DB, error) {
	if inMemory {
		return storage.Open(":memory:")
	}
	if strings.TrimSpace(dbPath) == "" {
		dbPath = "fusion.db"
	}
	return storage.Open(dbPath)
}

func newCircuitBreaker(db *storage.DB, cfg config.Config) *storage.CircuitBreaker {
	cooldown := time.Duration(cfg.Health.CircuitCooldownMinutes) * time.Minute
	return storage.NewCircuitBreaker(db, cooldown, cfg.Health.FailureAlertThreshold)
}

func parseDemoScenario(raw string) (providers.DemoScenario, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default":
		return providers.DemoScenarioDefault, nil
	case "degraded-reddit", "degraded_reddit", "degraded_reddit_403":
		return providers.DemoScenarioDegradedReddit, nil
	case "x-unsupported", "x_unsupported", "x_unsupported_by_config":
		return providers.DemoScenarioXUnsupported, nil
	case "low-trends", "low_trends", "low_volume_trends":
		return providers.DemoScenarioLowTrends, nil
	default:
		return "", fmt.Errorf("unknown --demo-scenario %q (expected default, degraded-reddit, x-unsupported, or low-trends)", raw)
	}
}

func parseProvidersCSV(raw string) ([]model.Provider, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	seen := make(map[model.Provider]bool, len(parts))
	out := make([]model.Provider, 0, len(parts))
	for _, p := range parts {
		s := strings.ToLower(strings.TrimSpace(p))
		if s == "" {
			continue
		}
		prov := model.Provider(s)
		if !prov.Valid() {
			return nil, fmt.Errorf("unknown provider %q (expected reddit, x, google, topic_trends)", s)
		}
		if !seen[prov] {
			seen[prov] = true
			out = append(out, prov)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func buildRegistry(cfg config.Config, demo bool, scenario providers.DemoScenario, client *http.Client) *providers.Registry {
	if demo {
		return providers.BuildDemoRegistryWithScenario(scenario)
	}
	return providers.BuildLiveRegistry(cfg, client)
}

func buildLocalLLMClient(cfg config.Config, demo bool) research.LLMClient {
	if demo {
		return research.StubLocalClient{}
	}
	if cfg.Inference.LocalRuntime == model.RuntimeOllama {
		return research.NewOllamaClient(cfg.Inference.OllamaURL, cfg.Inference.LocalModel, nil)
	}
	baseURL := research.DefaultLlamaCppBaseURL
	if strings.TrimSpace(cfg.Inference.OllamaURL) != "" && cfg.Inference.OllamaURL != research.DefaultOllamaBaseURL {
		baseURL = cfg.Inference.OllamaURL
	}
	return research.NewLlamaCppClient(baseURL, cfg.Inference.LocalModel, nil)
}

func seedManifest(db *storage.DB) error {
	for _, entry := range providers.DefaultManifest() {
		if err := db.UpsertManifest(entry); err != nil {
			return err
		}
	}
	return nil
}

func checkOptionalHelpers() []HelperStatus {
	helpers := []HelperStatus{
		{
			Name:    "reddrix",
			Adapter: "reddit_local",
			Note:    "optional external Reddit helper (best_effort; stealth=adaptive default)",
		},
		{
			Name:    "trendspyg",
			Adapter: "trends_local",
			Note:    "optional external Google Trends Explore helper (best_effort; Trending Now RSS is native Go)",
		},
	}
	for i := range helpers {
		path, err := exec.LookPath(helpers[i].Name)
		if err == nil {
			helpers[i].Installed = true
			helpers[i].Path = path
		}
	}
	return helpers
}

func recordSmokeHealth(cb *storage.CircuitBreaker, meta model.AdapterMeta, run model.SmokeTestRun, checkErr error, now time.Time) (model.AdapterHealth, bool) {
	if run.Result == "ok" && checkErr == nil {
		if err := cb.RecordSuccess(meta.Slug, meta.Backend, now); err == nil {
			if h, gErr := cb.GetHealth(meta.Slug, meta.Backend); gErr == nil {
				return h, false
			}
		}
		return model.AdapterHealth{
			AdapterSlug:  meta.Slug,
			Backend:      meta.Backend,
			CircuitState: model.CircuitClosed,
		}, false
	}

	errCode := run.Result
	if checkErr != nil {
		errCode = checkErr.Error()
	}
	openImmediately := providers.IsBlockError(checkErr)
	if h, err := cb.RecordFailure(meta.Slug, meta.Backend, errCode, openImmediately, now); err == nil {
		return h, cb.NeedsAlert(h)
	}
	return model.AdapterHealth{
		AdapterSlug:         meta.Slug,
		Backend:             meta.Backend,
		ConsecutiveFailures: 1,
		CircuitState:        model.CircuitClosed,
	}, false
}

func classifyDoctorLabel(meta model.AdapterMeta, run model.SmokeTestRun, checkErr error) string {
	detailLower := strings.ToLower(run.Detail)
	if checkErr != nil {
		detailLower += " " + strings.ToLower(checkErr.Error())
	}
	switch {
	case strings.Contains(detailLower, "unsupported_by_config"):
		return "unsupported_by_config"
	case strings.Contains(detailLower, "not installed") || strings.Contains(detailLower, "init_failed"):
		return "missing optional Python helper"
	case run.Result == "ok" && checkErr == nil:
		return string(meta.AvailabilityClass)
	default:
		return fmt.Sprintf("%s (fail)", meta.AvailabilityClass)
	}
}

func encodeSearchMetadata(meta SearchMetadata) string {
	b, err := json.Marshal(meta)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func decodeSearchMetadata(raw string) SearchMetadata {
	var meta SearchMetadata
	if strings.TrimSpace(raw) == "" {
		return meta
	}
	_ = json.Unmarshal([]byte(raw), &meta)
	return meta
}

func reconstructSnapshot(rec model.SearchRecord, meta SearchMetadata, sources []model.Source) (model.EvidenceSnapshot, map[string]model.Source) {
	byID := make(map[string]model.Source, len(sources))
	for _, s := range sources {
		byID[s.ID] = s
	}

	var orderedIDs []string
	if len(meta.SourceIDs) > 0 {
		for _, id := range meta.SourceIDs {
			if _, ok := byID[id]; ok {
				orderedIDs = append(orderedIDs, id)
			}
		}
	}
	if len(orderedIDs) == 0 {
		for _, s := range sources {
			orderedIDs = append(orderedIDs, s.ID)
		}
	}

	genAt := meta.GeneratedAt
	if genAt.IsZero() {
		genAt = rec.CreatedAt
	}
	degraded := meta.DegradedProviders
	if degraded == nil {
		degraded = []string{}
	}
	statuses := meta.ProviderStatuses
	if statuses == nil {
		statuses = []model.ProviderStatus{}
	}
	snap := model.EvidenceSnapshot{
		SearchID:           rec.ID,
		SnapshotHash:       meta.SnapshotHash,
		SourceIDs:          orderedIDs,
		SourcesForModel:    sources,
		ProviderStatuses:   statuses,
		DegradedProviders:  degraded,
		TopicTrendSourceID: meta.TopicTrendSourceID,
		GeneratedAt:        genAt,
	}
	return snap, byID
}

func extractLocalModelNotice(r *model.Report) string {
	if r == nil {
		return ""
	}
	for _, lim := range r.Limitations {
		low := strings.ToLower(lim)
		if strings.Contains(low, "local model") || strings.Contains(low, "synthesized locally") {
			return lim
		}
	}
	return ""
}

func canCacheSnapshot(sources map[string]model.Source, demo bool) bool {
	if demo {
		return true
	}
	if len(sources) == 0 {
		return false
	}
	for _, s := range sources {
		if !s.IsDemo && !s.PermissionScope.Cache {
			return false
		}
	}
	return true
}

func parseUUIDString(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid search ID %q: %w", raw, err)
	}
	return id, nil
}
