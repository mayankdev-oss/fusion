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

func TestSetupCompletedAndGroqKeyFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// Ensure GROQ_API_KEY is unset for file-fallback check.
	if prev, ok := os.LookupEnv("GROQ_API_KEY"); ok {
		if err := os.Unsetenv("GROQ_API_KEY"); err != nil {
			t.Fatalf("unset GROQ_API_KEY: %v", err)
		}
		t.Cleanup(func() { _ = os.Setenv("GROQ_API_KEY", prev) })
	}

	wantDir := filepath.Join(home, ".fusion")
	if got := DefaultDir(); got != wantDir {
		t.Fatalf("DefaultDir() = %q, want %q", got, wantDir)
	}
	cfgPath := DefaultConfigPath()
	keyPath := DefaultGroqKeyPath()
	if cfgPath != filepath.Join(wantDir, "config.toml") {
		t.Fatalf("DefaultConfigPath() = %q", cfgPath)
	}
	if keyPath != filepath.Join(wantDir, "groq.key") {
		t.Fatalf("DefaultGroqKeyPath() = %q", keyPath)
	}

	// Default SetupCompleted is false.
	def := Default()
	if def.SetupCompleted {
		t.Fatal("expected default SetupCompleted to be false")
	}

	// Missing key file returns ("", nil).
	k, err := LoadGroqKey(keyPath)
	if err != nil || k != "" {
		t.Fatalf("LoadGroqKey missing = (%q, %v), want (\"\", nil)", k, err)
	}

	// Empty key and empty path rejected.
	if err := SaveGroqKey(keyPath, "   "); err == nil {
		t.Fatal("expected error saving empty Groq key")
	}
	if err := SaveGroqKey("", "gsk_validkey123456"); err == nil {
		t.Fatal("expected error saving Groq key with empty path")
	}

	// SaveGroqKey trims whitespace and creates parent dirs atomically.
	fileSecret := "gsk_file_secret_value_123456"
	if err := SaveGroqKey(keyPath, "  "+fileSecret+"\n"); err != nil {
		t.Fatalf("SaveGroqKey failed: %v", err)
	}
	loadedKey, err := LoadGroqKey(keyPath)
	if err != nil || loadedKey != fileSecret {
		t.Fatalf("LoadGroqKey = (%q, %v), want %q", loadedKey, err, fileSecret)
	}

	// Save SetupCompleted=true to config.toml and verify the key is NEVER written there.
	def.SetupCompleted = true
	def.SetGroqAPIKey(fileSecret)
	if err := Save(cfgPath, def); err != nil {
		t.Fatalf("Save config.toml failed: %v", err)
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.toml: %v", err)
	}
	if strings.Contains(string(rawCfg), fileSecret) || strings.Contains(strings.ToLower(string(rawCfg)), "groq_api_key") {
		t.Fatalf("Groq key leaked into config.toml:\n%s", rawCfg)
	}

	// Load picks up setup_completed and falls back to DefaultGroqKeyPath() when env is unset.
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !loaded.SetupCompleted {
		t.Fatal("expected SetupCompleted=true after round-trip")
	}
	if loaded.GroqAPIKey() != fileSecret {
		t.Fatalf("GroqAPIKey() = %q, want file key %q", loaded.GroqAPIKey(), fileSecret)
	}

	// Env var ALWAYS takes precedence over groq.key file.
	envSecret := "gsk_env_override_value_999999"
	t.Setenv("GROQ_API_KEY", envSecret)
	loadedEnv, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load with env override failed: %v", err)
	}
	if loadedEnv.GroqAPIKey() != envSecret {
		t.Fatalf("GroqAPIKey() = %q, want env override %q", loadedEnv.GroqAPIKey(), envSecret)
	}
}

func TestMonidKeyFileAndConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if prev, ok := os.LookupEnv("MONID_API_KEY"); ok {
		_ = os.Unsetenv("MONID_API_KEY")
		t.Cleanup(func() { _ = os.Setenv("MONID_API_KEY", prev) })
	}

	keyPath := DefaultMonidKeyPath()
	cfgPath := DefaultConfigPath()
	if err := SaveMonidKey(keyPath, "  monid_file_secret_123 \n"); err != nil {
		t.Fatalf("SaveMonidKey failed: %v", err)
	}
	got, err := LoadMonidKey(keyPath)
	if err != nil || got != "monid_file_secret_123" {
		t.Fatalf("LoadMonidKey = (%q, %v)", got, err)
	}

	cfg := Default()
	cfg.Adapters.RedditBackend = RedditBackendMonid
	cfg.Adapters.XBackend = XBackendMonid
	cfg.SetMonidAPIKey("monid_file_secret_123")
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save config failed: %v", err)
	}
	raw, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(raw), "monid_file_secret_123") {
		t.Fatal("Monid API key leaked into config.toml")
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load config failed: %v", err)
	}
	if loaded.MonidAPIKey() != "monid_file_secret_123" {
		t.Fatalf("MonidAPIKey() = %q, want file key", loaded.MonidAPIKey())
	}

	t.Setenv("MONID_API_KEY", "monid_env_override_999")
	loadedEnv, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load with MONID_API_KEY env failed: %v", err)
	}
	if loadedEnv.MonidAPIKey() != "monid_env_override_999" {
		t.Fatalf("MonidAPIKey() = %q, want env override", loadedEnv.MonidAPIKey())
	}
}

func TestBrowserlessStorageAndExplicitImport(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("BROWSERLESS_API_KEY", "")
	os.Unsetenv("BROWSERLESS_API_KEY")
	pkg := filepath.Join(dir, ".google-ai-mode-py")
	if err := os.Mkdir(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "config.json"), []byte("{\"browserless_api_key\":\"python-fixture\"}"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	cfg, err := Load(path)
	if err != nil || cfg.BrowserlessAPIKey() != "" || PythonBrowserlessKey() != "python-fixture" {
		t.Fatal("must explicitly opt in to import")
	}
	if err := SaveBrowserlessKey(DefaultBrowserlessKeyPath(), " fixture-secret "); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.BrowserlessAPIKey() != "fixture-secret" {
		t.Fatal("missing saved key")
	}
	cfg.BrowserlessPrompted = true
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	data, _ := json.Marshal(cfg)
	if strings.Contains(string(raw)+string(data), "fixture-secret") {
		t.Fatal("key serialized")
	}
	t.Setenv("BROWSERLESS_API_KEY", "env-fixture")
	cfg, err = Load(path)
	if err != nil || cfg.BrowserlessAPIKey() != "env-fixture" || !cfg.BrowserlessPrompted {
		t.Fatal("environment precedence or prompt flag")
	}
}
