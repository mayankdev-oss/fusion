package security

import (
	"strings"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestSanitizeTerminal(t *testing.T) {
	input := "safe\ttext\n\x1b[31mred\x1b[0m \x1b]0;Evil Title\x07 \x1bP1+r544e\x1b\\ " +
		"\u202eSPOOF\u202c \x00\x07\x08\rline"
	got := SanitizeTerminal(input)
	want := "safe\ttext\nred   SPOOF line"
	if got != want {
		t.Fatalf("SanitizeTerminal() = %q, want %q", got, want)
	}

	// 8-bit C1 CSI/OSC sequences (valid UTF-8 runes U+009B, U+009D, U+009C) also stripped.
	c1 := "ok\u009b32mgreen\u009b0m\u009d0;title\u009c!"
	if gotC1 := SanitizeTerminal(c1); gotC1 != "okgreen!" {
		t.Fatalf("SanitizeTerminal(C1) = %q, want %q", gotC1, "okgreen!")
	}
}

func TestValidateHTTPURL(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"https://Example.COM:443/path?a=1", "https://example.com/path?a=1"},
		{"http://LOCALHOST:80/test", "http://localhost/test"},
		{"http://127.0.0.1:8888/search?q=go", "http://127.0.0.1:8888/search?q=go"},
		{"https://[::1]:8443/x", "https://[::1]:8443/x"},
	}
	for _, tc := range valid {
		got, err := ValidateHTTPURL(tc.in)
		if err != nil {
			t.Fatalf("ValidateHTTPURL(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ValidateHTTPURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"data:text/html,<script>alert(1)</script>",
		"ftp://example.com/file",
		"https:///no-host",
		"http://user:pass@example.com/secret",
		"https://example.com/\nheader",
		"https://example.com/ space",
	}
	for _, bad := range invalid {
		if _, err := ValidateHTTPURL(bad); err == nil {
			t.Fatalf("expected error for ValidateHTTPURL(%q)", bad)
		}
	}
}

func TestStripTrackingParams(t *testing.T) {
	raw := "https://Example.COM/article?z=2&utm_source=twitter&fbclid=abc&gclid=xyz&ref=home&mc_eid=123&si=999&a=1&b=2&utm_campaign=launch"
	got, err := StripTrackingParams(raw)
	if err != nil {
		t.Fatalf("StripTrackingParams unexpected error: %v", err)
	}
	want := "https://example.com/article?a=1&b=2&z=2"
	if got != want {
		t.Fatalf("StripTrackingParams() = %q, want %q", got, want)
	}

	// Same params in different order produce identical normalized URL.
	raw2 := "https://example.com/article?b=2&z=2&a=1&UTM_MEDIUM=social"
	got2, err := StripTrackingParams(raw2)
	if err != nil {
		t.Fatalf("StripTrackingParams(raw2) unexpected error: %v", err)
	}
	if got2 != want {
		t.Fatalf("StripTrackingParams(raw2) = %q, want %q", got2, want)
	}

	// Rejects non-HTTP(S) schemes.
	if _, err := StripTrackingParams("javascript:alert(1)"); err == nil {
		t.Fatal("expected error for javascript: URL")
	}
}

func TestRedactSecrets(t *testing.T) {
	in := "err with gsk_AbCdEf1234567890 and Bearer eyJhbGciOiJIUzI1NiJ9.abc.def " +
		"api_key=mysecret123 GROQ_API_KEY=\"quotedsecret\" custom=my-custom-token-xyz"
	got := RedactSecrets(in, "my-custom-token-xyz")

	for _, leaked := range []string{
		"gsk_AbCdEf1234567890",
		"eyJhbGciOiJIUzI1NiJ9.abc.def",
		"mysecret123",
		"quotedsecret",
		"my-custom-token-xyz",
	} {
		if strings.Contains(got, leaked) {
			t.Fatalf("secret %q leaked in redacted output: %s", leaked, got)
		}
	}
	if !strings.Contains(got, "Bearer [REDACTED]") || !strings.Contains(got, "api_key=[REDACTED]") || !strings.Contains(got, "GROQ_API_KEY=[REDACTED]") {
		t.Fatalf("unexpected redacted format: %s", got)
	}
}

func TestPolicy(t *testing.T) {
	p := DefaultPolicy()
	if !p.Allowed(model.ProviderGoogle, ScopeCollect) || !p.Allowed(model.ProviderGoogle, ScopeInferenceLocal) {
		t.Fatal("default live policy should allow local collect/inference")
	}
	if p.Allowed(model.ProviderReddit, ScopeCache) {
		t.Fatal("default live policy should deny raw cache by default")
	}
	if p.Allowed(model.ProviderX, ScopeInferenceGroq) {
		t.Fatal("default live policy should deny Groq egress by default")
	}
	if err := p.Check(model.ProviderX, ScopeInferenceGroq); err == nil {
		t.Fatal("expected permission denied error for Groq egress")
	}

	// Demo source is always permitted even under strict policy.
	strict := NewStrictPolicy(nil, false)
	if strict.Allowed(model.ProviderReddit, ScopeCollect) {
		t.Fatal("strict policy should deny unconfigured live provider")
	}
	demoSrc := model.Source{Provider: model.ProviderReddit, IsDemo: true}
	for _, sc := range []Scope{ScopeCollect, ScopeDisplay, ScopeCache, ScopeInferenceLocal, ScopeInferenceGroq, ScopeExport} {
		if !strict.AllowedForSource(demoSrc, sc) {
			t.Fatalf("demo source must always be permitted for scope %q", sc)
		}
	}

	// Demo policy permits all scopes for all providers.
	demoPolicy := NewPolicy(nil, true)
	if !demoPolicy.Allowed(model.ProviderX, ScopeInferenceGroq) || !demoPolicy.Allowed(model.ProviderReddit, ScopeCache) {
		t.Fatal("demo policy should permit all scopes")
	}

	// Explicit override allows Groq for Google only.
	custom := NewPolicy(map[model.Provider]model.PermissionScope{
		model.ProviderGoogle: {Collect: true, Display: true, InferenceLocal: true, InferenceGroq: true, Export: true},
	}, false)
	if !custom.Allowed(model.ProviderGoogle, ScopeInferenceGroq) {
		t.Fatal("expected explicit override to allow Groq for google")
	}
	if custom.Allowed(model.ProviderReddit, ScopeInferenceGroq) {
		t.Fatal("expected reddit Groq egress to remain denied")
	}
}

func TestBuildOpenURLCommand(t *testing.T) {
	name, args, err := BuildOpenURLCommand("windows", "https://example.com/a?b=1")
	if err != nil {
		t.Fatalf("windows command failed: %v", err)
	}
	if name != "explorer.exe" || len(args) != 1 || args[0] != "https://example.com/a?b=1" {
		t.Fatalf("unexpected windows open command: %q %v", name, args)
	}

	name, args, err = BuildOpenURLCommand("darwin", "https://example.com")
	if err != nil || name != "open" || len(args) != 1 {
		t.Fatalf("unexpected darwin open command: %q %v err=%v", name, args, err)
	}

	name, args, err = BuildOpenURLCommand("linux", "https://example.com")
	if err != nil || name != "xdg-open" || len(args) != 1 {
		t.Fatalf("unexpected linux open command: %q %v err=%v", name, args, err)
	}

	if _, _, err := BuildOpenURLCommand("windows", "javascript:alert(1)"); err == nil {
		t.Fatal("expected error for javascript: URL")
	}
	if _, _, err := BuildOpenURLCommand("windows", "file:///C:/Windows/System32/calc.exe"); err == nil {
		t.Fatal("expected error for file: URL")
	}
}
