package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

var _ ui.Controller = (*fusionController)(nil)

type fusionController struct {
	cfg                config.Config
	cfgPath            string
	groqKeyPath        string
	browserlessKeyPath string
	monidKeyPath       string
	db                 *storage.DB
	demo               bool
	policy             *security.Policy

	mu      sync.RWMutex
	state   ui.ViewState
	lastOpt ui.SearchOptions
	hasLast bool
	cancel  context.CancelFunc

	// Injectable hooks for tests; nil uses production defaults.
	httpClient  *http.Client
	openURLFn   func(string) error
	probeFn     func(context.Context, config.Config) bool
	bootstrapFn func(context.Context, config.Config) BootstrapReport
}

// policyForConfig enables ScopeInferenceGroq only when the user explicitly selected
// cloud (Groq) inference via setup or /cloud (never silently altering Cache or local defaults).
func policyForConfig(cfg config.Config, demo bool) *security.Policy {
	if demo {
		return security.NewPolicy(cfg.Permissions, true)
	}
	if cfg.Inference.GroqEnabled && cfg.Inference.Backend == model.InferenceGroq {
		overrides := make(map[model.Provider]model.PermissionScope, len(cfg.Permissions)+4)
		for k, v := range cfg.Permissions {
			overrides[k] = v
		}
		for _, p := range research.SearchProviders(true) {
			ps, ok := overrides[p]
			if !ok {
				ps = security.DefaultLivePermissionScope()
			}
			if cfg.Adapters.UsesHNLinks(p) || (p == model.ProviderReddit && cfg.Adapters.RedditBackend == config.RedditBackendOAuth) {
				continue
			}
			ps.InferenceGroq = true
			overrides[p] = ps
		}
		return security.NewPolicy(overrides, false)
	}
	return security.NewPolicy(cfg.Permissions, false)
}

func newFusionController(cfg config.Config, db *storage.DB, demo bool, policy *security.Policy) *fusionController {
	return newFusionControllerWithPaths(cfg, "", "", db, demo, policy, nil, nil, nil)
}

func newFusionControllerWithHooks(
	cfg config.Config,
	db *storage.DB,
	demo bool,
	policy *security.Policy,
	httpClient *http.Client,
	openURLFn func(string) error,
	probeFn func(context.Context, config.Config) bool,
) *fusionController {
	return newFusionControllerWithPaths(cfg, "", "", db, demo, policy, httpClient, openURLFn, probeFn)
}

func newFusionControllerWithPaths(
	cfg config.Config,
	cfgPath string,
	groqKeyPath string,
	db *storage.DB,
	demo bool,
	policy *security.Policy,
	httpClient *http.Client,
	openURLFn func(string) error,
	probeFn func(context.Context, config.Config) bool,
) *fusionController {
	if strings.TrimSpace(cfgPath) == "" {
		cfgPath = config.DefaultConfigPath()
	}
	if strings.TrimSpace(groqKeyPath) == "" {
		groqKeyPath = config.DefaultGroqKeyPath()
	}
	if policy == nil {
		policy = policyForConfig(cfg, demo)
	}
	mode := cfg.Search.Mode
	if !mode.Valid() {
		mode = model.ModeQuick
	}
	geo := strings.ToUpper(strings.TrimSpace(cfg.Search.Geo))
	if geo == "" {
		geo = "IN"
	}
	tr := cfg.Search.TimeRange
	if !tr.Valid() {
		tr = model.TimeRangeMonth
	}
	backend := cfg.Inference.Backend
	if !backend.Valid() {
		backend = model.InferenceLocal
	}
	hasGroqKey := strings.TrimSpace(cfg.GroqAPIKey()) != ""
	hasMonidKey := strings.TrimSpace(cfg.MonidAPIKey()) != ""
	estCost := model.ZeroUSD
	costState := model.CostZeroLocal
	if backend == model.InferenceGroq && hasGroqKey && !demo {
		estCost = research.EstimateGroqCost(cfg.Inference.InputTokenBudget, cfg.Inference.MaxCompletionTokens, true)
		costState = model.CostEstimated
	}

	c := &fusionController{
		cfg:                cfg,
		cfgPath:            cfgPath,
		groqKeyPath:        groqKeyPath,
		browserlessKeyPath: config.DefaultBrowserlessKeyPath(),
		monidKeyPath:       config.DefaultMonidKeyPath(),
		db:                 db,
		demo:               demo,
		policy:             policy,
		httpClient:         httpClient,
		openURLFn:          openURLFn,
		probeFn:            probeFn,
		state: ui.ViewState{
			Screen:                        ui.ScreenHome,
			Mode:                          mode,
			Geo:                           geo,
			TimeRange:                     tr,
			Demo:                          demo,
			DashboardOff:                  !demo && !cfg.Trends.DashboardEnabled,
			EstimatedCost:                 estCost,
			CostState:                     costState,
			SourceCounts:                  map[model.Provider]int{},
			SourcesByID:                   map[string]model.Source{},
			LocalRuntime:                  string(cfg.Inference.LocalRuntime),
			LocalModel:                    cfg.Inference.LocalModel,
			GroqEnabled:                   cfg.Inference.GroqEnabled,
			NeedsSetup:                    !demo, // Ask on every live launch, even with a saved key.
			NeedsBrowserlessPrompt:        !demo && cfg.BrowserlessAPIKey() == "" && (!cfg.BrowserlessPrompted || (!cfg.MonidPrompted && !hasMonidKey)),
			HasBrowserlessKey:             cfg.BrowserlessAPIKey() != "",
			PythonBrowserlessKeyAvailable: !demo && cfg.BrowserlessAPIKey() == "" && config.PythonBrowserlessKey() != "",
			NeedsMonidPrompt:              !demo && !cfg.MonidPrompted && !hasMonidKey,
			InferenceBackend:              backend,
			HasGroqKey:                    hasGroqKey,
			HasMonidKey:                   hasMonidKey,
			EnabledProviders:              initialProviders(cfg, policy),
		},
	}

	if demo {
		c.state.EnabledProviders = research.SearchProviders(true)
	} else {
		off := map[model.Provider]string{}
		c.state.ProviderNotes = map[model.Provider]string{model.ProviderTopicTrends: "optional keyword interest"}
		for _, provider := range research.SearchProviders(true) {
			if cfg.Adapters.UsesHNLinks(provider) {
				c.state.ProviderNotes[provider] = "HN links · display only"
				if cfg.Permissions[provider].InferenceLocal || cfg.Permissions[provider].InferenceGroq {
					c.state.ProviderNotes[provider] = "HN links"
				}
			}
			if !policy.Allowed(provider, security.ScopeCollect) {
				off[provider] = "disabled in config"
			}
		}
		if !cfg.Trends.TopicReportEnabled {
			off[model.ProviderTopicTrends] = "reports disabled"
		}
		if cfg.Adapters.RedditBackend == config.RedditBackendOAuth {
			if !cfg.Permissions[model.ProviderReddit].Collect {
				off[model.ProviderReddit] = "approval + OAuth required"
			} else if !providers.RedditOAuthConfigured() {
				off[model.ProviderReddit] = "OAuth credentials missing"
			}
		}
		if off[model.ProviderX] != "" && cfg.Adapters.XBackend == config.XBackendFxTwitter {
			off[model.ProviderX] = "search needs Nitter"
		}
		c.state.UnavailableProviders = off
	}
	// Populate initial state strictly from real SQLite tables (never synthetic data).
	if db != nil {
		if hist, err := db.ListSearches(20); err == nil && hist != nil {
			c.state.History = hist
		}
		if health, err := db.ListHealth(); err == nil && health != nil {
			c.state.AdapterHealth = health
		}
		if manifest, err := db.ListManifest(); err == nil && manifest != nil {
			c.state.Manifest = manifest
		}
		if smoke, err := db.ListSmokeTests("", 20); err == nil && smoke != nil {
			c.state.RecentSmokeTests = smoke
		}
	}

	if !demo {
		pCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		c.state.LocalOnline = c.probeLocal(pCtx)
	}
	return c
}

func (c *fusionController) probeLocal(ctx context.Context) bool {
	if c.probeFn != nil {
		return c.probeFn(ctx, c.cfg)
	}
	return probeLocalRuntime(ctx, c.cfg, c.httpClient)
}

func probeLocalRuntime(ctx context.Context, cfg config.Config, client *http.Client) bool {
	var endpoint string
	if cfg.Inference.LocalRuntime == model.RuntimeOllama {
		base := strings.TrimRight(strings.TrimSpace(cfg.Inference.OllamaURL), "/")
		if base == "" {
			base = research.DefaultOllamaBaseURL
		}
		endpoint = base + "/api/tags"
	} else {
		base := research.DefaultLlamaCppBaseURL
		if strings.TrimSpace(cfg.Inference.OllamaURL) != "" && cfg.Inference.OllamaURL != research.DefaultOllamaBaseURL {
			base = strings.TrimRight(strings.TrimSpace(cfg.Inference.OllamaURL), "/")
		}
		endpoint = base + "/health"
	}

	if client == nil {
		client = &http.Client{Timeout: 1500 * time.Millisecond}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// State returns an immutable snapshot copy of the current ViewState.
func (c *fusionController) State() ui.ViewState {
	c.mu.RLock()
	defer c.mu.RUnlock()

	st := c.state
	if c.state.DegradedBanners != nil {
		st.DegradedBanners = append([]string(nil), c.state.DegradedBanners...)
	}
	if c.state.SourceCounts != nil {
		sc := make(map[model.Provider]int, len(c.state.SourceCounts))
		for k, v := range c.state.SourceCounts {
			sc[k] = v
		}
		st.SourceCounts = sc
	}
	if c.state.Sources != nil {
		st.Sources = append([]model.Source(nil), c.state.Sources...)
	}
	if c.state.SourcesByID != nil {
		sb := make(map[string]model.Source, len(c.state.SourcesByID))
		for k, v := range c.state.SourcesByID {
			sb[k] = v
		}
		st.SourcesByID = sb
	}
	if c.state.ProviderStatuses != nil {
		st.ProviderStatuses = append([]model.ProviderStatus(nil), c.state.ProviderStatuses...)
	}
	if c.state.TrendingNow != nil {
		st.TrendingNow = append([]model.TrendingNowItem(nil), c.state.TrendingNow...)
	}
	if c.state.AdapterHealth != nil {
		st.AdapterHealth = append([]model.AdapterHealth(nil), c.state.AdapterHealth...)
	}
	if c.state.Manifest != nil {
		st.Manifest = append([]model.AdapterManifestEntry(nil), c.state.Manifest...)
	}
	if c.state.RecentSmokeTests != nil {
		st.RecentSmokeTests = append([]model.SmokeTestRun(nil), c.state.RecentSmokeTests...)
	}
	if c.state.History != nil {
		st.History = append([]model.SearchRecord(nil), c.state.History...)
	}
	if c.state.Report != nil {
		rep := *c.state.Report
		st.Report = &rep
	}
	if c.state.TopicTrend != nil {
		tr := *c.state.TopicTrend
		st.TopicTrend = &tr
	}
	if c.state.TrendsFetchedAt != nil {
		t := *c.state.TrendsFetchedAt
		st.TrendsFetchedAt = &t
	}
	if c.state.LastSearchID != nil {
		id := *c.state.LastSearchID
		st.LastSearchID = &id
	}
	if c.state.EnabledProviders != nil {
		st.EnabledProviders = append([]model.Provider(nil), c.state.EnabledProviders...)
	}
	return st
}

// Search executes a bounded research run, streaming incremental AdapterEvents to sink.
func (c *fusionController) Search(ctx context.Context, opts ui.SearchOptions, sink ui.EventSink) error {
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return errors.New("search query is required")
	}

	effectiveDemo := opts.Demo || c.demo
	c.mu.RLock()
	activeBackend := c.state.InferenceBackend
	hasGroqKey := c.state.HasGroqKey
	enabledProviders := append([]model.Provider(nil), c.state.EnabledProviders...)
	cfgSnap := c.cfg
	policy := c.policy
	c.mu.RUnlock()

	if effectiveDemo {
		policy = security.NewPolicy(cfgSnap.Permissions, true)
	}

	mode := opts.Mode
	if !mode.Valid() {
		mode = cfgSnap.Search.Mode
	}
	geo := strings.ToUpper(strings.TrimSpace(opts.Geo))
	if geo == "" {
		geo = cfgSnap.Search.Geo
	}
	tr := opts.TimeRange
	if !tr.Valid() {
		tr = cfgSnap.Search.TimeRange
	}
	providersList := opts.Providers
	if len(providersList) == 0 {
		providersList = enabledProviders
		if strings.TrimSpace(opts.TrendKeyword) != "" && !slices.Contains(providersList, model.ProviderTopicTrends) {
			providersList = append(providersList, model.ProviderTopicTrends)
		}
		if len(providersList) == 0 {
			return errors.New("no search providers enabled, select a provider in /sources")
		}
	}
	scenario := opts.DemoScenario
	if scenario == "" {
		scenario = providers.DemoScenarioDefault
	}

	// Only use Groq when explicitly requested OR explicitly selected as active backend in setup / /cloud.
	// Never automatically fall back from local to Groq (BR-10).
	if !opts.UseGroq && !effectiveDemo && activeBackend == model.InferenceGroq && hasGroqKey && cfgSnap.Inference.GroqEnabled {
		opts.UseGroq = true
		opts.ConfirmGroq = true
	}

	backend := model.InferenceLocal
	if opts.UseGroq {
		backend = model.InferenceGroq
		if !cfgSnap.Inference.GroqEnabled {
			return errors.New("groq refused: inference.groq_enabled is false (BR-10)")
		}
		if !opts.ConfirmGroq {
			return errors.New("groq refused: explicit confirmation required (BR-10)")
		}
		if strings.TrimSpace(cfgSnap.GroqAPIKey()) == "" {
			return errors.New("groq refused: GROQ_API_KEY is not set (BR-10)")
		}
	}

	req := model.SearchRequest{
		SearchID:         uuid.New(),
		Query:            query,
		Mode:             mode,
		Providers:        providersList,
		Geo:              geo,
		Locale:           cfgSnap.Search.Locale,
		TimeRange:        tr,
		AIEnabled:        !opts.NoAI,
		InferenceBackend: backend,
	}
	if kw := strings.TrimSpace(opts.TrendKeyword); kw != "" {
		req.TrendKeyword = &kw
	}

	plan, err := research.Plan(req, cfgSnap, policy)
	if err != nil {
		return err
	}

	var llmClient research.LLMClient
	if plan.Request.AIEnabled {
		if opts.UseGroq {
			gc, gErr := research.NewGroqClient(cfgSnap.GroqAPIKey(), cfgSnap.Inference.GroqModel, cfgSnap, policy, opts.ConfirmGroq, c.httpClient)
			if gErr != nil {
				return gErr
			}
			llmClient = gc
		} else {
			llmClient = buildLocalLLMClient(cfgSnap, effectiveDemo)
		}
	}

	// Cancel any in-flight search before starting the new one.
	c.Cancel()
	searchCtx, cancel := context.WithCancel(ctx)

	c.mu.Lock()
	c.cancel = cancel
	c.lastOpt = opts
	c.hasLast = true
	c.state.Screen = ui.ScreenResults
	c.state.Query = query
	c.state.Mode = plan.Request.Mode
	c.state.Geo = plan.Request.Geo
	c.state.TimeRange = plan.Request.TimeRange
	c.state.Demo = effectiveDemo
	c.state.Loading = true
	c.state.EstimatedCost = plan.EstimatedCost
	c.state.CostState = plan.CostState
	c.state.StatusMessage = "Running research..."
	c.state.ErrorMessage = ""
	c.state.DegradedBanners = nil
	c.state.SourceCounts = map[model.Provider]int{}
	c.state.Sources = nil
	c.state.SourcesByID = map[string]model.Source{}
	c.state.ProviderStatuses = nil
	c.state.Report = nil
	c.state.TopicTrend = nil
	c.state.SnapshotHash = ""
	c.mu.Unlock()

	defer func() {
		cancel()
		c.mu.Lock()
		c.cancel = nil
		c.state.Loading = false
		c.mu.Unlock()
	}()

	var healthGate research.HealthGate = demoHealthGate{}
	if !effectiveDemo && c.db != nil {
		healthGate = newCircuitBreaker(c.db, c.cfg)
	}
	reg := buildRegistry(c.cfg, effectiveDemo, scenario, c.httpClient)
	adapters := wrapAdaptersForGroq(reg, policy, opts.UseGroq && opts.ConfirmGroq)

	var spend research.SpendRecorder
	if c.db != nil {
		spend = c.db
	}

	orch := research.NewOrchestrator(research.OrchestratorOptions{
		Adapters:      adapters,
		Health:        healthGate,
		Spend:         spend,
		Policy:        policy,
		LLM:           llmClient,
		GroqConfirmed: opts.ConfirmGroq,
		GroqConfig:    c.cfg,
		OnEvent: func(ev model.AdapterEvent) {
			// Enforce the same display permissions while streaming as on the final snapshot.
			if ev.Source != nil && !policy.AllowedForSource(*ev.Source, security.ScopeDisplay) {
				ev.Source = nil
			}
			if ev.Trend != nil && !policy.Allowed(model.ProviderTopicTrends, security.ScopeDisplay) {
				ev.Trend = nil
			}
			if ev.Source == nil && ev.Trend == nil && ev.Status == nil {
				return
			}
			c.applyAdapterEvent(ev)
			if sink != nil {
				sink.OnAdapterEvent(ev)
			}
		},
		SynthesisOpts: research.SynthesisOptions{
			AllowRepair:         !effectiveDemo,
			MaxCompletionTokens: plan.Request.Limits.MaxCompletionTokens,
			Policy:              policy,
		},
	})

	res, runErr := orch.Run(searchCtx, plan)
	if errors.Is(searchCtx.Err(), context.Canceled) {
		c.mu.Lock()
		c.state.StatusMessage = "Cancelled"
		c.state.ErrorMessage = ""
		c.mu.Unlock()
		return context.Canceled
	}
	if runErr != nil {
		c.mu.Lock()
		c.state.ErrorMessage = sanitize(runErr.Error())
		c.state.StatusMessage = "Search failed"
		c.mu.Unlock()
		return runErr
	}

	orderedSources := make([]model.Source, 0, len(res.Snapshot.SourceIDs))
	counts := make(map[model.Provider]int)
	for _, id := range browseIDs(res.SourcesByID) {
		if src, ok := res.SourcesByID[id]; ok && policy.AllowedForSource(src, security.ScopeDisplay) {
			orderedSources = append(orderedSources, src)
			counts[src.Provider]++
		}
	}

	if c.db != nil {
		persistSearchResult(c.db, plan, res, effectiveDemo, scenario, time.Now().UTC(), nil)
	}

	searchID := plan.Request.SearchID
	banners := buildDegradedBannerList(res.Snapshot.DegradedProviders, plan.Warnings)

	c.mu.Lock()
	c.state.Sources = orderedSources
	c.state.SourcesByID = res.SourcesByID
	c.state.SourceCounts = counts
	c.state.ProviderStatuses = res.ProviderStatuses
	c.state.Report = res.Report
	c.state.TopicTrend = res.Trend
	c.state.SnapshotHash = res.Snapshot.SnapshotHash
	c.state.DegradedBanners = banners
	c.state.LastSearchID = &searchID
	if res.SynthesisErr != nil {
		c.state.ErrorMessage = sanitize(res.SynthesisErr.Error())
		c.state.StatusMessage = fmt.Sprintf("Sources ready (%d); synthesis unavailable", len(orderedSources))
	} else {
		c.state.StatusMessage = fmt.Sprintf("Done (%d sources, %dms)", len(orderedSources), res.ElapsedMS)
	}
	if c.db != nil {
		if hist, err := c.db.ListSearches(20); err == nil {
			c.state.History = hist
		}
		if !effectiveDemo {
			if health, err := c.db.ListHealth(); err == nil {
				c.state.AdapterHealth = health
			}
		}
	}
	c.mu.Unlock()

	return nil
}

func (c *fusionController) applyAdapterEvent(ev model.AdapterEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ev.Source != nil {
		src := *ev.Source
		c.state.Sources = append(c.state.Sources, src)
		if c.state.SourceCounts == nil {
			c.state.SourceCounts = map[model.Provider]int{}
		}
		c.state.SourceCounts[src.Provider]++
		if src.ID != "" {
			if c.state.SourcesByID == nil {
				c.state.SourcesByID = map[string]model.Source{}
			}
			c.state.SourcesByID[src.ID] = src
		}
	}
	if ev.Trend != nil {
		tr := *ev.Trend
		c.state.TopicTrend = &tr
	}
	if ev.Status != nil {
		st := *ev.Status
		replaced := false
		for i := range c.state.ProviderStatuses {
			if c.state.ProviderStatuses[i].Provider == st.Provider && c.state.ProviderStatuses[i].Stage == st.Stage {
				c.state.ProviderStatuses[i] = st
				replaced = true
				break
			}
		}
		if !replaced {
			c.state.ProviderStatuses = append(c.state.ProviderStatuses, st)
		}
	}
}

func buildDegradedBannerList(degraded []string, warnings []string) []string {
	var out []string
	for _, w := range warnings {
		out = append(out, sanitize(w))
	}
	for _, d := range degraded {
		out = append(out, sanitize(d))
	}
	return out
}

// Cancel aborts any active in-flight search.
func (c *fusionController) Cancel() {
	c.mu.Lock()
	cancel := c.cancel
	c.cancel = nil
	wasLoading := c.state.Loading
	if wasLoading {
		c.state.Loading = false
		c.state.StatusMessage = "Search cancelled"
	}
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Retry re-runs the most recent SearchOptions.
func (c *fusionController) Retry(ctx context.Context, sink ui.EventSink) error {
	c.mu.RLock()
	hasLast := c.hasLast
	last := c.lastOpt
	c.mu.RUnlock()
	if !hasLast {
		return errors.New("no previous search to retry")
	}
	return c.Search(ctx, last, sink)
}

// TrendingNow fetches Trending Now discovery entries (cache-first in live mode; zero synthetic fallback).
func (c *fusionController) TrendingNow(ctx context.Context, geo string, limit int, demo bool) ([]model.TrendingNowItem, bool, error) {
	effectiveDemo := demo || c.demo
	if !effectiveDemo && (!c.cfg.Trends.DashboardEnabled || !c.policy.Allowed(model.ProviderTopicTrends, security.ScopeCollect) || !c.policy.Allowed(model.ProviderTopicTrends, security.ScopeDisplay)) {
		return nil, false, nil
	}
	geo = strings.ToUpper(strings.TrimSpace(geo))
	if geo == "" {
		geo = strings.ToUpper(strings.TrimSpace(c.cfg.Search.Geo))
	}
	if geo == "" {
		geo = "IN"
	}
	if limit <= 0 {
		limit = c.cfg.Trends.TrendingMaxItems
	}
	if limit <= 0 {
		limit = 10
	}

	now := time.Now().UTC()
	if effectiveDemo {
		items := providers.DemoTrendingNow(geo)
		if len(items) > limit {
			items = items[:limit]
		}
		if c.db != nil {
			_ = c.db.PutTrendingNow(geo, c.cfg.Search.Locale, c.cfg.Trends.TrendingHours, items, security.DemoPermissionScope(), now)
		}
		c.mu.Lock()
		c.state.TrendingNow = items
		c.state.TrendsFetchedAt = &now
		c.state.TrendsStale = false
		c.mu.Unlock()
		return items, false, nil
	}

	if c.db != nil {
		if cached, fetchedAt, _, err := c.db.GetTrendingNow(geo, c.cfg.Search.Locale, c.cfg.Trends.TrendingHours, now, false); err == nil {
			if len(cached) > limit {
				cached = cached[:limit]
			}
			c.mu.Lock()
			c.state.TrendingNow = cached
			c.state.TrendsFetchedAt = &fetchedAt
			c.state.TrendsStale = false
			c.mu.Unlock()
			return cached, false, nil
		}
	}

	adapter := providers.NewTrendsLocalAdapter(c.cfg.Adapters, c.httpClient, providers.ExecCommandRunner{})
	liveItems, _, liveErr := adapter.FetchTrendingNow(ctx, geo, limit)
	if liveErr == nil {
		if len(liveItems) > limit {
			liveItems = liveItems[:limit]
		}
		if c.db != nil {
			scope := c.policy.ScopeFor(model.ProviderTopicTrends)
			if scope.Cache {
				_ = c.db.PutTrendingNow(geo, c.cfg.Search.Locale, c.cfg.Trends.TrendingHours, liveItems, scope, now)
			}
		}
		c.mu.Lock()
		c.state.TrendingNow = liveItems
		c.state.TrendsFetchedAt = &now
		c.state.TrendsStale = false
		c.state.ErrorMessage = ""
		c.mu.Unlock()
		return liveItems, false, nil
	}

	if c.db != nil {
		if staleItems, staleAt, isStale, staleErr := c.db.GetTrendingNow(geo, c.cfg.Search.Locale, c.cfg.Trends.TrendingHours, now, true); staleErr == nil {
			if len(staleItems) > limit {
				staleItems = staleItems[:limit]
			}
			c.mu.Lock()
			c.state.TrendingNow = staleItems
			c.state.TrendsFetchedAt = &staleAt
			c.state.TrendsStale = isStale
			c.mu.Unlock()
			return staleItems, isStale, nil
		}
	}

	c.mu.Lock()
	c.state.TrendingNow = nil
	c.state.TrendsFetchedAt = nil
	c.state.TrendsStale = false
	c.state.ErrorMessage = sanitize(liveErr.Error())
	c.mu.Unlock()
	return nil, false, liveErr
}

// Health returns real adapter_health, adapter_manifest, and recent smoke_test_runs from SQLite.
func (c *fusionController) Health(ctx context.Context) ([]model.AdapterHealth, []model.AdapterManifestEntry, []model.SmokeTestRun, error) {
	_ = ctx
	if c.db == nil {
		return nil, nil, nil, nil
	}
	allHealth, err := c.db.ListHealth()
	if err != nil {
		return nil, nil, nil, err
	}
	health := filterActiveHealth(c.cfg, c.demo, allHealth)
	manifest, err := c.db.ListManifest()
	if err != nil {
		return nil, nil, nil, err
	}
	smoke, err := c.db.ListSmokeTests("", 20)
	if err != nil {
		return nil, nil, nil, err
	}
	c.mu.Lock()
	c.state.AdapterHealth = health
	c.state.Manifest = manifest
	c.state.RecentSmokeTests = smoke
	c.mu.Unlock()
	return health, manifest, smoke, nil
}

// filterActiveHealth keeps only rows matching currently registered adapters so
// stale rows from previously configured backends (e.g. reddrix before Monid)
// do not clutter /health. Falls back to all rows if none match.
func filterActiveHealth(cfg config.Config, demo bool, rows []model.AdapterHealth) []model.AdapterHealth {
	if len(rows) == 0 {
		return rows
	}
	reg := buildRegistry(cfg, demo, providers.DemoScenarioDefault, nil)
	active := make(map[string]struct{}, 8)
	for _, meta := range reg.List() {
		active[meta.Slug+"\x00"+meta.Backend] = struct{}{}
	}
	out := make([]model.AdapterHealth, 0, len(rows))
	for _, r := range rows {
		if _, ok := active[r.AdapterSlug+"\x00"+r.Backend]; ok {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return rows
	}
	return out
}

// RunDoctor executes adapter health checks (using :memory: in demo mode) and refreshes diagnostics state.
func (c *fusionController) RunDoctor(ctx context.Context) error {
	targetDB := c.db
	if c.demo || targetDB == nil {
		memDB, err := storage.Open(":memory:")
		if err != nil {
			return err
		}
		defer memDB.Close()
		targetDB = memDB
	}

	if err := seedManifest(targetDB); err != nil {
		return err
	}
	cb := newCircuitBreaker(targetDB, c.cfg)
	reg := buildRegistry(c.cfg, c.demo, providers.DemoScenarioDefault, c.httpClient)
	now := time.Now().UTC()

	for _, prov := range reg.AvailableProviders() {
		if !c.policy.Allowed(prov, security.ScopeCollect) {
			continue
		}
		adapter, ok := reg.Get(prov)
		if !ok {
			continue
		}
		meta := adapter.Meta()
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
		_ = targetDB.RecordSmokeTest(run)
		_, _ = recordSmokeHealth(cb, meta, run, checkErr, now)
	}

	health, _ := targetDB.ListHealth()
	manifest, _ := targetDB.ListManifest()
	smoke, _ := targetDB.ListSmokeTests("", 20)
	online := false
	if !c.demo {
		pCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		online = c.probeLocal(pCtx)
		cancel()
	}

	c.mu.Lock()
	c.state.AdapterHealth = health
	c.state.Manifest = manifest
	c.state.RecentSmokeTests = smoke
	c.state.LocalOnline = online
	c.state.StatusMessage = "Diagnostics refreshed"
	c.mu.Unlock()
	return nil
}

// LoadSearch loads a persisted search, its non-expired sources, and report from SQLite into ViewState.
func (c *fusionController) LoadSearch(ctx context.Context, searchID uuid.UUID) error {
	_ = ctx
	if c.db == nil {
		return errors.New("database is not available")
	}
	rec, err := c.db.GetSearch(searchID)
	if err != nil {
		return err
	}
	meta := decodeSearchMetadata(rec.FiltersJSON)
	now := time.Now().UTC()
	sources, err := c.db.GetSources(searchID, now)
	if err != nil {
		return err
	}
	var reportPtr *model.Report
	if rep, _, rErr := c.db.GetReport(searchID, now); rErr == nil {
		reportPtr = &rep
	}

	snap, byID := reconstructSnapshot(rec, meta, sources)
	counts := make(map[model.Provider]int)
	ordered := make([]model.Source, 0, len(snap.SourceIDs))
	for _, id := range browseIDs(byID) {
		if src, ok := byID[id]; ok && c.policy.AllowedForSource(src, security.ScopeDisplay) {
			ordered = append(ordered, src)
			counts[src.Provider]++
		}
	}

	idCopy := rec.ID
	c.mu.Lock()
	c.state.Screen = ui.ScreenResults
	c.state.Query = rec.Query
	if meta.Mode.Valid() {
		c.state.Mode = meta.Mode
	}
	if meta.Geo != "" {
		c.state.Geo = meta.Geo
	}
	if meta.TimeRange.Valid() {
		c.state.TimeRange = meta.TimeRange
	}
	c.state.Demo = meta.IsDemo
	c.state.EstimatedCost = meta.EstimatedCost
	c.state.CostState = meta.CostState
	c.state.SnapshotHash = snap.SnapshotHash
	c.state.LastSearchID = &idCopy
	c.state.Sources = ordered
	c.state.SourcesByID = byID
	c.state.SourceCounts = counts
	c.state.ProviderStatuses = snap.ProviderStatuses
	c.state.DegradedBanners = buildDegradedBannerList(snap.DegradedProviders, nil)
	c.state.TopicTrend = nil
	c.state.Report = reportPtr
	c.state.StatusMessage = fmt.Sprintf("Loaded search %s", rec.ID.String()[:8])
	c.state.ErrorMessage = ""
	c.mu.Unlock()
	return nil
}

// Export writes a permission-gated Markdown or JSON report for opts.SearchID and returns the path.
func (c *fusionController) Export(ctx context.Context, opts ui.ExportOptions) (string, error) {
	_ = ctx
	if c.db == nil {
		return "", errors.New("database is not available")
	}
	searchID := opts.SearchID
	if searchID == uuid.Nil {
		c.mu.RLock()
		if c.state.LastSearchID != nil {
			searchID = *c.state.LastSearchID
		}
		c.mu.RUnlock()
	}
	if searchID == uuid.Nil {
		return "", errors.New("no search selected for export")
	}

	rec, err := c.db.GetSearch(searchID)
	if err != nil {
		return "", err
	}
	meta := decodeSearchMetadata(rec.FiltersJSON)
	policy := c.policy
	if meta.IsDemo {
		policy = security.NewPolicy(c.cfg.Permissions, true)
	}
	now := time.Now().UTC()
	sources, err := c.db.GetSources(searchID, now)
	if err != nil {
		return "", err
	}
	var reportPtr *model.Report
	if rep, _, rErr := c.db.GetReport(searchID, now); rErr == nil {
		reportPtr = &rep
	}

	snap, byID := reconstructSnapshot(rec, meta, sources)
	outFmt := strings.ToLower(strings.TrimSpace(opts.Format))
	if outFmt == "" {
		outFmt = "markdown"
	}

	var content []byte
	ext := ".md"
	switch outFmt {
	case "json":
		ext = ".json"
		content, err = research.ExportJSON(snap, reportPtr, byID, policy)
		if err == nil {
			content = append(content, '\n')
		}
	case "markdown", "md":
		var md string
		md, err = research.ExportMarkdown(snap, reportPtr, byID, policy)
		content = []byte(md)
	default:
		return "", fmt.Errorf("unsupported export format %q", outFmt)
	}
	if err != nil {
		return "", err
	}

	outPath := strings.TrimSpace(opts.OutPath)
	if outPath == "" {
		outPath = fmt.Sprintf("fusion-report-%s%s", searchID.String()[:8], ext)
	}
	if dir := filepath.Dir(outPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(outPath, content, 0o600); err != nil {
		return "", err
	}

	c.mu.Lock()
	c.state.StatusMessage = fmt.Sprintf("Exported %s", outPath)
	c.mu.Unlock()
	return outPath, nil
}

// OpenURL opens a validated HTTP(S) URL using the non-shell OS launcher.
func (c *fusionController) OpenURL(rawURL string) error {
	if c.openURLFn != nil {
		return c.openURLFn(rawURL)
	}
	return security.SafeOpenURL(rawURL)
}

// ReSynthGroq explicitly re-synthesizes a frozen snapshot via Groq without re-fetching (BR-10).
func (c *fusionController) ReSynthGroq(ctx context.Context, searchID uuid.UUID, confirmed bool) (*model.Report, error) {
	if !confirmed {
		return nil, errors.New("groq re-synthesis refused: explicit confirmation required (BR-10)")
	}
	if !c.cfg.Inference.GroqEnabled {
		return nil, errors.New("groq re-synthesis refused: inference.groq_enabled is false (BR-10)")
	}
	if strings.TrimSpace(c.cfg.GroqAPIKey()) == "" {
		return nil, errors.New("groq re-synthesis refused: GROQ_API_KEY is not set (BR-10)")
	}
	if c.db == nil {
		return nil, errors.New("database is not available")
	}

	rec, err := c.db.GetSearch(searchID)
	if err != nil {
		return nil, err
	}
	meta := decodeSearchMetadata(rec.FiltersJSON)
	policy := c.policy
	if meta.IsDemo {
		policy = security.NewPolicy(c.cfg.Permissions, true)
	}
	now := time.Now().UTC()
	sources, err := c.db.GetSources(searchID, now)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, errors.New("no non-expired frozen sources available for re-synthesis")
	}

	groqClient, err := research.NewGroqClient(c.cfg.GroqAPIKey(), c.cfg.Inference.GroqModel, c.cfg, policy, confirmed, c.httpClient)
	if err != nil {
		return nil, err
	}

	snap, byID := reconstructSnapshot(rec, meta, sources)
	applyAuthorizedInferenceScope(snap.SourcesForModel, byID, policy, confirmed)
	orch := research.NewOrchestrator(research.OrchestratorOptions{
		Health:        newCircuitBreaker(c.db, c.cfg),
		Spend:         c.db,
		Policy:        policy,
		GroqConfirmed: confirmed,
		GroqConfig:    c.cfg,
		SynthesisOpts: research.SynthesisOptions{
			AllowRepair:         true,
			MaxCompletionTokens: c.cfg.Inference.MaxCompletionTokens,
			Policy:              policy,
		},
	})
	estCost := research.EstimateGroqCost(c.cfg.Inference.InputTokenBudget, c.cfg.Inference.MaxCompletionTokens, true)
	synthRes, err := orch.ReSynthesizeGroq(ctx, snap, byID, groqClient, c.cfg, confirmed, estCost)
	if err != nil {
		return nil, err
	}

	if canCacheSnapshot(byID, meta.IsDemo) {
		scope := security.DefaultLivePermissionScope()
		if meta.IsDemo {
			scope = security.DemoPermissionScope()
		} else {
			scope.Cache = true
		}
		_ = c.db.SaveReport(searchID, snap.SnapshotHash, synthRes.Report, scope, storage.DefaultReportTTL, now)
	}

	rep := synthRes.Report
	c.mu.Lock()
	if c.state.LastSearchID != nil && *c.state.LastSearchID == searchID {
		c.state.Report = &rep
		c.state.StatusMessage = "Re-synthesized via Groq"
	}
	c.mu.Unlock()
	return &rep, nil
}

// SaveSetup persists the user's one-run setup selection (local AI or cloud Groq with
// key stored separately in groq.key, never in config.toml). Demo mode updates memory only.
func (c *fusionController) SaveSetup(ctx context.Context, backend model.InferenceBackend, groqKey string) error {
	_ = ctx
	if !backend.Valid() {
		return fmt.Errorf("invalid inference backend %q (expected local or groq)", backend)
	}

	c.mu.RLock()
	cfg := c.cfg
	demo := c.demo
	cfgPath := c.cfgPath
	keyPath := c.groqKeyPath
	c.mu.RUnlock()

	previousBackend, previousGroq := cfg.Inference.Backend, cfg.Inference.GroqEnabled
	trimmedKey := strings.TrimSpace(groqKey)
	switch backend {
	case model.InferenceGroq:
		if trimmedKey != "" {
			if !demo {
				if err := config.SaveGroqKey(keyPath, trimmedKey); err != nil {
					return err
				}
			}
			cfg.SetGroqAPIKey(trimmedKey)
		}
		if strings.TrimSpace(cfg.GroqAPIKey()) == "" {
			return errors.New("groq api key is required for cloud inference")
		}
		cfg.Inference.Backend = model.InferenceGroq
		cfg.Inference.GroqEnabled = true
	case model.InferenceLocal:
		cfg.Inference.Backend = model.InferenceLocal
		cfg.Inference.GroqEnabled = false
	}

	changed := !cfg.SetupCompleted || cfg.Inference.Backend != previousBackend || cfg.Inference.GroqEnabled != previousGroq
	cfg.SetupCompleted = true
	if !demo && changed {
		if err := config.Save(cfgPath, cfg); err != nil {
			return err
		}
	}

	hasGroqKey := strings.TrimSpace(cfg.GroqAPIKey()) != ""
	estCost := model.ZeroUSD
	costState := model.CostZeroLocal
	if cfg.Inference.Backend == model.InferenceGroq && hasGroqKey && !demo {
		estCost = research.EstimateGroqCost(cfg.Inference.InputTokenBudget, cfg.Inference.MaxCompletionTokens, true)
		costState = model.CostEstimated
	}
	newPolicy := policyForConfig(cfg, demo)

	c.mu.Lock()
	c.cfg = cfg
	c.policy = newPolicy
	c.state.NeedsSetup = false
	c.state.InferenceBackend = cfg.Inference.Backend
	c.state.GroqEnabled = cfg.Inference.GroqEnabled
	c.state.HasGroqKey = hasGroqKey
	c.state.EstimatedCost = estCost
	c.state.CostState = costState
	if cfg.Inference.Backend == model.InferenceGroq {
		c.state.StatusMessage = "Using cloud (groq)"
	} else {
		c.state.StatusMessage = "Using local ai"
	}
	c.state.ErrorMessage = ""
	c.mu.Unlock()
	return nil
}

// SaveBrowserlessKey stores the optional credential separately from TOML.
// An empty key skips this step without deleting a previously saved key.
func (c *fusionController) SaveBrowserlessKey(ctx context.Context, key string, usePythonKey bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg := c.cfg
	key = strings.TrimSpace(key)
	if usePythonKey {
		key = config.PythonBrowserlessKey()
		if key == "" {
			return errors.New("saved Python key unavailable")
		}
	}
	if key != "" {
		if strings.ContainsAny(key, " \r\t\n?&#") || len(key) > 512 {
			return errors.New("paste just the Browserless token")
		}
		if !c.demo {
			if err := config.SaveBrowserlessKey(c.browserlessKeyPath, key); err != nil {
				return err
			}
		}
		cfg.SetBrowserlessAPIKey(key)
	}
	if !cfg.BrowserlessPrompted && !c.demo {
		cfg.BrowserlessPrompted = true
		if err := config.Save(c.cfgPath, cfg); err != nil {
			return err
		}
	}
	c.cfg = cfg
	c.state.NeedsBrowserlessPrompt = false
	c.state.HasBrowserlessKey = cfg.BrowserlessAPIKey() != ""
	c.state.ErrorMessage = ""
	return nil
}

// SaveMonidKey saves (or skips when apiKey is empty) the optional Monid API key.
// The key is stored atomically in ~/.fusion/monid.key (never in config.toml).
// Demo mode updates in-memory state only.
func (c *fusionController) SaveMonidKey(ctx context.Context, apiKey string) error {
	_ = ctx
	c.mu.RLock()
	cfg := c.cfg
	demo := c.demo
	cfgPath := c.cfgPath
	keyPath := c.monidKeyPath
	c.mu.RUnlock()

	if strings.TrimSpace(keyPath) == "" {
		keyPath = config.DefaultMonidKeyPath()
	}

	trimmed := strings.TrimSpace(apiKey)
	if trimmed != "" {
		if !demo {
			if err := config.SaveMonidKey(keyPath, trimmed); err != nil {
				return err
			}
		}
		cfg.SetMonidAPIKey(trimmed)
	}

	cfg.MonidPrompted = true
	if !demo {
		if err := config.Save(cfgPath, cfg); err != nil {
			return err
		}
	}

	hasKey := strings.TrimSpace(cfg.MonidAPIKey()) != ""
	c.mu.Lock()
	c.cfg = cfg
	c.state.HasMonidKey = hasKey
	c.state.NeedsMonidPrompt = false
	if trimmed != "" {
		c.state.StatusMessage = "monid ready"
	} else {
		c.state.StatusMessage = "using configured social sources"
	}
	c.state.ErrorMessage = ""
	c.mu.Unlock()
	return nil
}

// SetMode updates the active search mode (quick or deep).
func (c *fusionController) SetMode(mode model.Mode) {
	if !mode.Valid() {
		return
	}
	c.mu.Lock()
	c.cfg.Search.Mode = mode
	c.state.Mode = mode
	c.mu.Unlock()
}

// SetGeo updates the active 2-letter region code.
func (c *fusionController) SetGeo(geo string) {
	g := strings.ToUpper(strings.TrimSpace(geo))
	if len(g) != 2 {
		return
	}
	c.mu.Lock()
	c.cfg.Search.Geo = g
	c.state.Geo = g
	c.mu.Unlock()
}

// ToggleProvider toggles p in EnabledProviders, refusing to remove the last active provider.
func (c *fusionController) ToggleProvider(p model.Provider) {
	if !p.Valid() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state.UnavailableProviders[p] != "" {
		return
	}
	cur := c.state.EnabledProviders
	for i, existing := range cur {
		if existing == p {
			if len(cur) <= 1 {
				// Keep at least one provider enabled so searches remain usable.
				return
			}
			next := make([]model.Provider, 0, len(cur)-1)
			next = append(next, cur[:i]...)
			next = append(next, cur[i+1:]...)
			c.state.EnabledProviders = next
			return
		}
	}
	c.state.EnabledProviders = append(append([]model.Provider(nil), cur...), p)
}

// startBootstrap runs local backend startup in the background without blocking TUI launch.
func (c *fusionController) startBootstrap(ctx context.Context) {
	if c.demo {
		return
	}
	go func() {
		bCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()

		c.mu.RLock()
		cfg := c.cfg
		fn := c.bootstrapFn
		client := c.httpClient
		c.mu.RUnlock()

		var rep BootstrapReport
		if fn != nil {
			rep = fn(bCtx, cfg)
		} else {
			// Don't delay startup or modify the active Python environment.
			// Optional dependency upgrades are available via fusion update.
			rep = EnsureBackend(bCtx, cfg, client, execBootstrapRunner{})
		}
		if bCtx.Err() != nil {
			return
		}

		pCtx, cancelProbe := context.WithTimeout(bCtx, 1500*time.Millisecond)
		online := c.probeLocal(pCtx)
		cancelProbe()

		c.mu.Lock()
		c.state.LocalOnline = online
		if c.state.StatusMessage == "" {
			switch {
			case rep.SearXNGStarted && rep.SearXNGReady:
				c.state.StatusMessage = "local searxng started"
			case rep.SearXNGReady:
				c.state.StatusMessage = "searxng ready"
			case rep.FallbackNote != "":
				c.state.StatusMessage = rep.FallbackNote
			}
		}
		c.mu.Unlock()
	}()
}
