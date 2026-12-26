package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/providers"
	"github.com/mayankdev-oss/fusion/internal/research"
	"github.com/mayankdev-oss/fusion/internal/storage"
	"github.com/mayankdev-oss/fusion/internal/ui"
)

func writeTempConfig(t *testing.T, fn func(*config.Config)) (cfgPath, dbPath string) {
	t.Helper()
	dir := t.TempDir()
	// Isolate tests from the user's real ~/.fusion keys (groq.key / monid.key).
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("MONID_API_KEY", "")
	t.Setenv("BROWSERLESS_API_KEY", "")
	dbPath = filepath.Join(dir, "fusion.db")
	cfgPath = filepath.Join(dir, "config.toml")
	cfg := config.Default()
	cfg.DBPath = dbPath
	if fn != nil {
		fn(&cfg)
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatalf("save temp config: %v", err)
	}
	return cfgPath, dbPath
}

func runCLI(args ...string) (code int, stdout, stderr string) {
	var outBuf, errBuf bytes.Buffer
	code = Run(context.Background(), args, &outBuf, &errBuf)
	return code, outBuf.String(), errBuf.String()
}

func TestLocalSearchExportKeepsUnselectedResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("engines") != "mwmbl" || r.URL.Query().Get("time_range") != "" {
			t.Errorf("unexpected search filters: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"results":[
			{"title":"First","url":"https://example.org/a","engine":"mwmbl"},
			{"title":"Second","url":"https://example.org/b","engine":"mwmbl"}
		]}`))
	}))
	defer srv.Close()
	t.Setenv("SEARXNG_URL", srv.URL)
	t.Setenv("FUSION_DB_PATH", "")
	cfgPath, dbPath := writeTempConfig(t, func(cfg *config.Config) {
		cfg.Adapters.SearXNGEngines = []string{"mwmbl"}
		cfg.Adapters.DisableWebFallback = true
		cfg.Search.TimeRange = model.TimeRangeAll
		cfg.Modes.Quick.MaxEvidenceGroups = 1
		cfg.Trends.TopicReportEnabled = true
		cfg.Permissions = map[model.Provider]model.PermissionScope{
			model.ProviderGoogle: {Collect: true, Display: true, Cache: true, Export: true},
			model.ProviderReddit: {}, model.ProviderX: {}, model.ProviderTopicTrends: {Collect: true, Display: true},
		}
	})
	code, out, stderr := runCLI("search", "test", "--no-ai", "--config", cfgPath, "--format", "json")
	var initial, exported research.ExportPayload
	if code != 0 || json.Unmarshal([]byte(out), &initial) != nil || len(initial.Sources) != 2 || len(initial.ProviderStatuses) != 1 {
		t.Fatalf("initial search: %s %s", out, stderr)
	}
	code, out, stderr = runCLI("export", initial.SearchID, "--config", cfgPath, "--format", "json")
	if code != 0 || json.Unmarshal([]byte(out), &exported) != nil || len(exported.Sources) != 2 || exported.SnapshotHash != initial.SnapshotHash ||
		exported.Sources[0].Upstream == nil || *exported.Sources[0].Upstream != "mwmbl" {
		t.Fatalf("reloaded export: %s %s", out, stderr)
	}
	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := parseUUIDString(initial.SearchID)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := db.GetSearch(id)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := db.GetSources(id, initial.GeneratedAt)
	if err != nil {
		t.Fatal(err)
	}
	meta := decodeSearchMetadata(rec.FiltersJSON)
	if meta.TrendKeyword != nil || initial.ProviderStatuses[0].Provider != model.ProviderGoogle {
		t.Fatal("ordinary searches should skip Trends even when collection is permitted")
	}
	snap, all := reconstructSnapshot(rec, meta, sources)
	if len(snap.SourcesForModel) != 1 || len(all) != 2 {
		t.Fatalf("expected 1 model source and 2 stored sources, got %d and %d", len(snap.SourcesForModel), len(all))
	}
}

func TestHelpAndVersion(t *testing.T) {
	code, out, errOut := runCLI("--help")
	if code != 0 {
		t.Fatalf("--help exit=%d stderr=%s", code, errOut)
	}
	for _, cmd := range []string{"doctor", "search", "trends", "history", "export", "resynth", "health", "cache"} {
		if !strings.Contains(out, cmd) {
			t.Fatalf("--help missing command %q: %s", cmd, out)
		}
	}

	code, out, errOut = runCLI("version")
	if code != 0 || !strings.Contains(out, "fusion (v0.3 core)") {
		t.Fatalf("version exit=%d out=%q err=%q", code, out, errOut)
	}
}

func TestBareFusionAndFlagsLaunchTUI(t *testing.T) {
	cfgPath, _ := writeTempConfig(t, nil)

	orig := runTUI
	defer func() { runTUI = orig }()

	var gotDemo []bool
	var gotEmptyLive bool
	runTUI = func(_ context.Context, ctrl ui.Controller) error {
		st := ctrl.State()
		gotDemo = append(gotDemo, st.Demo)
		if !st.Demo {
			gotEmptyLive = len(st.History) == 0 && len(st.TrendingNow) == 0 && len(st.Sources) == 0 && st.Report == nil
		}
		return nil
	}

	// Bare fusion (no args) launches live TUI with demo=false and zero synthetic data.
	t.Setenv("FUSION_DB_PATH", filepath.Join(t.TempDir(), "live.db"))
	code, _, errOut := runCLI()
	if code != 0 {
		t.Fatalf("bare fusion exit=%d stderr=%s", code, errOut)
	}
	code, _, errOut = runCLI("--tui", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("--tui exit=%d stderr=%s", code, errOut)
	}
	code, _, errOut = runCLI("--demo", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("--demo exit=%d stderr=%s", code, errOut)
	}

	if len(gotDemo) != 3 || gotDemo[0] || gotDemo[1] || !gotDemo[2] {
		t.Fatalf("unexpected demo flags passed to runTUI: %v (want [false false true])", gotDemo)
	}
	if !gotEmptyLive {
		t.Fatalf("expected live TUI launch to start strictly empty with zero synthetic data")
	}
}

func TestDoctorLocalDemoAndHealth(t *testing.T) {
	cfgPath, dbPath := writeTempConfig(t, nil)

	code, out, errOut := runCLI("doctor", "--local", "--demo", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("doctor exit=%d stderr=%s", code, errOut)
	}
	for _, want := range []string{"searxng", "reddit_local", "x_local", "trends_local", "reliable", "best_effort", "Optional Python Helpers"} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out)
		}
	}

	// JSON output check
	code, jsonOut, errOut := runCLI("doctor", "--local", "--demo", "--config", cfgPath, "--json")
	if code != 0 {
		t.Fatalf("doctor --json exit=%d stderr=%s", code, errOut)
	}
	var docRep DoctorReport
	if err := json.Unmarshal([]byte(jsonOut), &docRep); err != nil {
		t.Fatalf("decode doctor JSON: %v\n%s", err, jsonOut)
	}
	if !docRep.Demo || docRep.DBPath != ":memory:" || len(docRep.Checks) != 4 {
		t.Fatalf("unexpected doctor JSON: demo=%t db=%q checks=%d", docRep.Demo, docRep.DBPath, len(docRep.Checks))
	}

	// Demo doctor must NOT pollute persistent adapter_health or smoke_test_runs.
	code, hEmptyJSON, errOut := runCLI("health", "--config", cfgPath, "--json")
	if code != 0 {
		t.Fatalf("health --json (empty) exit=%d stderr=%s", code, errOut)
	}
	var emptyRep HealthReport
	if err := json.Unmarshal([]byte(hEmptyJSON), &emptyRep); err != nil {
		t.Fatalf("decode empty health JSON: %v\n%s", err, hEmptyJSON)
	}
	if len(emptyRep.AdapterHealth) != 0 || len(emptyRep.RecentSmokeTests) != 0 {
		t.Fatalf("demo doctor polluted persistent DB: health=%d smoke=%d", len(emptyRep.AdapterHealth), len(emptyRep.RecentSmokeTests))
	}

	// Seed real manifest + smoke tests directly to verify health command reporting.
	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	for _, entry := range providers.DefaultManifest() {
		if err := db.UpsertManifest(entry); err != nil {
			t.Fatalf("seed manifest: %v", err)
		}
	}
	if err := db.RecordSmokeTest(model.SmokeTestRun{
		ID:          "smoke-1",
		AdapterSlug: "searxng",
		Backend:     "searxng:json",
		Result:      "ok",
		Detail:      "healthy",
	}); err != nil {
		t.Fatalf("seed smoke test: %v", err)
	}
	_ = db.Close()

	// Health command reads persisted manifest, health, and smoke test runs.
	code, hOut, errOut := runCLI("health", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("health exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(hOut, "Pinned Manifest:") || !strings.Contains(hOut, "Recent Smoke Tests:") {
		t.Fatalf("health output missing expected sections:\n%s", hOut)
	}

	code, hJSON, errOut := runCLI("health", "--config", cfgPath, "--json")
	if code != 0 {
		t.Fatalf("health --json exit=%d stderr=%s", code, errOut)
	}
	var hRep HealthReport
	if err := json.Unmarshal([]byte(hJSON), &hRep); err != nil {
		t.Fatalf("decode health JSON: %v\n%s", err, hJSON)
	}
	if len(hRep.Manifest) != 4 || len(hRep.RecentSmokeTests) != 1 {
		t.Fatalf("expected 4 manifest & 1 smoke test, got manifest=%d smoke=%d", len(hRep.Manifest), len(hRep.RecentSmokeTests))
	}
}

func TestDemoSearchDoesNotPoisonLiveCircuitBreaker(t *testing.T) {
	cfgPath, _ := writeTempConfig(t, nil)

	// Run simulated Reddit 403 degradation against persistent config DB.
	code, _, errOut := runCLI("search", "--demo", "--demo-scenario", "degraded-reddit", "--config", cfgPath, "Go TUI frameworks")
	if code != 0 {
		t.Fatalf("degraded-reddit exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(errOut, "DEGRADED PROVIDERS") {
		t.Fatalf("expected degraded banner on stderr, got:\n%s", errOut)
	}

	// Subsequent demo search (x-unsupported) MUST NOT see Reddit as skipped_circuit_open.
	code, _, errOut2 := runCLI("search", "--demo", "--demo-scenario", "x-unsupported", "--config", cfgPath, "Go TUI frameworks")
	if code != 0 {
		t.Fatalf("x-unsupported follow-up exit=%d stderr=%s", code, errOut2)
	}
	if strings.Contains(errOut2, "skipped_circuit_open") {
		t.Fatalf("demo degraded-reddit poisoned subsequent run:\n%s", errOut2)
	}

	// Persistent adapter_health must remain completely untouched.
	code, hJSON, errOut3 := runCLI("health", "--config", cfgPath, "--json")
	if code != 0 {
		t.Fatalf("health --json exit=%d stderr=%s", code, errOut3)
	}
	var hRep HealthReport
	if err := json.Unmarshal([]byte(hJSON), &hRep); err != nil {
		t.Fatalf("decode health JSON: %v\n%s", err, hJSON)
	}
	if len(hRep.AdapterHealth) != 0 {
		t.Fatalf("expected empty adapter_health after demo runs, got %+v", hRep.AdapterHealth)
	}
}

func TestSearchDemoScenariosAndFormats(t *testing.T) {
	cfgPath, _ := writeTempConfig(t, nil)

	t.Run("default text", func(t *testing.T) {
		code, out, errOut := runCLI("search", "--demo", "--config", cfgPath, "Go TUI frameworks")
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, "Short Answer:") || !strings.Contains(out, "Sources:") {
			t.Fatalf("missing report sections in stdout:\n%s", out)
		}
		if !strings.Contains(errOut, "Running demo search") {
			t.Fatalf("expected status banner on stderr, got %q", errOut)
		}
	})

	t.Run("degraded-reddit banner on stderr", func(t *testing.T) {
		cfg2, _ := writeTempConfig(t, nil)
		code, out, errOut := runCLI("search", "Go TUI frameworks", "--demo", "--demo-scenario", "degraded-reddit", "--config", cfg2)
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errOut)
		}
		if !strings.Contains(errOut, "DEGRADED PROVIDERS") || !strings.Contains(strings.ToLower(errOut), "reddit") {
			t.Fatalf("expected degraded reddit banner on stderr, got:\n%s", errOut)
		}
		if !strings.Contains(out, "Limitations:") || !strings.Contains(strings.ToLower(out), "reddit") {
			t.Fatalf("expected degraded reddit limitation in stdout report, got:\n%s", out)
		}
	})

	t.Run("x-unsupported banner on stderr", func(t *testing.T) {
		cfg3, _ := writeTempConfig(t, nil)
		code, out, errOut := runCLI("search", "--demo", "--demo-scenario", "x-unsupported", "--config", cfg3, "Go TUI frameworks")
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errOut)
		}
		if !strings.Contains(errOut, "DEGRADED PROVIDERS") || !strings.Contains(strings.ToLower(errOut), "unsupported_by_config") {
			t.Fatalf("expected x unsupported_by_config banner on stderr, got:\n%s", errOut)
		}
		if !strings.Contains(out, "Short Answer:") {
			t.Fatalf("expected report on stdout, got:\n%s", out)
		}
	})

	t.Run("no trend section when unrequested", func(t *testing.T) {
		cfg, _ := writeTempConfig(t, nil)
		for _, format := range []string{"text", "markdown"} {
			code, out, errOut := runCLI("search", "--demo", "--source", "google", "--format", format, "--config", cfg, "Go TUI frameworks")
			if code != 0 || strings.Contains(out, "Trend Context") || strings.Contains(errOut, "topic_trends") {
				t.Fatalf("%s report should skip Trends: %s %s", format, out, errOut)
			}
		}
	})

	t.Run("low-trends", func(t *testing.T) {
		cfg4, _ := writeTempConfig(t, nil)
		code, out, errOut := runCLI("search", "--demo", "--demo-scenario", "low-trends", "--config", cfg4, "niche rust crate")
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, "Trend Context") {
			t.Fatalf("expected trend context in stdout:\n%s", out)
		}
		if !strings.Contains(errOut, "DEGRADED PROVIDERS") {
			t.Fatalf("expected degraded banner on stderr for low-trends scenario:\n%s", errOut)
		}
	})

	t.Run("no-ai", func(t *testing.T) {
		code, out, errOut := runCLI("search", "--demo", "--no-ai", "--config", cfgPath, "local llm cli")
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, "Report: none") || !strings.Contains(out, "Sources:") {
			t.Fatalf("expected no-ai source-only output, got:\n%s", out)
		}
	})

	t.Run("format json", func(t *testing.T) {
		code, out, errOut := runCLI("search", "--demo", "--format", "json", "--config", cfgPath, "Go TUI frameworks")
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errOut)
		}
		var payload research.ExportPayload
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("invalid JSON stdout: %v\n%s", err, out)
		}
		if payload.Report == nil || len(payload.Sources) == 0 {
			t.Fatalf("expected report and sources in JSON payload")
		}
	})

	t.Run("format markdown", func(t *testing.T) {
		code, out, errOut := runCLI("search", "--demo", "--format", "markdown", "--config", cfgPath, "Go TUI frameworks")
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, "# fusion Research Report") || !strings.Contains(out, "## Sources") {
			t.Fatalf("expected markdown report on stdout, got:\n%s", out)
		}
	})
}

func TestGroqGuards(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "")
	cfgDisabled, _ := writeTempConfig(t, func(c *config.Config) {
		c.Inference.GroqEnabled = false
	})

	// Refused when groq_enabled is false
	code, _, errOut := runCLI("search", "--demo", "--groq", "--confirm-groq", "--config", cfgDisabled, "test query")
	if code == 0 || !strings.Contains(errOut, "groq_enabled is false") {
		t.Fatalf("expected refusal when groq_enabled=false, got code=%d stderr=%q", code, errOut)
	}

	// Refused without --confirm-groq even when enabled
	cfgEnabled, _ := writeTempConfig(t, func(c *config.Config) {
		c.Inference.GroqEnabled = true
	})
	code, _, errOut = runCLI("search", "--demo", "--groq", "--config", cfgEnabled, "test query")
	if code == 0 || !strings.Contains(errOut, "--confirm-groq") {
		t.Fatalf("expected refusal without --confirm-groq, got code=%d stderr=%q", code, errOut)
	}

	// Refused without GROQ_API_KEY
	code, _, errOut = runCLI("search", "--demo", "--groq", "--confirm-groq", "--config", cfgEnabled, "test query")
	if code == 0 || !strings.Contains(errOut, "GROQ_API_KEY") {
		t.Fatalf("expected refusal without GROQ_API_KEY, got code=%d stderr=%q", code, errOut)
	}

	// resynth refused without --groq / --confirm-groq
	code, _, errOut = runCLI("resynth", "00000000-0000-0000-0000-000000000001", "--config", cfgEnabled)
	if code == 0 || !strings.Contains(errOut, "--groq") {
		t.Fatalf("expected resynth refusal without --groq, got code=%d stderr=%q", code, errOut)
	}
	code, _, errOut = runCLI("resynth", "00000000-0000-0000-0000-000000000001", "--groq", "--config", cfgEnabled)
	if code == 0 || !strings.Contains(errOut, "--confirm-groq") {
		t.Fatalf("expected resynth refusal without --confirm-groq, got code=%d stderr=%q", code, errOut)
	}
	code, _, errOut = runCLI("resynth", "00000000-0000-0000-0000-000000000001", "--groq", "--confirm-groq", "--config", cfgDisabled)
	if code == 0 || !strings.Contains(errOut, "groq_enabled is false") {
		t.Fatalf("expected resynth refusal when groq_enabled=false, got code=%d stderr=%q", code, errOut)
	}
}

func TestTrendsDemoAndCacheHit(t *testing.T) {
	cfgPath, _ := writeTempConfig(t, nil)

	code, out1, err1 := runCLI("trends", "--geo", "IN", "--limit", "5", "--demo", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("trends #1 exit=%d stderr=%s", code, err1)
	}
	if !strings.Contains(out1, "Trending Now (geo=IN, fresh") || !strings.Contains(out1, "never auto-runs") {
		t.Fatalf("unexpected trends #1 output:\n%s", out1)
	}
	if !strings.Contains(err1, "demo fixture loaded") {
		t.Fatalf("expected demo fixture notice on stderr, got %q", err1)
	}

	code, out2, err2 := runCLI("trends", "--geo", "IN", "--limit", "5", "--demo", "--format", "json", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("trends #2 exit=%d stderr=%s", code, err2)
	}
	if !strings.Contains(err2, "cache hit") {
		t.Fatalf("expected cache hit notice on stderr, got %q", err2)
	}
	var parsed struct {
		Geo       string                  `json:"geo"`
		FromCache bool                    `json:"from_cache"`
		Stale     bool                    `json:"stale"`
		Items     []model.TrendingNowItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(out2), &parsed); err != nil {
		t.Fatalf("decode trends JSON: %v\n%s", err, out2)
	}
	if !parsed.FromCache || parsed.Stale || len(parsed.Items) == 0 {
		t.Fatalf("unexpected cached trends JSON: %+v", parsed)
	}
}

func TestHistoryExportAndCacheCommands(t *testing.T) {
	cfgPath, _ := writeTempConfig(t, nil)

	// Seed a search + trends cache
	code, _, errOut := runCLI("search", "--demo", "--config", cfgPath, "local llm benchmarks")
	if code != 0 {
		t.Fatalf("search seed exit=%d stderr=%s", code, errOut)
	}
	code, _, errOut = runCLI("trends", "--demo", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("trends seed exit=%d stderr=%s", code, errOut)
	}

	// History JSON
	code, hJSON, errOut := runCLI("history", "--limit", "10", "--config", cfgPath, "--json")
	if code != 0 {
		t.Fatalf("history --json exit=%d stderr=%s", code, errOut)
	}
	var records []model.SearchRecord
	if err := json.Unmarshal([]byte(hJSON), &records); err != nil {
		t.Fatalf("decode history JSON: %v\n%s", err, hJSON)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 history record, got %d", len(records))
	}
	searchID := records[0].ID.String()

	// History text
	code, hText, errOut := runCLI("history", "--config", cfgPath)
	if code != 0 || !strings.Contains(hText, searchID) {
		t.Fatalf("history text exit=%d out=%q err=%q", code, hText, errOut)
	}

	// Export markdown to stdout
	code, mdOut, errOut := runCLI("export", searchID, "--format", "markdown", "--config", cfgPath)
	if code != 0 || !strings.Contains(mdOut, "# fusion Research Report") || !strings.Contains(mdOut, searchID) {
		t.Fatalf("export markdown exit=%d out=%q err=%q", code, mdOut, errOut)
	}

	// Export JSON to file
	exportPath := filepath.Join(t.TempDir(), "report.json")
	code, _, errOut = runCLI("export", searchID, "--format", "json", "--out", exportPath, "--config", cfgPath)
	if code != 0 {
		t.Fatalf("export --out exit=%d stderr=%s", code, errOut)
	}
	raw, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	var exp research.ExportPayload
	if err := json.Unmarshal(raw, &exp); err != nil {
		t.Fatalf("decode exported JSON: %v", err)
	}
	if exp.SearchID != searchID || len(exp.Sources) == 0 || exp.Report == nil {
		t.Fatalf("unexpected exported payload: id=%s sources=%d report=%v", exp.SearchID, len(exp.Sources), exp.Report != nil)
	}

	// cache purge
	code, out, errOut := runCLI("cache", "purge", "--config", cfgPath)
	if code != 0 || !strings.Contains(out, "Purged expired rows") {
		t.Fatalf("cache purge exit=%d out=%q err=%q", code, out, errOut)
	}

	// cache clear
	code, out, errOut = runCLI("cache", "clear", "--config", cfgPath)
	if code != 0 || !strings.Contains(out, "Cleared trend cache") {
		t.Fatalf("cache clear exit=%d out=%q err=%q", code, out, errOut)
	}

	// cache clear-history
	code, out, errOut = runCLI("cache", "clear-history", "--config", cfgPath)
	if code != 0 || !strings.Contains(out, "Cleared search history") {
		t.Fatalf("cache clear-history exit=%d out=%q err=%q", code, out, errOut)
	}

	// History should now be empty
	code, out, errOut = runCLI("history", "--config", cfgPath)
	if code != 0 || !strings.Contains(out, "No saved searches found.") {
		t.Fatalf("expected empty history after clear-history, got exit=%d out=%q err=%q", code, out, errOut)
	}
}

func TestCleanLegacyGoogleAnswersOnRead(t *testing.T) {
	const raw = "AI Mode Conversation: topic\n\nCopiedCopyEdittopic\n\nSearching\n\nUseful paragraph.\n\nA copy of this chat will be included."
	upstream := "google_ai_mode"
	rows := []model.Source{
		{ID: "W1", AdapterBackend: model.GoogleAIModeBackend, Upstream: &upstream, BodyExcerpt: raw},
		{ID: "W2", AdapterBackend: "searxng", BodyExcerpt: raw},
	}
	snap, byID := reconstructSnapshot(model.SearchRecord{Query: "topic"}, SearchMetadata{}, rows)
	if byID["W1"].BodyExcerpt != "Useful paragraph." || snap.SourcesForModel[0].BodyExcerpt != "Useful paragraph." {
		t.Fatal("cached UI text leaked")
	}
	if rows[0].BodyExcerpt != raw || byID["W2"].BodyExcerpt != raw {
		t.Fatal("modified input or unrelated source")
	}
}
