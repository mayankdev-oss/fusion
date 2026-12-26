package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/providers"
	"github.com/mayankdev-oss/fusion/internal/research"
	"github.com/mayankdev-oss/fusion/internal/security"
	"github.com/mayankdev-oss/fusion/internal/storage"
	"github.com/mayankdev-oss/fusion/internal/ui"
)

type recordingSink struct {
	mu     sync.Mutex
	events []model.AdapterEvent
}

func (s *recordingSink) OnAdapterEvent(ev model.AdapterEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
}

func (s *recordingSink) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

func TestFusionControllerLiveEmptyStateHasZeroSyntheticData(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "fusion.db")
	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	cfg := config.Default()
	cfg.DBPath = dbPath
	policy := security.NewPolicy(cfg.Permissions, false)

	ctrl := newFusionControllerWithHooks(cfg, db, false, policy, nil, nil, func(context.Context, config.Config) bool {
		return false
	})

	st := ctrl.State()
	if st.Demo {
		t.Fatalf("expected demo=false")
	}
	if len(st.History) != 0 || len(st.TrendingNow) != 0 || len(st.Sources) != 0 || len(st.AdapterHealth) != 0 || st.Report != nil {
		t.Fatalf("expected strictly empty live state, got history=%d trends=%d sources=%d health=%d report=%v",
			len(st.History), len(st.TrendingNow), len(st.Sources), len(st.AdapterHealth), st.Report != nil)
	}
	if st.LocalOnline {
		t.Fatalf("expected LocalOnline=false from probe hook")
	}
	if st.EstimatedCost != model.ZeroUSD || st.CostState != model.CostZeroLocal {
		t.Fatalf("expected $0.00 zero_local, got %s (%s)", st.EstimatedCost, st.CostState)
	}
}

func TestDisabledTrendsDashboard(t *testing.T) {
	cfg := config.Default()
	cfg.Trends.DashboardEnabled = false
	ctrl := newFusionControllerWithHooks(cfg, nil, false, nil, nil, nil, func(context.Context, config.Config) bool {
		return false
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if items, _, err := ctrl.TrendingNow(ctx, "IN", 10, false); err != nil || len(items) != 0 {
		t.Fatalf("disabled dashboard must skip RSS: %v, %v", items, err)
	}
	if items, _, err := ctrl.TrendingNow(ctx, "IN", 10, true); err != nil || len(items) == 0 {
		t.Fatalf("offline demo should still work: %v, %v", items, err)
	}
}

func TestFusionControllerDemoSearchStreamingRetryLoadExport(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "fusion.db")
	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	cfg := config.Default()
	cfg.DBPath = dbPath
	policy := security.NewPolicy(cfg.Permissions, true)

	var openedURL string
	ctrl := newFusionControllerWithHooks(
		cfg,
		db,
		true,
		policy,
		nil,
		func(u string) error {
			openedURL = u
			return nil
		},
		func(context.Context, config.Config) bool { return false },
	)

	// Explicit demo Trending Now
	items, stale, err := ctrl.TrendingNow(context.Background(), "IN", 5, true)
	if err != nil || stale || len(items) == 0 {
		t.Fatalf("demo TrendingNow failed: len=%d stale=%t err=%v", len(items), stale, err)
	}

	// Explicit demo search with streaming sink
	sink := &recordingSink{}
	err = ctrl.Search(context.Background(), ui.SearchOptions{
		Query:        "Go TUI frameworks",
		Mode:         model.ModeQuick,
		Geo:          "IN",
		TimeRange:    model.TimeRangeMonth,
		Demo:         true,
		DemoScenario: providers.DemoScenarioDegradedReddit,
	}, sink)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if sink.len() == 0 {
		t.Fatalf("expected streamed adapter events")
	}

	st := ctrl.State()
	if st.LastSearchID == nil || *st.LastSearchID == uuid.Nil {
		t.Fatalf("expected LastSearchID populated")
	}
	if st.Report == nil || len(st.Sources) == 0 || len(st.DegradedBanners) == 0 {
		t.Fatalf("expected report, sources, and degraded banners; got report=%v sources=%d banners=%v",
			st.Report != nil, len(st.Sources), st.DegradedBanners)
	}
	if len(st.History) != 1 {
		t.Fatalf("expected 1 history record after search, got %d", len(st.History))
	}

	// Demo degraded-reddit must NOT poison persistent adapter_health.
	health, _, _, err := ctrl.Health(context.Background())
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if len(health) != 0 {
		t.Fatalf("expected empty persistent adapter_health after demo search, got %+v", health)
	}

	// Retry should succeed cleanly.
	if err := ctrl.Retry(context.Background(), sink); err != nil {
		t.Fatalf("Retry failed: %v", err)
	}

	// LoadSearch loads original search back into state.
	origID := *st.LastSearchID
	if err := ctrl.LoadSearch(context.Background(), origID); err != nil {
		t.Fatalf("LoadSearch failed: %v", err)
	}
	loaded := ctrl.State()
	if loaded.LastSearchID == nil || *loaded.LastSearchID != origID || loaded.Report == nil || len(loaded.Sources) == 0 {
		t.Fatalf("LoadSearch state mismatch: id=%v report=%v sources=%d", loaded.LastSearchID, loaded.Report != nil, len(loaded.Sources))
	}

	// Export markdown to explicit temp path.
	outPath := filepath.Join(t.TempDir(), "export.md")
	written, err := ctrl.Export(context.Background(), ui.ExportOptions{
		SearchID: origID,
		Format:   "markdown",
		OutPath:  outPath,
	})
	if err != nil || written != outPath {
		t.Fatalf("Export failed: written=%q err=%v", written, err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil || !strings.Contains(string(raw), "# fusion Research Report") {
		t.Fatalf("unexpected exported markdown: err=%v len=%d", err, len(raw))
	}

	// OpenURL delegates to hook.
	if err := ctrl.OpenURL("https://example.org"); err != nil || openedURL != "https://example.org" {
		t.Fatalf("OpenURL hook mismatch: url=%q err=%v", openedURL, err)
	}

	// RunDoctor in demo mode keeps persistent DB clean.
	if err := ctrl.RunDoctor(context.Background()); err != nil {
		t.Fatalf("RunDoctor demo failed: %v", err)
	}
	docState := ctrl.State()
	if len(docState.Manifest) != 4 || len(docState.RecentSmokeTests) != 4 {
		t.Fatalf("expected 4 manifest & 4 demo smoke tests in view state, got %d/%d", len(docState.Manifest), len(docState.RecentSmokeTests))
	}
	persistedHealth, err := db.ListHealth()
	if err != nil || len(persistedHealth) != 0 {
		t.Fatalf("demo RunDoctor polluted persistent DB: err=%v len=%d", err, len(persistedHealth))
	}
}

func TestFusionControllerGroqRefusalAndLocalProbe(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	cfg := config.Default()
	cfg.Inference.LocalRuntime = model.RuntimeOllama
	cfg.Inference.OllamaURL = srv.URL
	cfg.Inference.GroqEnabled = false
	policy := security.NewPolicy(cfg.Permissions, false)

	ctrl := newFusionControllerWithHooks(cfg, db, false, policy, srv.Client(), nil, nil)
	if !ctrl.State().LocalOnline {
		t.Fatalf("expected LocalOnline=true from mock Ollama /api/tags")
	}

	if _, err := ctrl.ReSynthGroq(context.Background(), uuid.New(), false); err == nil {
		t.Fatalf("expected ReSynthGroq refusal without confirmation")
	}
	if _, err := ctrl.ReSynthGroq(context.Background(), uuid.New(), true); err == nil || !strings.Contains(err.Error(), "groq_enabled") {
		t.Fatalf("expected ReSynthGroq refusal when groq_enabled=false, got %v", err)
	}
	if err := ctrl.Search(context.Background(), ui.SearchOptions{Query: "test", UseGroq: true, ConfirmGroq: true}, nil); err == nil || !strings.Contains(err.Error(), "groq_enabled") {
		t.Fatalf("expected Search --groq refusal when groq_enabled=false, got %v", err)
	}
}

func TestFusionControllerSetupAndSettings(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	keyPath := filepath.Join(dir, "groq.key")
	dbPath := filepath.Join(dir, "fusion.db")

	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	cfg := config.Default()
	cfg.DBPath = dbPath
	cfg.SetupCompleted = false

	ctrl := newFusionControllerWithPaths(cfg, cfgPath, keyPath, db, false, nil, nil, nil, func(context.Context, config.Config) bool {
		return false
	})

	if !ctrl.State().NeedsSetup {
		t.Fatalf("expected NeedsSetup=true on fresh config")
	}

	// Reject cloud setup without a key.
	if err := ctrl.SaveSetup(context.Background(), model.InferenceGroq, ""); err == nil {
		t.Fatalf("expected SaveSetup(groq, empty) to fail without stored key")
	}

	// Local setup persists setup_completed=true and clears NeedsSetup on reload.
	if err := ctrl.SaveSetup(context.Background(), model.InferenceLocal, ""); err != nil {
		t.Fatalf("SaveSetup(local) failed: %v", err)
	}
	if ctrl.State().NeedsSetup || ctrl.State().InferenceBackend != model.InferenceLocal {
		t.Fatalf("unexpected state after local setup: needsSetup=%t backend=%s", ctrl.State().NeedsSetup, ctrl.State().InferenceBackend)
	}
	reloaded, err := config.Load(cfgPath)
	if err != nil || !reloaded.SetupCompleted {
		t.Fatalf("expected setup_completed persisted in config.toml, err=%v setup=%t", err, reloaded.SetupCompleted)
	}

	// Cloud setup stores key separately in groq.key and NEVER in config.toml.
	const fakeKey = "gsk_test_123456"
	if err := ctrl.SaveSetup(context.Background(), model.InferenceGroq, fakeKey); err != nil {
		t.Fatalf("SaveSetup(groq) failed: %v", err)
	}
	st := ctrl.State()
	if !st.HasGroqKey || st.InferenceBackend != model.InferenceGroq || !st.GroqEnabled {
		t.Fatalf("unexpected state after groq setup: hasKey=%t backend=%s enabled=%t", st.HasGroqKey, st.InferenceBackend, st.GroqEnabled)
	}
	savedKey, err := config.LoadGroqKey(keyPath)
	if err != nil || savedKey != fakeKey {
		t.Fatalf("groq.key mismatch: key=%q err=%v", savedKey, err)
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.toml: %v", err)
	}
	if strings.Contains(string(rawCfg), fakeKey) {
		t.Fatalf("config.toml leaked Groq API key!")
	}
	if !ctrl.policy.Allowed(model.ProviderGoogle, security.ScopeInferenceGroq) {
		t.Fatalf("expected policy to allow ScopeInferenceGroq after explicit cloud setup")
	}

	// SetMode, SetGeo, ToggleProvider (refuses disabling last provider).
	ctrl.SetMode(model.ModeDeep)
	ctrl.SetGeo("us")
	if ctrl.State().Mode != model.ModeDeep || ctrl.State().Geo != "US" {
		t.Fatalf("unexpected mode/geo: mode=%s geo=%s", ctrl.State().Mode, ctrl.State().Geo)
	}
	ctrl.ToggleProvider(model.ProviderReddit)
	ctrl.ToggleProvider(model.ProviderX)
	if slices.Contains(ctrl.State().EnabledProviders, model.ProviderTopicTrends) {
		t.Fatal("topic Trends should start off")
	}
	ctrl.ToggleProvider(model.ProviderTopicTrends)
	if !slices.Contains(ctrl.State().EnabledProviders, model.ProviderTopicTrends) {
		t.Fatal("topic Trends should remain selectable via /sources")
	}
	ctrl.ToggleProvider(model.ProviderTopicTrends)
	if len(ctrl.State().EnabledProviders) != 1 || ctrl.State().EnabledProviders[0] != model.ProviderGoogle {
		t.Fatalf("expected only google remaining, got %v", ctrl.State().EnabledProviders)
	}
	ctrl.ToggleProvider(model.ProviderGoogle)
	if len(ctrl.State().EnabledProviders) != 1 {
		t.Fatalf("expected ToggleProvider to refuse removing the last provider, got %v", ctrl.State().EnabledProviders)
	}
	ctrl.ToggleProvider(model.ProviderReddit)
	if len(ctrl.State().EnabledProviders) != 2 {
		t.Fatalf("expected re-enabling reddit to yield 2 providers, got %v", ctrl.State().EnabledProviders)
	}
}

type mockGroqLLM struct {
	called bool
}

func (m *mockGroqLLM) Name() string                    { return "groq" }
func (m *mockGroqLLM) Backend() model.InferenceBackend { return model.InferenceGroq }
func (m *mockGroqLLM) Model() string                   { return "openai/gpt-oss-20b" }
func (m *mockGroqLLM) Complete(_ context.Context, _ research.LLMRequest) (research.LLMResponse, error) {
	m.called = true
	return research.LLMResponse{
		Text:  `{"short_answer":{"text":"Mock synthesis ok.","citation_ids":["W1"]},"findings":[],"disagreements":[],"trend_context":{"text":"No trend requested.","citation_ids":[],"status":"not_requested"},"limitations":[],"conclusion":{"text":"Done.","citation_ids":["W1"]},"coverage":"minimal","insufficient_evidence":false}`,
		Model: "openai/gpt-oss-20b",
	}, nil
}

func TestApplyAuthorizedInferenceScopeLiveSources(t *testing.T) {
	cfg := config.Default()
	cfg.Inference.Backend = model.InferenceGroq
	cfg.Inference.GroqEnabled = true
	policy := policyForConfig(cfg, false)

	title := "Live DuckDuckGo result"
	src := model.Source{
		ID:                "W1",
		Provider:          model.ProviderGoogle,
		AdapterSlug:       "searxng",
		AdapterBackend:    "ddg_fallback",
		AvailabilityClass: model.AvailabilityBestEffort,
		CanonicalURL:      "https://example.org/post",
		LinkKind:          model.LinkOriginal,
		Title:             &title,
		BodyExcerpt:       "Real non-demo snippet.",
		EvidenceKind:      model.EvidenceKindSERPSnippet,
		EvidenceLabel:     model.EvidenceSearchSnippet,
		PermissionScope:   security.DefaultLivePermissionScope(), // InferenceGroq: false
		IsDemo:            false,
	}

	snap := model.EvidenceSnapshot{
		SearchID:        uuid.New(),
		SourceIDs:       []string{"W1"},
		SourcesForModel: []model.Source{src},
	}
	byID := map[string]model.Source{"W1": src}

	// Unconfirmed: must stay fail-closed and reject synthesis.
	applyAuthorizedInferenceScope(snap.SourcesForModel, byID, policy, false)
	if snap.SourcesForModel[0].PermissionScope.InferenceGroq {
		t.Fatalf("expected InferenceGroq=false when unconfirmed")
	}
	llmDenied := &mockGroqLLM{}
	if _, err := research.Synthesize(context.Background(), snap, byID, llmDenied, research.SynthesisOptions{Policy: policy}); err == nil || llmDenied.called {
		t.Fatalf("expected synthesis refusal when unconfirmed, err=%v called=%t", err, llmDenied.called)
	}

	// Explicitly confirmed with policy allowing ScopeInferenceGroq: succeeds.
	applyAuthorizedInferenceScope(snap.SourcesForModel, byID, policy, true)
	if !snap.SourcesForModel[0].PermissionScope.InferenceGroq || !byID["W1"].PermissionScope.InferenceGroq {
		t.Fatalf("expected InferenceGroq=true when confirmed and permitted by policy")
	}
	llmOK := &mockGroqLLM{}
	res, err := research.Synthesize(context.Background(), snap, byID, llmOK, research.SynthesisOptions{Policy: policy})
	if err != nil || !llmOK.called || res.Report.ShortAnswer.Text != "Mock synthesis ok." {
		t.Fatalf("expected synthesis to succeed for authorized live source, err=%v called=%t", err, llmOK.called)
	}
}

func TestBrowserlessUpgradeAndImport(t *testing.T) {
	cfgPath, _ := writeTempConfig(t, nil)
	os.Unsetenv("BROWSERLESS_API_KEY")
	cfg := config.Default()
	cfg.MonidPrompted = true
	cfg.SetupCompleted = true
	cfg.SetMonidAPIKey("monid-test-key")
	dir := filepath.Join(filepath.Dir(cfgPath), ".google-ai-mode-py")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{\"browserless_api_key\":\"test-import-key\"}"), 0600); err != nil {
		t.Fatal(err)
	}
	newController := func(cfg config.Config) *fusionController {
		return newFusionControllerWithPaths(cfg, cfgPath, "", nil, false, nil, nil, nil, func(context.Context, config.Config) bool { return false })
	}
	c := newController(cfg)
	st := c.State()
	if !st.NeedsBrowserlessPrompt || st.NeedsMonidPrompt || !st.PythonBrowserlessKeyAvailable || st.HasBrowserlessKey {
		t.Fatal("existing Monid installation should offer Browserless independently")
	}
	if err := c.SaveBrowserlessKey(context.Background(), "", true); err != nil {
		t.Fatal(err)
	}
	if c.cfg.MonidAPIKey() != "monid-test-key" || !c.State().HasBrowserlessKey {
		t.Fatal("credentials mixed")
	}
	cfg, err := config.Load(cfgPath)
	if err != nil || cfg.BrowserlessAPIKey() != "test-import-key" || newController(cfg).State().NeedsBrowserlessPrompt {
		t.Fatal("import was not persisted")
	}
	raw, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(raw), "test-import-key") {
		t.Fatal("key in TOML")
	}
}
