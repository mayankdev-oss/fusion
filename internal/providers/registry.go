// Package providers implements the pluggable v0.3 local-first source adapters,
// adapter registry, pinned manifest, and zero-network demo fixtures for fusion.
package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	// Pinned local adapter versions recorded in DefaultManifest (BR-12).
	VersionSearXNG     = "0.3.0-local"
	VersionRedditLocal = "0.3.1-reddit"
	VersionXLocal      = "0.3.0-fxtwitter"
	VersionTrendsLocal = "0.3.0-trendspyg"

	// Default HTTP bounds across local adapters.
	defaultHTTPTimeout  = 15 * time.Second
	defaultMaxBodyBytes = 4 << 20 // 4 MiB
	defaultMaxExcerpt   = 1200    // runes
	defaultUserAgent    = "fusion/0.3 (local-first research engine)"
)

// TypedAdapterError classifies adapter failures so the orchestrator can open
// circuit breakers immediately on blocks and retry only transient errors (BR-4, BR-8).
type TypedAdapterError struct {
	Code      string
	Message   string
	Block     bool
	Retryable bool
	Err       error
}

// Error implements the error interface.
func (e *TypedAdapterError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("[%s] %s", e.Code, e.Message)
	}
	if e.Err != nil {
		return fmt.Sprintf("[%s] %s", e.Code, e.Err.Error())
	}
	return fmt.Sprintf("[%s]", e.Code)
}

// Unwrap exposes the underlying error for errors.Is / errors.As.
func (e *TypedAdapterError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsBlockError reports whether err represents a provider block/anti-bot/rate-limit/init
// condition that should open the circuit breaker immediately without retrying (BR-4, BR-8).
func IsBlockError(err error) bool {
	if err == nil {
		return false
	}
	var te *TypedAdapterError
	if errors.As(err, &te) {
		return te.Block
	}
	return false
}

// IsRetryableError reports whether err represents a transient timeout/5xx/network error
// eligible for bounded retry (BR-8). Block errors are never retryable.
func IsRetryableError(err error) bool {
	if err == nil {
		return false
	}
	var te *TypedAdapterError
	if errors.As(err, &te) {
		return te.Retryable && !te.Block
	}
	return false
}

// CommandRunner executes an external helper binary without shell interpolation.
// Injecting a mock implementation lets unit tests exercise subprocess adapters without Python installed.
type CommandRunner interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecCommandRunner is the default CommandRunner backed by os/exec.CommandContext.
type ExecCommandRunner struct{}

// LookPath resolves file on PATH via exec.LookPath.
func (ExecCommandRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

// Run invokes name with explicit argv (never via a shell) and returns combined stdout
// alongside an error containing sanitized stderr details on non-zero exit.
func (ExecCommandRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			stderr := strings.TrimSpace(security.SanitizeTerminal(string(ee.Stderr)))
			return out, fmt.Errorf("%w: %s", err, truncateRunes(stderr, 400))
		}
		return out, err
	}
	return out, nil
}

// Registry stores pluggable model.Adapter implementations keyed by model.Provider (BR-1).
// Swapping an adapter backend requires only calling Register with the replacement instance.
type Registry struct {
	mu       sync.RWMutex
	adapters map[model.Provider]model.Adapter
}

// NewRegistry returns an empty pluggable adapter Registry.
func NewRegistry() *Registry {
	return &Registry{
		adapters: make(map[model.Provider]model.Adapter),
	}
}

// Register binds adapter to provider, replacing any previously registered adapter.
func (r *Registry) Register(provider model.Provider, adapter model.Adapter) {
	if r == nil || adapter == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adapters[provider] = adapter
}

// Get returns the adapter registered for provider, if present.
func (r *Registry) Get(provider model.Provider) (model.Adapter, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[provider]
	return a, ok
}

// List returns metadata for all registered adapters in deterministic provider order.
func (r *Registry) List() []model.AdapterMeta {
	if r == nil {
		return nil
	}
	providers := r.AvailableProviders()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]model.AdapterMeta, 0, len(providers))
	for _, p := range providers {
		if a, ok := r.adapters[p]; ok {
			out = append(out, a.Meta())
		}
	}
	return out
}

// AvailableProviders returns registered providers sorted lexicographically.
func (r *Registry) AvailableProviders() []model.Provider {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]model.Provider, 0, len(r.adapters))
	for p := range r.adapters {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i] < out[j]
	})
	return out
}

// DefaultManifest returns the pinned v0.3 adapter manifest entries for doctor/version checks (BR-12).
func DefaultManifest() []model.AdapterManifestEntry {
	liveScope := security.DefaultLivePermissionScope()
	return []model.AdapterManifestEntry{
		{
			AdapterSlug:       "searxng",
			Version:           VersionSearXNG,
			AvailabilityClass: model.AvailabilityReliable,
			Permissions:       liveScope,
			Notes:             "Self-hosted SearXNG JSON API; zero cost does not mean unlimited volume due to upstream throttling.",
		},
		{
			AdapterSlug:       "reddit_local",
			Version:           VersionRedditLocal,
			AvailabilityClass: model.AvailabilityBestEffort,
			Permissions:       liveScope,
			Notes:             "Optional reddrix helper or approved Reddit OAuth post search.",
		},
		{
			AdapterSlug:       "x_local",
			Version:           VersionXLocal,
			AvailabilityClass: model.AvailabilityBestEffort,
			Permissions:       liveScope,
			Notes:             "FxTwitter single-tweet fetch is reliable; search/threads require self-hosted Nitter (browser fallback off by default).",
		},
		{
			AdapterSlug:       "trends_local",
			Version:           VersionTrendsLocal,
			AvailabilityClass: model.AvailabilityBestEffort,
			Permissions:       liveScope,
			Notes:             "Trending Now RSS is native pure Go (reliable); query Explore requires optional trendspyg helper (best_effort).",
		},
	}
}

// BuildLiveRegistry constructs a Registry wired to local v0.3 adapters using cfg and client.
func BuildLiveRegistry(cfg config.Config, client *http.Client) *Registry {
	reg := NewRegistry()
	httpClient := ensureHTTPClient(client)
	runner := ExecCommandRunner{}

	web := NewSearXNGAdapter(cfg.Adapters, httpClient)
	web.cacheAllowed = cfg.Permissions[model.ProviderGoogle].Cache
	if cfg.BrowserlessAPIKey() != "" {
		reg.Register(model.ProviderGoogle, &googleAIMode{key: cfg.BrowserlessAPIKey(), scope: security.NewPolicy(cfg.Permissions, false).ScopeFor(model.ProviderGoogle), fallback: web, run: runGoogleAI})
	} else {
		reg.Register(model.ProviderGoogle, web)
	}
	if cfg.Adapters.UsesHNLinks(model.ProviderReddit) {
		reg.Register(model.ProviderReddit, newHNLinks(cfg, model.ProviderReddit, httpClient))
	} else if cfg.Adapters.RedditBackend == config.RedditBackendOAuth {
		reg.Register(model.ProviderReddit, &redditOAuthAdapter{client: httpClient, scope: cfg.Permissions[model.ProviderReddit]})
	} else if cfg.Adapters.RedditBackend == config.RedditBackendMonid || (cfg.Adapters.RedditBackend != config.RedditBackendOAuth && strings.TrimSpace(cfg.MonidAPIKey()) != "") {
		mc := NewMonidClient(cfg.Adapters.MonidBaseURL, cfg.MonidAPIKey(), httpClient)
		reg.Register(model.ProviderReddit, NewMonidRedditAdapter(cfg.Adapters, mc, httpClient))
	} else {
		reg.Register(model.ProviderReddit, NewRedditLocalAdapter(cfg.Adapters, runner))
	}
	if cfg.Adapters.UsesHNLinks(model.ProviderX) {
		reg.Register(model.ProviderX, newHNLinks(cfg, model.ProviderX, httpClient))
	} else if cfg.Adapters.XBackend == config.XBackendMonid || (cfg.Adapters.XBackend != config.XBackendNitter && strings.TrimSpace(cfg.MonidAPIKey()) != "") {
		mc := NewMonidClient(cfg.Adapters.MonidBaseURL, cfg.MonidAPIKey(), httpClient)
		reg.Register(model.ProviderX, NewMonidXAdapter(cfg.Adapters, mc, httpClient))
	} else {
		reg.Register(model.ProviderX, NewXLocalAdapter(cfg.Adapters, httpClient))
	}
	trends := NewTrendsLocalAdapter(cfg.Adapters, httpClient, runner)
	trends.cacheAllowed = cfg.Permissions[model.ProviderTopicTrends].Cache
	reg.Register(model.ProviderTopicTrends, trends)
	return reg
}

// BuildDemoRegistry constructs a zero-network Registry backed by synthetic fixtures (BR-9).
func BuildDemoRegistry() *Registry {
	return BuildDemoRegistryWithScenario(DemoScenarioDefault)
}

func ensureHTTPClient(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = defaultMaxBodyBytes
	}
	lr := io.LimitReader(r, limit+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, &TypedAdapterError{
			Code:      "response_too_large",
			Message:   fmt.Sprintf("response exceeded %d byte limit", limit),
			Retryable: false,
		}
	}
	return data, nil
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}

func strPtr(s string) *string     { return &s }
func intPtr(i int) *int           { return &i }
func floatPtr(f float64) *float64 { return &f }
func timePtr(t time.Time) *time.Time {
	return &t
}
func zeroMicroUSD() *model.MicroUSD {
	z := model.ZeroUSD
	return &z
}
func newSmokeID(slug string, now time.Time) string {
	return fmt.Sprintf("smoke-%s-%d", slug, now.UTC().UnixNano())
}
