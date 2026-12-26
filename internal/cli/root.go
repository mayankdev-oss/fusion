// Package cli implements the headless command-line interface for fusion v0.3
// using Go's standard library flag package and internal domain packages only.
//
// Status messages and degraded banners are written to stderr; permitted report and
// query outputs are written to stdout (TRD §10).
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/providers"
	"github.com/mayankdev-oss/fusion/internal/research"
	"github.com/mayankdev-oss/fusion/internal/security"
	"github.com/mayankdev-oss/fusion/internal/storage"
	"github.com/mayankdev-oss/fusion/internal/ui"
)

const versionString = "fusion (v0.3 core)"

// runTUI is a replaceable hook so unit tests can verify bare fusion / --tui / --demo
// launch wiring without requiring an interactive terminal.
var runTUI = ui.Run

// Run dispatches CLI commands and returns a process exit code (0 on success).
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	if len(args) == 0 {
		return launchTUI(ctx, nil, false, stderr)
	}

	first := args[0]
	switch first {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, formatUsage())
		return 0
	case "--version", "-v", "version":
		fmt.Fprintln(stdout, versionString)
		return 0
	case "--tui":
		return launchTUI(ctx, args[1:], false, stderr)
	case "--demo":
		return launchTUI(ctx, args[1:], true, stderr)
	case "doctor":
		return runDoctor(ctx, args[1:], stdout, stderr)
	case "search":
		return runSearch(ctx, args[1:], stdout, stderr)
	case "trends":
		return runTrends(ctx, args[1:], stdout, stderr)
	case "history":
		return runHistory(ctx, args[1:], stdout, stderr)
	case "export":
		return runExport(ctx, args[1:], stdout, stderr)
	case "resynth":
		return runResynth(ctx, args[1:], stdout, stderr)
	case "health":
		return runHealth(ctx, args[1:], stdout, stderr)
	case "cache":
		return runCache(ctx, args[1:], stdout, stderr)
	case "update":
		return runUpdate(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", sanitize(first), formatUsage())
		return 2
	}
}

func runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	local := fs.Bool("local", false, "check local-first adapters")
	demo := fs.Bool("demo", false, "run zero-network demo diagnostics")
	configPath := fs.String("config", "", "path to TOML config file")
	asJSON := fs.Bool("json", false, "output JSON report")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"local": true, "demo": true, "json": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, policy, _, err := loadConfigAndPolicy(*configPath, *demo)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}

	// Never write synthetic demo smoke-test or adapter_health rows into a persistent DB.
	db, err := openStorage(cfg.DBPath, *demo)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	if err := seedManifest(db); err != nil {
		fmt.Fprintf(stderr, "error seeding adapter manifest: %s\n", sanitize(err.Error()))
		return 1
	}

	cb := newCircuitBreaker(db, cfg)
	reg := buildRegistry(cfg, *demo, providers.DemoScenarioDefault, nil)
	now := time.Now().UTC()

	report := DoctorReport{
		Demo:     *demo,
		Local:    *local || !*demo,
		DBPath:   db.Path(),
		Helpers:  checkOptionalHelpers(),
		Warnings: cfg.Warnings(),
	}

	for _, prov := range reg.AvailableProviders() {
		adapter, ok := reg.Get(prov)
		if !ok {
			continue
		}
		meta := adapter.Meta()
		if !policy.Allowed(prov, security.ScopeCollect) {
			report.Checks = append(report.Checks, DoctorCheckRow{
				Provider: prov, AdapterSlug: meta.Slug, Backend: meta.Backend, Version: meta.Version,
				AvailabilityClass: meta.AvailabilityClass, Result: "disabled", StatusLabel: "disabled by config",
				Detail: strings.TrimSpace("Collection disabled. No probe sent. " + sanitize(policy.ScopeFor(prov).Notes)),
			})
			continue
		}
		run, checkErr := adapter.HealthCheck(ctx)
		if run.StartedAt.IsZero() {
			run.StartedAt = now
		}
		if run.AdapterSlug == "" {
			run.AdapterSlug = meta.Slug
		}
		if run.Backend == "" {
			run.Backend = meta.Backend
		}
		if run.Result == "" {
			if checkErr == nil {
				run.Result = "ok"
			} else {
				run.Result = "fail"
			}
		}
		if err := db.RecordSmokeTest(run); err != nil {
			fmt.Fprintf(stderr, "WARN: failed to record smoke test for %s: %s\n", meta.Slug, sanitize(err.Error()))
		}

		health, alert := recordSmokeHealth(cb, meta, run, checkErr, now)
		mismatch, mismatchWarn := db.CheckVersionMismatch(meta.Slug, meta.Version)
		if alert {
			fmt.Fprintf(stderr, "ALERT: adapter %s (%s) reached %d consecutive failures\n",
				meta.Slug, meta.Backend, health.ConsecutiveFailures)
		}
		if mismatch && mismatchWarn != "" {
			fmt.Fprintf(stderr, "WARN: %s\n", sanitize(mismatchWarn))
		}

		report.Checks = append(report.Checks, DoctorCheckRow{
			Provider:          meta.Provider,
			AdapterSlug:       meta.Slug,
			Backend:           run.Backend,
			Version:           meta.Version,
			AvailabilityClass: meta.AvailabilityClass,
			Result:            run.Result,
			StatusLabel:       classifyDoctorLabel(meta, run, checkErr),
			Detail:            run.Detail,
			ElapsedMS:         run.ElapsedMS,
			ConsecutiveFails:  health.ConsecutiveFailures,
			CircuitState:      health.CircuitState,
			Alert:             alert,
			VersionMismatch:   mismatch,
			VersionWarning:    mismatchWarn,
		})
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "error encoding doctor JSON: %s\n", sanitize(err.Error()))
			return 1
		}
		return 0
	}

	fmt.Fprint(stdout, formatDoctorText(report))
	return 0
}

func runSearch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	modeFlag := fs.String("mode", "", "search mode: quick or deep")
	sourceCSV := fs.String("source", "", "comma-separated providers (reddit,x,google,topic_trends)")
	geo := fs.String("geo", "", "region code (e.g. IN, US)")
	timeRange := fs.String("time", "", "time range: day, week, month, year, all")
	trendKW := fs.String("trend-keyword", "", "opt in to Google Trends Explore with this keyword")
	noAI := fs.Bool("no-ai", false, "skip synthesis and return permitted sources only")
	demo := fs.Bool("demo", false, "use zero-network synthetic fixtures")
	demoScenario := fs.String("demo-scenario", "default", "demo scenario: default, degraded-reddit, x-unsupported, low-trends")
	format := fs.String("format", "text", "output format: text, markdown, json")
	useGroq := fs.Bool("groq", false, "explicitly opt into Groq synthesis (requires groq_enabled, --confirm-groq, and GROQ_API_KEY)")
	confirmGroq := fs.Bool("confirm-groq", false, "explicitly confirm sending permitted snapshot excerpts to Groq")
	configPath := fs.String("config", "", "path to TOML config file")

	boolFlags := map[string]bool{
		"no-ai":        true,
		"demo":         true,
		"groq":         true,
		"confirm-groq": true,
	}
	if err := fs.Parse(reorderFlags(args, boolFlags)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		fmt.Fprintln(stderr, "error: search query is required (e.g. fusion search --demo \"Go TUI frameworks\")")
		return 2
	}

	outFmt := strings.ToLower(strings.TrimSpace(*format))
	if outFmt != "text" && outFmt != "markdown" && outFmt != "json" {
		fmt.Fprintf(stderr, "error: unsupported --format %q (expected text, markdown, or json)\n", sanitize(*format))
		return 2
	}

	scenario, err := parseDemoScenario(*demoScenario)
	if err != nil {
		fmt.Fprintf(stderr, "error: %s\n", sanitize(err.Error()))
		return 2
	}

	selectedProviders, err := parseProvidersCSV(*sourceCSV)
	if err != nil {
		fmt.Fprintf(stderr, "error: %s\n", sanitize(err.Error()))
		return 2
	}

	cfg, policy, _, err := loadConfigAndPolicy(*configPath, *demo)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}

	backend := model.InferenceLocal
	if *useGroq {
		backend = model.InferenceGroq
		if !cfg.Inference.GroqEnabled {
			fmt.Fprintln(stderr, "error: --groq refused because inference.groq_enabled is false (BR-10)")
			return 1
		}
		if !*confirmGroq {
			fmt.Fprintln(stderr, "error: --groq refused without explicit --confirm-groq confirmation (BR-10)")
			return 1
		}
		if strings.TrimSpace(cfg.GroqAPIKey()) == "" {
			fmt.Fprintln(stderr, "error: --groq refused because GROQ_API_KEY is not set (BR-10)")
			return 1
		}
		// User explicitly opted into Groq for this command.
		cfgCopy := cfg
		cfgCopy.Inference.Backend = model.InferenceGroq
		policy = policyForConfig(cfgCopy, *demo)
	}

	if len(selectedProviders) == 0 {
		if *demo {
			selectedProviders = research.SearchProviders(true)
		} else {
			selectedProviders = initialProviders(cfg, policy)
			if strings.TrimSpace(*trendKW) != "" {
				selectedProviders = append(selectedProviders, model.ProviderTopicTrends)
			}
			if len(selectedProviders) == 0 {
				fmt.Fprintln(stderr, "error: no search providers enabled")
				return 1
			}
		}
	}
	req := model.SearchRequest{
		SearchID:         uuid.New(),
		Query:            query,
		Mode:             model.Mode(strings.ToLower(strings.TrimSpace(*modeFlag))),
		Providers:        selectedProviders,
		Geo:              strings.TrimSpace(*geo),
		Locale:           cfg.Search.Locale,
		TimeRange:        model.TimeRange(strings.ToLower(strings.TrimSpace(*timeRange))),
		AIEnabled:        !*noAI,
		InferenceBackend: backend,
	}
	if kw := strings.TrimSpace(*trendKW); kw != "" {
		req.TrendKeyword = &kw
	}

	plan, err := research.Plan(req, cfg, policy)
	if err != nil {
		fmt.Fprintf(stderr, "error planning search: %s\n", sanitize(err.Error()))
		return 1
	}

	db, err := openStorage(cfg.DBPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	var healthGate research.HealthGate = newCircuitBreaker(db, cfg)
	if *demo {
		// Isolate demo runs so simulated failures (e.g. degraded-reddit) never poison live adapter_health.
		healthGate = demoHealthGate{}
	}
	reg := buildRegistry(cfg, *demo, scenario, nil)

	var llmClient research.LLMClient
	if plan.Request.AIEnabled {
		if *useGroq {
			gc, gErr := research.NewGroqClient(cfg.GroqAPIKey(), cfg.Inference.GroqModel, cfg, policy, *confirmGroq, nil)
			if gErr != nil {
				fmt.Fprintf(stderr, "error: %s\n", sanitize(gErr.Error()))
				return 1
			}
			llmClient = gc
		} else {
			llmClient = buildLocalLLMClient(cfg, *demo)
		}
	}

	adapters := wrapAdaptersForGroq(reg, policy, *useGroq && *confirmGroq)
	orch := research.NewOrchestrator(research.OrchestratorOptions{
		Adapters:      adapters,
		Health:        healthGate,
		Spend:         db,
		Policy:        policy,
		LLM:           llmClient,
		GroqConfirmed: *confirmGroq,
		GroqConfig:    cfg,
		SynthesisOpts: research.SynthesisOptions{
			AllowRepair:         !*demo,
			MaxCompletionTokens: plan.Request.Limits.MaxCompletionTokens,
			Policy:              policy,
		},
	})

	fmt.Fprintf(stderr, "Running %s search (mode=%s, geo=%s, ai=%t, est=%s)...\n",
		map[bool]string{true: "demo", false: "live"}[*demo],
		plan.Request.Mode,
		sanitize(plan.Request.Geo),
		plan.Request.AIEnabled,
		plan.EstimatedCost.String(),
	)

	res, err := orch.Run(ctx, plan)
	if err != nil {
		fmt.Fprintf(stderr, "error running search: %s\n", sanitize(err.Error()))
		return 1
	}

	// Emit degraded/status banner to stderr (BR-11, TRD §10).
	if banner := formatDegradedBanner(res.ProviderStatuses, res.Snapshot.DegradedProviders, plan.Warnings); banner != "" {
		fmt.Fprint(stderr, banner)
	}
	if res.SynthesisErr != nil {
		fmt.Fprintf(stderr, "WARN: synthesis unavailable (returning retrieved sources only): %s\n", sanitize(res.SynthesisErr.Error()))
	}

	// Persist permitted search record, sources, edges, and report to SQLite.
	persistSearchResult(db, plan, res, *demo, scenario, time.Now().UTC(), stderr)

	// Write permitted report/output to stdout (TRD §10).
	switch outFmt {
	case "markdown":
		md, err := research.ExportMarkdown(res.Snapshot, res.Report, res.SourcesByID, policy)
		if err != nil {
			fmt.Fprintf(stderr, "error formatting markdown: %s\n", sanitize(err.Error()))
			return 1
		}
		fmt.Fprint(stdout, md)
	case "json":
		raw, err := research.ExportJSON(res.Snapshot, res.Report, res.SourcesByID, policy)
		if err != nil {
			fmt.Fprintf(stderr, "error formatting JSON: %s\n", sanitize(err.Error()))
			return 1
		}
		fmt.Fprintf(stdout, "%s\n", raw)
	default:
		fmt.Fprint(stdout, formatSearchText(res, policy))
	}
	return 0
}

func runTrends(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("trends", flag.ContinueOnError)
	fs.SetOutput(stderr)
	geoFlag := fs.String("geo", "", "region code (e.g. IN, US)")
	limit := fs.Int("limit", 10, "maximum trending items to display")
	demo := fs.Bool("demo", false, "use zero-network synthetic Trending Now entries")
	format := fs.String("format", "text", "output format: text or json")
	configPath := fs.String("config", "", "path to TOML config file")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"demo": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	outFmt := strings.ToLower(strings.TrimSpace(*format))
	if outFmt != "text" && outFmt != "json" {
		fmt.Fprintf(stderr, "error: unsupported --format %q (expected text or json)\n", sanitize(*format))
		return 2
	}

	cfg, policy, _, err := loadConfigAndPolicy(*configPath, *demo)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}

	geo := strings.ToUpper(strings.TrimSpace(*geoFlag))
	if !policy.Allowed(model.ProviderTopicTrends, security.ScopeCollect) || !policy.Allowed(model.ProviderTopicTrends, security.ScopeDisplay) {
		fmt.Fprintln(stderr, "error: Trends collection or display disabled by provider permissions")
		return 1
	}
	if geo == "" {
		geo = strings.ToUpper(strings.TrimSpace(cfg.Search.Geo))
	}
	if geo == "" {
		geo = "IN"
	}
	maxItems := *limit
	if maxItems <= 0 {
		maxItems = cfg.Trends.TrendingMaxItems
	}
	if maxItems <= 0 {
		maxItems = 10
	}

	db, err := openStorage(cfg.DBPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	now := time.Now().UTC()
	var (
		items     []model.TrendingNowItem
		fetchedAt time.Time
		stale     bool
		fromCache bool
	)

	cachedItems, cachedAt, _, cacheErr := db.GetTrendingNow(geo, cfg.Search.Locale, cfg.Trends.TrendingHours, now, false)
	if cacheErr == nil {
		items = cachedItems
		fetchedAt = cachedAt
		fromCache = true
		age := now.Sub(cachedAt).Round(time.Second)
		fmt.Fprintf(stderr, "Trending Now cache hit (geo=%s, age=%s, TTL=60m)\n", geo, age)
	} else {
		if *demo {
			items = providers.DemoTrendingNow(geo)
			fetchedAt = now
			if err := db.PutTrendingNow(geo, cfg.Search.Locale, cfg.Trends.TrendingHours, items, security.DemoPermissionScope(), now); err != nil {
				fmt.Fprintf(stderr, "WARN: failed to cache demo trends: %s\n", sanitize(err.Error()))
			}
			fmt.Fprintf(stderr, "Trending Now demo fixture loaded (geo=%s, cached for 60m)\n", geo)
		} else {
			adapter := providers.NewTrendsLocalAdapter(cfg.Adapters, nil, providers.ExecCommandRunner{})
			liveItems, _, liveErr := adapter.FetchTrendingNow(ctx, geo, maxItems)
			if liveErr == nil {
				items = liveItems
				fetchedAt = now
				scope := policy.ScopeFor(model.ProviderTopicTrends)
				if scope.Cache {
					_ = db.PutTrendingNow(geo, cfg.Search.Locale, cfg.Trends.TrendingHours, items, scope, now)
				}
				fmt.Fprintf(stderr, "Trending Now fetched live via Google Trends RSS (geo=%s)\n", geo)
			} else {
				staleItems, staleAt, isStale, staleErr := db.GetTrendingNow(geo, cfg.Search.Locale, cfg.Trends.TrendingHours, now, true)
				if staleErr == nil {
					items = staleItems
					fetchedAt = staleAt
					stale = isStale
					fromCache = true
					fmt.Fprintf(stderr, "WARN: live Trending Now fetch failed (%s); showing STALE cached data from %s\n",
						sanitize(liveErr.Error()), staleAt.UTC().Format(time.RFC3339))
				} else {
					fmt.Fprintf(stderr, "error fetching Trending Now: %s\n", sanitize(liveErr.Error()))
					return 1
				}
			}
		}
	}

	if maxItems > 0 && len(items) > maxItems {
		items = items[:maxItems]
	}

	if outFmt == "json" {
		payload := struct {
			Geo       string                  `json:"geo"`
			FetchedAt time.Time               `json:"fetched_at"`
			FromCache bool                    `json:"from_cache"`
			Stale     bool                    `json:"stale"`
			Items     []model.TrendingNowItem `json:"items"`
		}{
			Geo:       geo,
			FetchedAt: fetchedAt,
			FromCache: fromCache,
			Stale:     stale,
			Items:     items,
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			fmt.Fprintf(stderr, "error encoding trends JSON: %s\n", sanitize(err.Error()))
			return 1
		}
		return 0
	}

	fmt.Fprint(stdout, formatTrendsText(items, geo, fetchedAt, stale, fromCache, *demo))
	return 0
}

func runHistory(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	_ = ctx
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	fs.SetOutput(stderr)
	limit := fs.Int("limit", 20, "maximum searches to list")
	configPath := fs.String("config", "", "path to TOML config file")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"json": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, _, _, err := loadConfigAndPolicy(*configPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}
	db, err := openStorage(cfg.DBPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	records, err := db.ListSearches(*limit)
	if err != nil {
		fmt.Fprintf(stderr, "error listing history: %s\n", sanitize(err.Error()))
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(records); err != nil {
			fmt.Fprintf(stderr, "error encoding history JSON: %s\n", sanitize(err.Error()))
			return 1
		}
		return 0
	}

	fmt.Fprint(stdout, formatHistoryText(records))
	return 0
}

func runExport(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	_ = ctx
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "markdown", "export format: markdown or json")
	outPath := fs.String("out", "", "optional output file path")
	configPath := fs.String("config", "", "path to TOML config file")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "error: usage: fusion export <search-id> [--format markdown|json] [--out path]")
		return 2
	}
	outFmt := strings.ToLower(strings.TrimSpace(*format))
	if outFmt != "markdown" && outFmt != "json" {
		fmt.Fprintf(stderr, "error: unsupported --format %q (expected markdown or json)\n", sanitize(*format))
		return 2
	}

	searchID, err := parseUUIDString(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "error: %s\n", sanitize(err.Error()))
		return 2
	}

	cfg, policy, _, err := loadConfigAndPolicy(*configPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}
	db, err := openStorage(cfg.DBPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	rec, err := db.GetSearch(searchID)
	if err != nil {
		fmt.Fprintf(stderr, "error loading search %s: %s\n", searchID, sanitize(err.Error()))
		return 1
	}
	meta := decodeSearchMetadata(rec.FiltersJSON)
	if meta.IsDemo {
		policy = security.NewPolicy(cfg.Permissions, true)
	} else {
		cfgCopy := cfg
		cfgCopy.Inference.Backend = model.InferenceGroq
		policy = policyForConfig(cfgCopy, false)
	}

	now := time.Now().UTC()
	sources, err := db.GetSources(searchID, now)
	if err != nil {
		fmt.Fprintf(stderr, "error loading sources for %s: %s\n", searchID, sanitize(err.Error()))
		return 1
	}
	var reportPtr *model.Report
	if rep, _, rErr := db.GetReport(searchID, now); rErr == nil {
		reportPtr = &rep
	}

	snap, byID := reconstructSnapshot(rec, meta, sources)

	var content []byte
	if outFmt == "json" {
		content, err = research.ExportJSON(snap, reportPtr, byID, policy)
		if err == nil {
			content = append(content, '\n')
		}
	} else {
		var md string
		md, err = research.ExportMarkdown(snap, reportPtr, byID, policy)
		content = []byte(md)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error exporting search %s: %s\n", searchID, sanitize(err.Error()))
		return 1
	}

	if path := strings.TrimSpace(*outPath); path != "" {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				fmt.Fprintf(stderr, "error creating export directory: %s\n", sanitize(err.Error()))
				return 1
			}
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			fmt.Fprintf(stderr, "error writing export file %q: %s\n", sanitize(path), sanitize(err.Error()))
			return 1
		}
		fmt.Fprintf(stderr, "Exported %s (%s) to %s\n", searchID, outFmt, sanitize(path))
		return 0
	}

	_, _ = stdout.Write(content)
	return 0
}

func runResynth(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("resynth", flag.ContinueOnError)
	fs.SetOutput(stderr)
	useGroq := fs.Bool("groq", false, "explicitly request Groq re-synthesis on frozen snapshot")
	confirmGroq := fs.Bool("confirm-groq", false, "explicitly confirm Groq egress and budget reservation")
	format := fs.String("format", "markdown", "output format: markdown or json")
	configPath := fs.String("config", "", "path to TOML config file")

	boolFlags := map[string]bool{"groq": true, "confirm-groq": true}
	if err := fs.Parse(reorderFlags(args, boolFlags)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "error: usage: fusion resynth <search-id> --groq --confirm-groq [--format markdown|json]")
		return 2
	}
	outFmt := strings.ToLower(strings.TrimSpace(*format))
	if outFmt != "markdown" && outFmt != "json" {
		fmt.Fprintf(stderr, "error: unsupported --format %q (expected markdown or json)\n", sanitize(*format))
		return 2
	}
	if !*useGroq {
		fmt.Fprintln(stderr, "error: resynth requires explicit --groq flag (BR-10)")
		return 1
	}
	if !*confirmGroq {
		fmt.Fprintln(stderr, "error: resynth requires explicit --confirm-groq confirmation (BR-10)")
		return 1
	}

	searchID, err := parseUUIDString(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "error: %s\n", sanitize(err.Error()))
		return 2
	}

	cfg, policy, _, err := loadConfigAndPolicy(*configPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}
	if !cfg.Inference.GroqEnabled {
		fmt.Fprintln(stderr, "error: resynth refused because inference.groq_enabled is false (BR-10)")
		return 1
	}
	if strings.TrimSpace(cfg.GroqAPIKey()) == "" {
		fmt.Fprintln(stderr, "error: resynth refused because GROQ_API_KEY is not set (BR-10)")
		return 1
	}

	db, err := openStorage(cfg.DBPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	rec, err := db.GetSearch(searchID)
	if err != nil {
		fmt.Fprintf(stderr, "error loading search %s: %s\n", searchID, sanitize(err.Error()))
		return 1
	}
	meta := decodeSearchMetadata(rec.FiltersJSON)
	if meta.IsDemo {
		policy = security.NewPolicy(cfg.Permissions, true)
	} else {
		cfgCopy := cfg
		cfgCopy.Inference.Backend = model.InferenceGroq
		policy = policyForConfig(cfgCopy, false)
	}

	now := time.Now().UTC()
	sources, err := db.GetSources(searchID, now)
	if err != nil {
		fmt.Fprintf(stderr, "error loading frozen sources for %s: %s\n", searchID, sanitize(err.Error()))
		return 1
	}
	if len(sources) == 0 {
		fmt.Fprintf(stderr, "error: no non-expired frozen sources found for search %s; cannot re-synthesize without re-fetching\n", searchID)
		return 1
	}

	groqClient, err := research.NewGroqClient(cfg.GroqAPIKey(), cfg.Inference.GroqModel, cfg, policy, *confirmGroq, nil)
	if err != nil {
		fmt.Fprintf(stderr, "error: %s\n", sanitize(err.Error()))
		return 1
	}

	snap, byID := reconstructSnapshot(rec, meta, sources)
	applyAuthorizedInferenceScope(snap.SourcesForModel, byID, policy, *confirmGroq)
	orch := research.NewOrchestrator(research.OrchestratorOptions{
		Health:        newCircuitBreaker(db, cfg),
		Spend:         db,
		Policy:        policy,
		GroqConfirmed: *confirmGroq,
		GroqConfig:    cfg,
		SynthesisOpts: research.SynthesisOptions{
			AllowRepair:         true,
			MaxCompletionTokens: cfg.Inference.MaxCompletionTokens,
			Policy:              policy,
		},
	})

	estCost := research.EstimateGroqCost(cfg.Inference.InputTokenBudget, cfg.Inference.MaxCompletionTokens, true)
	fmt.Fprintf(stderr, "Re-synthesizing frozen snapshot %s via Groq (zero re-fetch, est=%s)...\n",
		snap.SnapshotHash, estCost.String())

	synthRes, err := orch.ReSynthesizeGroq(ctx, snap, byID, groqClient, cfg, *confirmGroq, estCost)
	if err != nil {
		fmt.Fprintf(stderr, "error during Groq re-synthesis: %s\n", sanitize(err.Error()))
		return 1
	}

	if canCacheSnapshot(byID, meta.IsDemo) {
		scope := security.DefaultLivePermissionScope()
		if meta.IsDemo {
			scope = security.DemoPermissionScope()
		} else {
			scope.Cache = true
		}
		_ = db.SaveReport(searchID, snap.SnapshotHash, synthRes.Report, scope, storage.DefaultReportTTL, now)
	}

	if outFmt == "json" {
		raw, err := research.ExportJSON(snap, &synthRes.Report, byID, policy)
		if err != nil {
			fmt.Fprintf(stderr, "error formatting JSON: %s\n", sanitize(err.Error()))
			return 1
		}
		fmt.Fprintf(stdout, "%s\n", raw)
		return 0
	}
	md, err := research.ExportMarkdown(snap, &synthRes.Report, byID, policy)
	if err != nil {
		fmt.Fprintf(stderr, "error formatting markdown: %s\n", sanitize(err.Error()))
		return 1
	}
	fmt.Fprint(stdout, md)
	return 0
}

func runHealth(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	_ = ctx
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to TOML config file")
	asJSON := fs.Bool("json", false, "output JSON")
	reset := fs.Bool("reset", false, "reset open/degraded adapter circuit breakers")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"json": true, "reset": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, _, _, err := loadConfigAndPolicy(*configPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}
	db, err := openStorage(cfg.DBPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	cb := newCircuitBreaker(db, cfg)
	if *reset {
		existing, err := db.ListHealth()
		if err != nil {
			fmt.Fprintf(stderr, "error listing adapter health: %s\n", sanitize(err.Error()))
			return 1
		}
		now := time.Now().UTC()
		resetCount := 0
		for _, h := range existing {
			if h.CircuitState != model.CircuitClosed || h.ConsecutiveFailures > 0 {
				if err := cb.RecordSuccess(h.AdapterSlug, h.Backend, now); err != nil {
					fmt.Fprintf(stderr, "error resetting %s/%s: %s\n", h.AdapterSlug, h.Backend, sanitize(err.Error()))
					return 1
				}
				resetCount++
			}
		}
		if !*asJSON {
			fmt.Fprintf(stderr, "Reset %d adapter circuit breaker(s).\n", resetCount)
		}
	}

	healthRows, err := db.ListHealth()
	if err != nil {
		fmt.Fprintf(stderr, "error listing adapter health: %s\n", sanitize(err.Error()))
		return 1
	}
	manifestRows, err := db.ListManifest()
	if err != nil {
		fmt.Fprintf(stderr, "error listing manifest: %s\n", sanitize(err.Error()))
		return 1
	}
	smokeRows, err := db.ListSmokeTests("", 20)
	if err != nil {
		fmt.Fprintf(stderr, "error listing smoke tests: %s\n", sanitize(err.Error()))
		return 1
	}

	var alerts []string
	for _, h := range healthRows {
		if cb.NeedsAlert(h) {
			alerts = append(alerts, fmt.Sprintf("%s (%s): %d consecutive failures (circuit=%s)",
				h.AdapterSlug, h.Backend, h.ConsecutiveFailures, h.CircuitState))
		}
	}

	rep := HealthReport{
		DBPath:           db.Path(),
		FailureThreshold: cfg.Health.FailureAlertThreshold,
		Alerts:           alerts,
		AdapterHealth:    healthRows,
		Manifest:         manifestRows,
		RecentSmokeTests: smokeRows,
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "error encoding health JSON: %s\n", sanitize(err.Error()))
			return 1
		}
		return 0
	}

	fmt.Fprint(stdout, formatHealthText(rep))
	return 0
}

func runCache(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	_ = ctx
	fs := flag.NewFlagSet("cache", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to TOML config file")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "error: usage: fusion cache <purge|clear|clear-history> [--config path]")
		return 2
	}
	action := strings.ToLower(strings.TrimSpace(fs.Arg(0)))

	cfg, _, _, err := loadConfigAndPolicy(*configPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}
	db, err := openStorage(cfg.DBPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	switch action {
	case "purge":
		res, err := db.PurgeExpired(time.Now().UTC())
		if err != nil {
			fmt.Fprintf(stderr, "error purging expired rows: %s\n", sanitize(err.Error()))
			return 1
		}
		fmt.Fprintf(stdout, "Purged expired rows: sources=%d reports=%d trend_cache=%d\n",
			res.SourcesDeleted, res.ReportsDeleted, res.TrendCacheDeleted)
		return 0
	case "clear":
		if err := db.ClearCache(); err != nil {
			fmt.Fprintf(stderr, "error clearing cache: %s\n", sanitize(err.Error()))
			return 1
		}
		fmt.Fprintln(stdout, "Cleared trend cache.")
		return 0
	case "clear-history":
		if err := db.ClearHistory(); err != nil {
			fmt.Fprintf(stderr, "error clearing history: %s\n", sanitize(err.Error()))
			return 1
		}
		fmt.Fprintln(stdout, "Cleared search history (adapter health, manifests, smoke tests, spend ledger, and trend cache preserved).")
		return 0
	default:
		fmt.Fprintf(stderr, "error: unknown cache action %q (expected purge, clear, or clear-history)\n", sanitize(action))
		return 2
	}
}

// reorderFlags moves flag tokens ahead of positional arguments so Go's stdlib flag
// package accepts flags both before and after positional args (e.g. search "q" --demo).
func reorderFlags(args []string, boolFlags map[string]bool) []string {
	var flags []string
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flags = append(flags, arg)
			if strings.Contains(arg, "=") {
				continue
			}
			name := strings.TrimLeft(arg, "-")
			if name == "h" || name == "help" || boolFlags[name] {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, arg)
	}
	return append(flags, positional...)
}

func runUpdate(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to TOML config file")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	cfg, _, _, err := loadConfigAndPolicy(*configPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}
	fmt.Fprintln(stderr, "Updating optional helpers and local backend images...")
	rep := EnsureDeps(ctx, cfg, true, execBootstrapRunner{})
	if rep.PipNote != "" {
		fmt.Fprintln(stdout, rep.PipNote)
	}
	if rep.DockerNote != "" {
		fmt.Fprintln(stdout, rep.DockerNote)
	}
	return 0
}

func launchTUI(ctx context.Context, args []string, demo bool, stderr io.Writer) int {
	fs := flag.NewFlagSet("fusion", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to TOML config file")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfgPath := strings.TrimSpace(*configPath)
	if cfgPath == "" && !demo {
		cfgPath = config.DefaultConfigPath()
	}
	cfg, _, _, err := loadConfigAndPolicy(cfgPath, demo)
	if err != nil {
		fmt.Fprintf(stderr, "error loading config: %s\n", sanitize(err.Error()))
		return 1
	}

	db, err := openStorage(cfg.DBPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "error opening database: %s\n", sanitize(err.Error()))
		return 1
	}
	defer db.Close()

	ctrlPolicy := policyForConfig(cfg, demo)
	ctrl := newFusionControllerWithPaths(cfg, cfgPath, config.DefaultGroqKeyPath(), db, demo, ctrlPolicy, nil, nil, nil)
	bootCtx, cancelBoot := context.WithCancel(ctx)
	defer cancelBoot()
	if !demo {
		ctrl.startBootstrap(bootCtx)
	}
	if err := runTUI(ctx, ctrl); err != nil {
		fmt.Fprintf(stderr, "error running TUI: %s\n", sanitize(err.Error()))
		return 1
	}
	return 0
}

func persistSearchResult(
	db *storage.DB,
	plan research.ExecutionPlan,
	res research.ResearchResult,
	demo bool,
	scenario providers.DemoScenario,
	now time.Time,
	stderr io.Writer,
) {
	warn := func(format string, args ...any) {
		if stderr != nil {
			fmt.Fprintf(stderr, format, args...)
		}
	}
	meta := SearchMetadata{
		Mode:               plan.Request.Mode,
		Geo:                plan.Request.Geo,
		Locale:             plan.Request.Locale,
		TimeRange:          plan.Request.TimeRange,
		TrendKeyword:       plan.Request.TrendKeyword,
		Providers:          plan.Request.Providers,
		IsDemo:             demo,
		DemoScenario:       string(scenario),
		AIEnabled:          plan.Request.AIEnabled,
		InferenceBackend:   plan.Request.InferenceBackend,
		SnapshotHash:       res.Snapshot.SnapshotHash,
		SourceIDs:          res.Snapshot.SourceIDs,
		DegradedProviders:  res.Snapshot.DegradedProviders,
		ProviderStatuses:   res.Snapshot.ProviderStatuses,
		TopicTrendSourceID: res.Snapshot.TopicTrendSourceID,
		LocalModelNotice:   extractLocalModelNotice(res.Report),
		EstimatedCost:      plan.EstimatedCost,
		CostState:          plan.CostState,
		GeneratedAt:        res.Snapshot.GeneratedAt,
	}
	status := "ok"
	if len(res.Snapshot.DegradedProviders) > 0 || res.SynthesisErr != nil {
		status = "partial"
	}
	if err := db.SaveSearch(model.SearchRecord{
		ID:          plan.Request.SearchID,
		Query:       plan.Request.Query,
		FiltersJSON: encodeSearchMetadata(meta),
		CreatedAt:   now,
		Status:      status,
	}); err != nil {
		warn("WARN: failed to save search header: %s\n", sanitize(err.Error()))
	}

	orderedSources := make([]model.Source, 0, len(res.SourcesByID))
	for _, id := range browseIDs(res.SourcesByID) {
		if src, ok := res.SourcesByID[id]; ok {
			orderedSources = append(orderedSources, src)
		}
	}
	if _, err := db.SaveSources(plan.Request.SearchID, orderedSources, storage.DefaultSourceTTL, now); err != nil {
		warn("WARN: failed to save sources: %s\n", sanitize(err.Error()))
	}
	if err := db.SaveSourceEdges(plan.Request.SearchID, res.Edges); err != nil {
		warn("WARN: failed to save source edges: %s\n", sanitize(err.Error()))
	}
	// Non-cacheable discovery links are outside the synthesis snapshot.
	if res.Report != nil && canCacheReportEvidence(res.Snapshot, demo) {
		reportScope := security.DefaultLivePermissionScope()
		if demo {
			reportScope = security.DemoPermissionScope()
		} else {
			reportScope.Cache = true
		}
		if err := db.SaveReport(plan.Request.SearchID, res.Snapshot.SnapshotHash, *res.Report, reportScope, storage.DefaultReportTTL, now); err != nil {
			warn("WARN: failed to save report: %s\n", sanitize(err.Error()))
		}
	}
}
