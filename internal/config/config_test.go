package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestDefaultValuesAndValidation(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config failed validation: %v", err)
	}

	if cfg.Adapters.RedditStealth != "adaptive" {
		t.Fatalf("reddit_stealth = %q, want adaptive", cfg.Adapters.RedditStealth)
	}
	if cfg.Adapters.XBackend != "fxtwitter" {
		t.Fatalf("x_backend = %q, want fxtwitter", cfg.Adapters.XBackend)
	}
	if cfg.Adapters.XBrowserFallback {
		t.Fatal("x_browser_fallback must default to false")
	}
	if cfg.Inference.GroqEnabled {
		t.Fatal("groq_enabled must default to false")
	}
	if cfg.Inference.Backend != model.InferenceLocal {
		t.Fatalf("backend = %q, want local", cfg.Inference.Backend)
	}
	if cfg.Inference.LocalModel != "gemma3:4b" {
		t.Fatalf("local_model = %q, want gemma3:4b", cfg.Inference.LocalModel)
	}
	if cfg.Budget.DailySoftLimitUSD != "0.50" {
		t.Fatalf("daily_soft_limit_usd = %q, want 0.50", cfg.Budget.DailySoftLimitUSD)
	}
	if cfg.Adapters.SearXNGURL != "http://127.0.0.1:8888" {
		t.Fatalf("searxng_url = %q, want http://127.0.0.1:8888", cfg.Adapters.SearXNGURL)
	}
	if cfg.Inference.OllamaURL != "http://127.0.0.1:11434" {
		t.Fatalf("ollama_url = %q, want http://127.0.0.1:11434", cfg.Inference.OllamaURL)
	}
	if cfg.Health.CircuitCooldownMinutes != 30 || cfg.Health.FailureAlertThreshold != 3 || cfg.Health.SmokeTestIntervalHours != 24 {
		t.Fatalf("unexpected health defaults: %+v", cfg.Health)
	}
	limit, err := cfg.Budget.DailySoftLimit()
	if err != nil || limit != 500_000 {
		t.Fatalf("DailySoftLimit() = %d, err=%v; want 500000", limit, err)
	}

	ql := cfg.ModeLimits(model.ModeQuick)
	dl := cfg.ModeLimits(model.ModeDeep)
	if ql.RedditDistinctPosts != 10 || ql.RedditComments != 20 || dl.RedditDistinctPosts != 25 || dl.RedditComments != 50 {
		t.Fatalf("unexpected ModeLimits: quick=%+v deep=%+v", ql, dl)
	}
}

func TestLoadSaveAndEnvOverridesNoSecretLeak(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	// Missing file falls back to defaults.
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing file failed: %v", err)
	}
	if cfg.Adapters.RedditStealth != "adaptive" {
		t.Fatalf("expected default reddit_stealth, got %q", cfg.Adapters.RedditStealth)
	}

	// Write a TOML file with numeric daily_soft_limit_usd (matching TRD §10 example).
	customTOML := `
[search]
mode = "deep"
geo = "US"

[adapters]
reddit_stealth = "false"
searxng_url = "http://127.0.0.1:9999"

[budget]
daily_soft_limit_usd = 0.75
`
	if err := os.WriteFile(path, []byte(customTOML), 0o600); err != nil {
		t.Fatalf("write custom toml: %v", err)
	}

	secret := "gsk_supersecretkeyvalue123456"
	t.Setenv("SEARXNG_URL", "http://127.0.0.1:7777")
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:22434")
	t.Setenv("X_NITTER_URL", "http://127.0.0.1:8080")
	t.Setenv("FUSION_DB_PATH", "custom.db")
	t.Setenv("GROQ_API_KEY", secret)

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load with overrides failed: %v", err)
	}
	if loaded.Search.Mode != model.ModeDeep || loaded.Search.Geo != "US" {
		t.Fatalf("unexpected search config: %+v", loaded.Search)
	}
	if loaded.Adapters.RedditStealth != "false" {
		t.Fatalf("expected reddit_stealth=false, got %q", loaded.Adapters.RedditStealth)
	}
	if loaded.Adapters.SearXNGURL != "http://127.0.0.1:7777" {
		t.Fatalf("expected SEARXNG_URL override, got %q", loaded.Adapters.SearXNGURL)
	}
	if loaded.Inference.OllamaURL != "http://127.0.0.1:22434" {
		t.Fatalf("expected OLLAMA_URL override, got %q", loaded.Inference.OllamaURL)
	}
	if loaded.Adapters.XNitterURL != "http://127.0.0.1:8080" {
		t.Fatalf("expected X_NITTER_URL override, got %q", loaded.Adapters.XNitterURL)
	}
	if loaded.DBPath != "custom.db" {
		t.Fatalf("expected FUSION_DB_PATH override, got %q", loaded.DBPath)
	}
	if loaded.Budget.DailySoftLimitUSD != "0.75" {
		t.Fatalf("expected numeric TOML budget parsed as 0.75, got %q", loaded.Budget.DailySoftLimitUSD)
	}
	if loaded.GroqAPIKey() != secret {
		t.Fatal("expected GroqAPIKey() to return env override")
	}

	// Verify Save never writes secrets to disk.
	savedPath := filepath.Join(dir, "sub", "saved.toml")
	if err := Save(savedPath, loaded); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	savedBytes, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if strings.Contains(string(savedBytes), secret) || strings.Contains(strings.ToLower(string(savedBytes)), "groq_api_key") {
		t.Fatalf("secret leaked into saved TOML:\n%s", savedBytes)
	}

	// Verify JSON marshaling never includes the secret.
	jsonBytes, err := json.Marshal(loaded)
	if err != nil {
		t.Fatalf("json.Marshal config: %v", err)
	}
	if strings.Contains(string(jsonBytes), secret) {
		t.Fatal("secret leaked into JSON marshaling")
	}
}

func TestValidateInvariants(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"bad mode", func(c *Config) { c.Search.Mode = "fast" }},
		{"bad stealth", func(c *Config) { c.Adapters.RedditStealth = "stealthy" }},
		{"bad x_backend", func(c *Config) { c.Adapters.XBackend = "auto" }},
		{"nitter missing url", func(c *Config) { c.Adapters.XBackend = "nitter"; c.Adapters.XNitterURL = "" }},
		{"bad searxng scheme", func(c *Config) { c.Adapters.SearXNGURL = "file:///etc/passwd" }},
		{"bad ollama url", func(c *Config) { c.Inference.OllamaURL = "javascript:alert(1)" }},
		{"negative cap", func(c *Config) { c.Modes.Quick.RedditPosts = -1 }},
		{"zero token budget", func(c *Config) { c.Inference.InputTokenBudget = 0 }},
		{"zero completion tokens", func(c *Config) { c.Inference.MaxCompletionTokens = 0 }},
		{"negative soft limit", func(c *Config) { c.Budget.DailySoftLimitUSD = "-0.10" }},
		{"bad soft limit", func(c *Config) { c.Budget.DailySoftLimitUSD = "lots" }},
		{"groq backend without enable", func(c *Config) {
			c.Inference.Backend = model.InferenceGroq
			c.Inference.GroqEnabled = false
			c.SetGroqAPIKey("gsk_1234567890")
		}},
		{"groq backend without key", func(c *Config) {
			c.Inference.Backend = model.InferenceGroq
			c.Inference.GroqEnabled = true
			c.SetGroqAPIKey("")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for case %q", tc.name)
			}
		})
	}

	// Groq enabled with local backend and missing key is allowed (warning only).
	cfg := Default()
	cfg.Inference.GroqEnabled = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected local backend with groq_enabled=true and no key to validate, got: %v", err)
	}
	if len(cfg.Warnings()) == 0 {
		t.Fatal("expected advisory warning when groq_enabled=true without GROQ_API_KEY")
	}
}
