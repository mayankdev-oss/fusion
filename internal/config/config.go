// Package config defines the v0.3 TOML configuration model, defaults,
// environment overrides, validation, and secret-safe persistence for fusion.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/mayankdev-oss/fusion/internal/model"
)

const (
	SocialBackendHNLinks  = "hn_links"
	RedditBackendReddrix  = "reddrix"
	RedditBackendOAuth    = "oauth"
	RedditBackendMonid    = "monid"
	RedditStealthAdaptive = "adaptive"
	RedditStealthFalse    = "false"
	RedditStealthTrue     = "true"

	XBackendFxTwitter = "fxtwitter"
	XBackendNitter    = "nitter"
	XBackendMonid     = "monid"

	DefaultMonidBaseURL = "https://api.monid.ai"

	TrendsModeTrendspyg    = "trendspyg"
	TrendsModeTrendzeistMP = "trendzeist-mcp"
)

// Config mirrors the v0.3 TRD §10 TOML configuration layout plus explicit
// permissions, demo mode, and DB path fields. Secrets such as GROQ_API_KEY
// are held in an unexported field and are never serialized to TOML or JSON.
type Config struct {
	Search         SearchConfig                             `toml:"search" json:"search"`
	Modes          ModesConfig                              `toml:"modes" json:"modes"`
	Adapters       AdaptersConfig                           `toml:"adapters" json:"adapters"`
	Inference      InferenceConfig                          `toml:"inference" json:"inference"`
	Trends         TrendsConfig                             `toml:"trends" json:"trends"`
	Health         HealthConfig                             `toml:"health" json:"health"`
	Budget         BudgetConfig                             `toml:"budget" json:"budget"`
	Permissions    map[model.Provider]model.PermissionScope `toml:"permissions,omitempty" json:"permissions,omitempty"`
	Demo           bool                                     `toml:"demo" json:"demo"`
	DBPath         string                                   `toml:"db_path" json:"db_path"`
	SetupCompleted bool                                     `toml:"setup_completed" json:"setup_completed"`
	MonidPrompted  bool                                     `toml:"monid_prompted" json:"monid_prompted"`

	BrowserlessPrompted bool `toml:"browserless_prompted" json:"browserless_prompted"`
	browserlessAPIKey   string
	groqAPIKey          string
	monidAPIKey         string
}

// DefaultDir returns the default fusion user configuration directory (~/.fusion),
// falling back to ".fusion" if the user home directory cannot be determined.
func DefaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ".fusion"
	}
	return filepath.Join(home, ".fusion")
}

// DefaultConfigPath returns the default TOML config path (~/.fusion/config.toml).
func DefaultConfigPath() string {
	return filepath.Join(DefaultDir(), "config.toml")
}

// DefaultGroqKeyPath returns the default local Groq API key path (~/.fusion/groq.key).
func DefaultGroqKeyPath() string {
	return filepath.Join(DefaultDir(), "groq.key")
}

// Browserless is independent of both the synthesis key and the social gateway.
func DefaultBrowserlessKeyPath() string           { return filepath.Join(DefaultDir(), "browserless.key") }
func (c Config) BrowserlessAPIKey() string        { return c.browserlessAPIKey }
func (c *Config) SetBrowserlessAPIKey(key string) { c.browserlessAPIKey = strings.TrimSpace(key) }
func SaveBrowserlessKey(path, key string) error   { return saveSecretFile(path, key, "browserless") }

// PythonBrowserlessKey is for explicit import only. Never activate another
// application's credentials just because the package is installed.
func PythonBrowserlessKey() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, ".google-ai-mode-py", "config.json"))
	if err != nil {
		return ""
	}
	var saved struct {
		Key string `json:"browserless_api_key"`
	}
	if json.Unmarshal(raw, &saved) != nil {
		return ""
	}
	return strings.TrimSpace(saved.Key)
}

// DefaultMonidKeyPath returns the default local Monid API key path (~/.fusion/monid.key).
func DefaultMonidKeyPath() string {
	return filepath.Join(DefaultDir(), "monid.key")
}

// LoadMonidKey reads and trims a Monid API key from path.
// If the file does not exist, it returns ("", nil).
func LoadMonidKey(path string) (string, error) {
	return loadSecretFile(path)
}

// SaveMonidKey writes a trimmed Monid API key to path atomically with 0600 permissions
// inside a 0700 parent directory. It refuses empty keys.
func SaveMonidKey(path, key string) error {
	return saveSecretFile(path, key, "monid")
}

func loadSecretFile(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func saveSecretFile(path, key, label string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("%s key path must not be empty", label)
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return fmt.Errorf("%s api key must not be empty", label)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s key directory %q: %w", label, dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".fusion-key-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp %s key file: %w", label, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.WriteString(trimmed + "\n"); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp %s key file: %w", label, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		// Best effort on platforms that ignore POSIX mode bits (e.g. Windows).
		_ = err
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp %s key file: %w", label, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace %s key file %q: %w", label, path, err)
	}
	cleanup = false
	return nil
}

// LoadGroqKey reads and trims a Groq API key from path.
// If the file does not exist, it returns ("", nil).
func LoadGroqKey(path string) (string, error) {
	return loadSecretFile(path)
}

// SaveGroqKey writes a trimmed Groq API key to path atomically with 0600 permissions
// inside a 0700 parent directory. It refuses empty keys.
func SaveGroqKey(path, key string) error {
	return saveSecretFile(path, key, "groq")
}

// SearchConfig configures default query parameters ([search]).
type SearchConfig struct {
	Mode      model.Mode      `toml:"mode" json:"mode"`
	TimeRange model.TimeRange `toml:"time_range" json:"time_range"`
	Geo       string          `toml:"geo" json:"geo"`
	Locale    string          `toml:"locale" json:"locale"`
}

// ModesConfig holds Quick and Deep preset caps ([modes.quick], [modes.deep]).
type ModesConfig struct {
	Quick QuickModeConfig `toml:"quick" json:"quick"`
	Deep  DeepModeConfig  `toml:"deep" json:"deep"`
}

// QuickModeConfig mirrors [modes.quick] in TRD §10.
type QuickModeConfig struct {
	RedditPosts           int `toml:"reddit_posts" json:"reddit_posts"`
	RedditCommentsPerPost int `toml:"reddit_comments_per_post" json:"reddit_comments_per_post"`
	RedditThreadDepth     int `toml:"reddit_thread_depth" json:"reddit_thread_depth"`
	XItems                int `toml:"x_items" json:"x_items"`
	SearXNGResults        int `toml:"searxng_results" json:"searxng_results"`
	MaxEvidenceGroups     int `toml:"max_evidence_groups" json:"max_evidence_groups"`
	DeadlineSeconds       int `toml:"deadline_seconds" json:"deadline_seconds"`
}

// DeepModeConfig mirrors [modes.deep] in TRD §10.
type DeepModeConfig struct {
	RedditPosts                   int `toml:"reddit_posts" json:"reddit_posts"`
	RedditEnrichmentPosts         int `toml:"reddit_enrichment_posts" json:"reddit_enrichment_posts"`
	RedditCommentsPerSelectedPost int `toml:"reddit_comments_per_selected_post" json:"reddit_comments_per_selected_post"`
	RedditThreadDepth             int `toml:"reddit_thread_depth" json:"reddit_thread_depth"`
	XInitialItems                 int `toml:"x_initial_items" json:"x_initial_items"`
	XConversationItems            int `toml:"x_conversation_items" json:"x_conversation_items"`
	XMaxConversations             int `toml:"x_max_conversations" json:"x_max_conversations"`
	SearXNGResults                int `toml:"searxng_results" json:"searxng_results"`
	MaxEvidenceGroups             int `toml:"max_evidence_groups" json:"max_evidence_groups"`
	DeadlineSeconds               int `toml:"deadline_seconds" json:"deadline_seconds"`
}

// AdaptersConfig mirrors [adapters] in TRD §10.
type AdaptersConfig struct {
	SearXNGURL            string   `toml:"searxng_url" json:"searxng_url"`
	SearXNGEngines        []string `toml:"searxng_engines" json:"searxng_engines"`
	DisableWebFallback    bool     `toml:"disable_web_fallback" json:"disable_web_fallback"`
	RedditBackend         string   `toml:"reddit_backend" json:"reddit_backend"`
	RedditStealth         string   `toml:"reddit_stealth" json:"reddit_stealth"`
	XBackend              string   `toml:"x_backend" json:"x_backend"`
	XBrowserFallback      bool     `toml:"x_browser_fallback" json:"x_browser_fallback"`
	XNitterURL            string   `toml:"x_nitter_url" json:"x_nitter_url"`
	TrendsMode            string   `toml:"trends_mode" json:"trends_mode"`
	TrendsExploreFallback bool     `toml:"trends_explore_fallback" json:"trends_explore_fallback"`
	MonidBaseURL          string   `toml:"monid_base_url" json:"monid_base_url"`
	MonidPaidFallback     bool     `toml:"monid_paid_fallback" json:"monid_paid_fallback"`
}

// InferenceConfig mirrors [inference] in TRD §10.
type InferenceConfig struct {
	Backend             model.InferenceBackend `toml:"backend" json:"backend"`
	LocalRuntime        model.LocalRuntime     `toml:"local_runtime" json:"local_runtime"`
	OllamaURL           string                 `toml:"ollama_url" json:"ollama_url"`
	LocalModel          string                 `toml:"local_model" json:"local_model"`
	InputTokenBudget    int                    `toml:"input_token_budget" json:"input_token_budget"`
	MaxCompletionTokens int                    `toml:"max_completion_tokens" json:"max_completion_tokens"`
	GroqModel           string                 `toml:"groq_model" json:"groq_model"`
	GroqEnabled         bool                   `toml:"groq_enabled" json:"groq_enabled"`
}

// TrendsConfig mirrors [trends] in TRD §10.
type TrendsConfig struct {
	DashboardEnabled   bool `toml:"dashboard_enabled" json:"dashboard_enabled"`
	TopicReportEnabled bool `toml:"topic_report_enabled" json:"topic_report_enabled"`
	RefreshMinutes     int  `toml:"refresh_minutes" json:"refresh_minutes"`
	TrendingMaxItems   int  `toml:"trending_max_items" json:"trending_max_items"`
	TrendingHours      int  `toml:"trending_hours" json:"trending_hours"`
	MaxKeywordTerms    int  `toml:"max_keyword_terms" json:"max_keyword_terms"`
	MaxKeywordRegions  int  `toml:"max_keyword_regions" json:"max_keyword_regions"`
}

// HealthConfig mirrors [health] in TRD §10.
type HealthConfig struct {
	SmokeTestIntervalHours int `toml:"smoke_test_interval_hours" json:"smoke_test_interval_hours"`
	FailureAlertThreshold  int `toml:"failure_alert_threshold" json:"failure_alert_threshold"`
	CircuitCooldownMinutes int `toml:"circuit_cooldown_minutes" json:"circuit_cooldown_minutes"`
}

// BudgetConfig mirrors [budget] in TRD §10.
// DailySoftLimitUSD applies only to optional Groq usage; local-only baseline is $0.00.
type BudgetConfig struct {
	DailySoftLimitUSD string `toml:"daily_soft_limit_usd" json:"daily_soft_limit_usd"`
}

// UnmarshalTOML accepts both string ("0.50") and numeric (0.50) TOML values for daily_soft_limit_usd.
func (b *BudgetConfig) UnmarshalTOML(data any) error {
	m, ok := data.(map[string]any)
	if !ok {
		return fmt.Errorf("budget section must be a TOML table, got %T", data)
	}
	raw, exists := m["daily_soft_limit_usd"]
	if !exists {
		return nil
	}
	switch v := raw.(type) {
	case string:
		b.DailySoftLimitUSD = v
	case float64:
		b.DailySoftLimitUSD = strconv.FormatFloat(v, 'f', -1, 64)
	case int64:
		b.DailySoftLimitUSD = strconv.FormatInt(v, 10)
	default:
		return fmt.Errorf("budget.daily_soft_limit_usd must be a decimal string or number, got %T", raw)
	}
	return nil
}

// DailySoftLimit parses DailySoftLimitUSD into exact MicroUSD.
func (b BudgetConfig) DailySoftLimit() (model.MicroUSD, error) {
	return model.ParseMicroUSD(b.DailySoftLimitUSD)
}

// GroqAPIKey returns the runtime GROQ_API_KEY secret (loaded from environment or SetGroqAPIKey).
// It is never serialized to TOML, JSON, or logs.
func (c Config) GroqAPIKey() string {
	return c.groqAPIKey
}

// SetGroqAPIKey sets the runtime GROQ_API_KEY secret in memory only.
func (c *Config) SetGroqAPIKey(key string) {
	c.groqAPIKey = strings.TrimSpace(key)
}

// MonidAPIKey returns the runtime MONID_API_KEY secret (loaded from environment,
// ~/.fusion/monid.key, or SetMonidAPIKey). It is never serialized to TOML, JSON, or logs.
func (c Config) MonidAPIKey() string {
	return c.monidAPIKey
}

// SetMonidAPIKey sets the runtime MONID_API_KEY secret in memory only.
func (c *Config) SetMonidAPIKey(key string) {
	c.monidAPIKey = strings.TrimSpace(key)
}

// Default returns the v0.3 local-first default configuration (TRD §10).
func Default() Config {
	return Config{
		Search: SearchConfig{
			Mode:      model.ModeQuick,
			TimeRange: model.TimeRangeMonth,
			Geo:       "IN",
			Locale:    "en-IN",
		},
		Modes: ModesConfig{
			Quick: QuickModeConfig{
				RedditPosts:           10,
				RedditCommentsPerPost: 2,
				RedditThreadDepth:     2,
				XItems:                25,
				SearXNGResults:        20,
				MaxEvidenceGroups:     18,
				DeadlineSeconds:       65,
			},
			Deep: DeepModeConfig{
				RedditPosts:                   25,
				RedditEnrichmentPosts:         5,
				RedditCommentsPerSelectedPost: 10,
				RedditThreadDepth:             3,
				XInitialItems:                 35,
				XConversationItems:            15,
				XMaxConversations:             2,
				SearXNGResults:                20,
				MaxEvidenceGroups:             24,
				DeadlineSeconds:               110,
			},
		},
		Adapters: AdaptersConfig{
			SearXNGURL:            "http://127.0.0.1:8888",
			SearXNGEngines:        []string{"google", "bing", "duckduckgo"},
			RedditBackend:         RedditBackendReddrix,
			RedditStealth:         RedditStealthAdaptive,
			XBackend:              XBackendFxTwitter,
			XBrowserFallback:      false,
			XNitterURL:            "",
			TrendsMode:            TrendsModeTrendspyg,
			TrendsExploreFallback: true,
			MonidBaseURL:          DefaultMonidBaseURL,
			MonidPaidFallback:     true,
		},
		Inference: InferenceConfig{
			Backend:             model.InferenceLocal,
			LocalRuntime:        model.RuntimeLlamaCpp,
			OllamaURL:           "http://127.0.0.1:11434",
			LocalModel:          "gemma3:4b",
			InputTokenBudget:    8000,
			MaxCompletionTokens: 1500,
			GroqModel:           "openai/gpt-oss-20b",
			GroqEnabled:         false,
		},
		Trends: TrendsConfig{
			DashboardEnabled:   true,
			TopicReportEnabled: true,
			RefreshMinutes:     60,
			TrendingMaxItems:   10,
			TrendingHours:      24,
			MaxKeywordTerms:    1,
			MaxKeywordRegions:  1,
		},
		Health: HealthConfig{
			SmokeTestIntervalHours: 24,
			FailureAlertThreshold:  3,
			CircuitCooldownMinutes: 30,
		},
		Budget: BudgetConfig{
			DailySoftLimitUSD: "0.50",
		},
		DBPath: "fusion.db",
	}
}

// ModeLimits builds a model.ModeLimits from the configured preset for mode.
func (c Config) ModeLimits(mode model.Mode) model.ModeLimits {
	if mode == model.ModeDeep {
		d := c.Modes.Deep
		return model.ModeLimits{
			RedditDistinctPosts:   d.RedditPosts,
			RedditComments:        d.RedditEnrichmentPosts * d.RedditCommentsPerSelectedPost,
			RedditCommentsPerPost: d.RedditCommentsPerSelectedPost,
			RedditEnrichmentPosts: d.RedditEnrichmentPosts,
			RedditReplyDepth:      d.RedditThreadDepth,
			XItems:                d.XInitialItems + d.XConversationItems,
			XInitialItems:         d.XInitialItems,
			XConversationItems:    d.XConversationItems,
			XConversations:        d.XMaxConversations,
			SearXNGResults:        d.SearXNGResults,
			KeywordTerms:          c.Trends.MaxKeywordTerms,
			KeywordRegions:        c.Trends.MaxKeywordRegions,
			MaxEvidenceGroups:     d.MaxEvidenceGroups,
			DeadlineSeconds:       d.DeadlineSeconds,
			InputTokenBudget:      c.Inference.InputTokenBudget,
			MaxCompletionTokens:   c.Inference.MaxCompletionTokens,
		}
	}
	q := c.Modes.Quick
	return model.ModeLimits{
		RedditDistinctPosts:   q.RedditPosts,
		RedditComments:        q.RedditPosts * q.RedditCommentsPerPost,
		RedditCommentsPerPost: q.RedditCommentsPerPost,
		RedditEnrichmentPosts: 0,
		RedditReplyDepth:      q.RedditThreadDepth,
		XItems:                q.XItems,
		XInitialItems:         q.XItems,
		XConversationItems:    0,
		XConversations:        0,
		SearXNGResults:        q.SearXNGResults,
		KeywordTerms:          c.Trends.MaxKeywordTerms,
		KeywordRegions:        c.Trends.MaxKeywordRegions,
		MaxEvidenceGroups:     q.MaxEvidenceGroups,
		DeadlineSeconds:       q.DeadlineSeconds,
		InputTokenBudget:      c.Inference.InputTokenBudget,
		MaxCompletionTokens:   c.Inference.MaxCompletionTokens,
	}
}

// Load starts from Default(), overlays the TOML file at path if it exists,
// applies supported environment variable overrides, and validates the result.
// A missing config file is not an error.
func Load(path string) (Config, error) {
	cfg := Default()

	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return Config{}, fmt.Errorf("read config %q: %w", path, err)
			}
		} else {
			if _, err := toml.Decode(string(raw), &cfg); err != nil {
				return Config{}, fmt.Errorf("parse config %q: %w", path, err)
			}
		}
	}

	applyEnvOverrides(&cfg)
	if value, ok := os.LookupEnv("BROWSERLESS_API_KEY"); ok {
		cfg.SetBrowserlessAPIKey(value)
	} else if value, err := loadSecretFile(DefaultBrowserlessKeyPath()); err == nil {
		cfg.SetBrowserlessAPIKey(value)
	}
	if _, envSet := os.LookupEnv("GROQ_API_KEY"); !envSet {
		if key, err := LoadGroqKey(DefaultGroqKeyPath()); err == nil && key != "" {
			cfg.SetGroqAPIKey(key)
		}
	}
	if _, envSet := os.LookupEnv("MONID_API_KEY"); !envSet {
		if key, err := LoadMonidKey(DefaultMonidKeyPath()); err == nil && key != "" {
			cfg.SetMonidAPIKey(key)
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v, ok := os.LookupEnv("SEARXNG_URL"); ok && strings.TrimSpace(v) != "" {
		cfg.Adapters.SearXNGURL = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("OLLAMA_URL"); ok && strings.TrimSpace(v) != "" {
		cfg.Inference.OllamaURL = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("X_NITTER_URL"); ok {
		cfg.Adapters.XNitterURL = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("FUSION_DB_PATH"); ok && strings.TrimSpace(v) != "" {
		cfg.DBPath = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("GROQ_API_KEY"); ok {
		cfg.SetGroqAPIKey(v)
	}
	if v, ok := os.LookupEnv("MONID_API_KEY"); ok {
		cfg.SetMonidAPIKey(v)
	}
	if v, ok := os.LookupEnv("MONID_BASE_URL"); ok && strings.TrimSpace(v) != "" {
		cfg.Adapters.MonidBaseURL = strings.TrimSpace(v)
	}
}

// Validate checks v0.3 configuration invariants and returns all violations joined.
func (c Config) Validate() error {
	var errs []error

	if !c.Search.Mode.Valid() {
		errs = append(errs, fmt.Errorf("search.mode must be quick or deep, got %q", c.Search.Mode))
	}
	if !c.Search.TimeRange.Valid() {
		errs = append(errs, fmt.Errorf("search.time_range is invalid: %q", c.Search.TimeRange))
	}

	// Quick mode caps (non-negative).
	q := c.Modes.Quick
	checkNonNeg(&errs, "modes.quick.reddit_posts", q.RedditPosts)
	checkNonNeg(&errs, "modes.quick.reddit_comments_per_post", q.RedditCommentsPerPost)
	checkNonNeg(&errs, "modes.quick.reddit_thread_depth", q.RedditThreadDepth)
	checkNonNeg(&errs, "modes.quick.x_items", q.XItems)
	checkNonNeg(&errs, "modes.quick.searxng_results", q.SearXNGResults)
	checkNonNeg(&errs, "modes.quick.max_evidence_groups", q.MaxEvidenceGroups)
	checkNonNeg(&errs, "modes.quick.deadline_seconds", q.DeadlineSeconds)

	// Deep mode caps (non-negative).
	d := c.Modes.Deep
	checkNonNeg(&errs, "modes.deep.reddit_posts", d.RedditPosts)
	checkNonNeg(&errs, "modes.deep.reddit_enrichment_posts", d.RedditEnrichmentPosts)
	checkNonNeg(&errs, "modes.deep.reddit_comments_per_selected_post", d.RedditCommentsPerSelectedPost)
	checkNonNeg(&errs, "modes.deep.reddit_thread_depth", d.RedditThreadDepth)
	checkNonNeg(&errs, "modes.deep.x_initial_items", d.XInitialItems)
	checkNonNeg(&errs, "modes.deep.x_conversation_items", d.XConversationItems)
	checkNonNeg(&errs, "modes.deep.x_max_conversations", d.XMaxConversations)
	checkNonNeg(&errs, "modes.deep.searxng_results", d.SearXNGResults)
	checkNonNeg(&errs, "modes.deep.max_evidence_groups", d.MaxEvidenceGroups)
	checkNonNeg(&errs, "modes.deep.deadline_seconds", d.DeadlineSeconds)

	// Adapter settings.
	if err := validateHTTPURLField(c.Adapters.SearXNGURL); err != nil {
		errs = append(errs, fmt.Errorf("adapters.searxng_url: %w", err))
	}
	switch c.Adapters.RedditBackend {
	case "", RedditBackendReddrix, RedditBackendOAuth, SocialBackendHNLinks, RedditBackendMonid:
	default:
		errs = append(errs, fmt.Errorf("adapters.reddit_backend must be reddrix, oauth, monid or hn_links"))
	}
	switch c.Adapters.RedditStealth {
	case RedditStealthAdaptive, RedditStealthFalse, RedditStealthTrue:
	default:
		errs = append(errs, fmt.Errorf("adapters.reddit_stealth must be adaptive, false, or true, got %q", c.Adapters.RedditStealth))
	}
	switch c.Adapters.XBackend {
	case XBackendFxTwitter, XBackendNitter, SocialBackendHNLinks, XBackendMonid:
	default:
		errs = append(errs, fmt.Errorf("adapters.x_backend must be fxtwitter, nitter, monid or hn_links, got %q", c.Adapters.XBackend))
	}
	if strings.TrimSpace(c.Adapters.MonidBaseURL) != "" {
		if err := validateHTTPURLField(c.Adapters.MonidBaseURL); err != nil {
			errs = append(errs, fmt.Errorf("adapters.monid_base_url: %w", err))
		}
	}
	if c.Adapters.XBackend == XBackendNitter && strings.TrimSpace(c.Adapters.XNitterURL) == "" {
		errs = append(errs, errors.New("adapters.x_nitter_url is required when adapters.x_backend is \"nitter\""))
	}
	if strings.TrimSpace(c.Adapters.XNitterURL) != "" {
		if err := validateHTTPURLField(c.Adapters.XNitterURL); err != nil {
			errs = append(errs, fmt.Errorf("adapters.x_nitter_url: %w", err))
		}
	}
	switch c.Adapters.TrendsMode {
	case TrendsModeTrendspyg, TrendsModeTrendzeistMP:
	default:
		errs = append(errs, fmt.Errorf("adapters.trends_mode must be trendspyg or trendzeist-mcp, got %q", c.Adapters.TrendsMode))
	}

	// Inference settings.
	if !c.Inference.Backend.Valid() {
		errs = append(errs, fmt.Errorf("inference.backend must be local or groq, got %q", c.Inference.Backend))
	}
	if !c.Inference.LocalRuntime.Valid() {
		errs = append(errs, fmt.Errorf("inference.local_runtime must be llama_cpp or ollama, got %q", c.Inference.LocalRuntime))
	}
	if err := validateHTTPURLField(c.Inference.OllamaURL); err != nil {
		errs = append(errs, fmt.Errorf("inference.ollama_url: %w", err))
	}
	if c.Inference.InputTokenBudget <= 0 {
		errs = append(errs, fmt.Errorf("inference.input_token_budget must be > 0, got %d", c.Inference.InputTokenBudget))
	}
	if c.Inference.MaxCompletionTokens <= 0 {
		errs = append(errs, fmt.Errorf("inference.max_completion_tokens must be > 0, got %d", c.Inference.MaxCompletionTokens))
	}
	// Groq key/enablement are required only when Groq is explicitly selected as the active backend.
	if c.Inference.Backend == model.InferenceGroq {
		if !c.Inference.GroqEnabled {
			errs = append(errs, errors.New("inference.groq_enabled must be true when inference.backend is \"groq\""))
		}
		if strings.TrimSpace(c.groqAPIKey) == "" {
			errs = append(errs, errors.New("GROQ_API_KEY is required when inference.backend is \"groq\""))
		}
	}

	// Trends caps.
	checkNonNeg(&errs, "trends.refresh_minutes", c.Trends.RefreshMinutes)
	checkNonNeg(&errs, "trends.trending_max_items", c.Trends.TrendingMaxItems)
	checkNonNeg(&errs, "trends.trending_hours", c.Trends.TrendingHours)
	checkNonNeg(&errs, "trends.max_keyword_terms", c.Trends.MaxKeywordTerms)
	checkNonNeg(&errs, "trends.max_keyword_regions", c.Trends.MaxKeywordRegions)

	// Health / circuit breaker settings.
	if c.Health.SmokeTestIntervalHours < 1 {
		errs = append(errs, fmt.Errorf("health.smoke_test_interval_hours must be >= 1, got %d", c.Health.SmokeTestIntervalHours))
	}
	if c.Health.FailureAlertThreshold < 1 {
		errs = append(errs, fmt.Errorf("health.failure_alert_threshold must be >= 1, got %d", c.Health.FailureAlertThreshold))
	}
	if c.Health.CircuitCooldownMinutes < 1 {
		errs = append(errs, fmt.Errorf("health.circuit_cooldown_minutes must be >= 1, got %d", c.Health.CircuitCooldownMinutes))
	}

	// Budget limit.
	limit, err := c.Budget.DailySoftLimit()
	if err != nil {
		errs = append(errs, fmt.Errorf("budget.daily_soft_limit_usd: %w", err))
	} else if limit.IsNegative() {
		errs = append(errs, fmt.Errorf("budget.daily_soft_limit_usd must not be negative, got %s", limit.DecimalString()))
	}

	// Validate permission map keys if present.
	for p := range c.Permissions {
		if !p.Valid() {
			errs = append(errs, fmt.Errorf("permissions contains unknown provider %q", p))
		}
	}

	return errors.Join(errs...)
}

// Warnings returns non-fatal configuration advisories for doctor/UI banners.
func (c Config) Warnings() []string {
	var warnings []string
	if c.Inference.GroqEnabled && strings.TrimSpace(c.groqAPIKey) == "" {
		warnings = append(warnings, "inference.groq_enabled is true but GROQ_API_KEY is not set; Groq re-synthesis will be unavailable")
	}
	if c.Adapters.XBrowserFallback {
		warnings = append(warnings, "adapters.x_browser_fallback is enabled; browser automation increases resource usage (BR-6)")
	}
	xScope, configured := c.Permissions[model.ProviderX]
	if (!configured || xScope.Collect) && c.Adapters.XBackend == XBackendFxTwitter && strings.TrimSpace(c.Adapters.XNitterURL) == "" && strings.TrimSpace(c.monidAPIKey) == "" {
		warnings = append(warnings, "X search/thread expansion requires self-hosted Nitter; fxtwitter supports single-tweet/profile only (BR-7)")
	}
	if (c.Adapters.RedditBackend == RedditBackendMonid || c.Adapters.XBackend == XBackendMonid) && strings.TrimSpace(c.monidAPIKey) == "" {
		warnings = append(warnings, "Monid backend selected but MONID_API_KEY is not set; save it to ~/.fusion/monid.key or set MONID_API_KEY")
	}
	return warnings
}

func checkNonNeg(errs *[]error, field string, v int) {
	if v < 0 {
		*errs = append(*errs, fmt.Errorf("%s must be >= 0, got %d", field, v))
	}
}

func validateHTTPURLField(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return errors.New("URL must not be empty")
	}
	u, err := url.Parse(s)
	if err != nil {
		return err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("URL must include a non-empty host")
	}
	return nil
}

// Save writes cfg as TOML to path atomically, creating parent directories if needed.
// Runtime secrets (such as GROQ_API_KEY) are never written.
func Save(path string, cfg Config) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("config path must not be empty")
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("cannot save invalid config: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".fusion-config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	enc := toml.NewEncoder(tmp)
	if err := enc.Encode(cfg); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("encode config TOML: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		// Best effort on platforms that ignore POSIX mode bits (e.g. Windows).
		_ = err
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace config file %q: %w", path, err)
	}
	cleanup = false
	return nil
}

// UsesHNLinks reports whether discovery uses the Hacker News link index.
func (a AdaptersConfig) UsesHNLinks(p model.Provider) bool {
	return (p == model.ProviderReddit && a.RedditBackend == SocialBackendHNLinks) ||
		(p == model.ProviderX && a.XBackend == SocialBackendHNLinks)
}
