package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestSearchDDGFallbackParsesUnwrapsAndSanitizes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "go tui" {
			t.Errorf("expected query 'go tui', got %q", r.URL.Query().Get("q"))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html><body>
  <div class="result results_links">
    <a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2Fgo-tui%3Fref%3D1&amp;rut=abc">Bubble <b>Tea</b> &amp; Lipgloss &#x1b;[31m</a>
    <a class="result__snippet" href="#">Build <em>terminal</em> UIs &amp; dashboards.` + "\x1b[31m" + `</a>
  </div>
  <div class="result results_links">
    <a class="result__a" href="//duckduckgo.com/l/?uddg=javascript%3Aalert(1)">Bad JS link</a>
    <a class="result__snippet">Should be rejected</a>
  </div>
  <div class="result results_links">
    <a href="https://example.net/guide" class="result__a">Direct Link Guide</a>
    <div class="result__snippet">Clean snippet with &#39;quotes&#39;.</div>
  </div>
</body></html>`))
	}))
	defer srv.Close()

	sources, err := SearchDDGFallback(context.Background(), srv.Client(), srv.URL, "go tui", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sources) != 2 {
		t.Fatalf("expected 2 valid sources (bad JS link dropped), got %d", len(sources))
	}

	s0 := sources[0]
	if s0.CanonicalURL != "https://example.org/go-tui?ref=1" {
		t.Errorf("expected unwrapped URL, got %q", s0.CanonicalURL)
	}
	if s0.Provider != model.ProviderGoogle || s0.AdapterSlug != "searxng" || s0.AdapterBackend != "ddg_fallback" {
		t.Errorf("unexpected adapter attribution: %+v", s0)
	}
	if s0.AvailabilityClass != model.AvailabilityBestEffort {
		t.Errorf("expected best_effort, got %s", s0.AvailabilityClass)
	}
	if s0.Upstream == nil || *s0.Upstream != "duckduckgo" {
		t.Errorf("expected upstream duckduckgo, got %v", s0.Upstream)
	}
	if s0.EvidenceKind != model.EvidenceKindSERPSnippet || s0.EvidenceLabel != model.EvidenceSearchSnippet {
		t.Errorf("unexpected evidence kind/label: %+v", s0)
	}
	if s0.ProviderRank == nil || *s0.ProviderRank != 1 {
		t.Errorf("expected rank 1, got %v", s0.ProviderRank)
	}
	if s0.Title == nil || !strings.Contains(*s0.Title, "Bubble Tea & Lipgloss") || strings.Contains(*s0.Title, "<b>") {
		t.Errorf("unexpected sanitized title: %v", s0.Title)
	}
	if strings.Contains(s0.BodyExcerpt, "\x1b") || strings.Contains(s0.BodyExcerpt, "<em>") {
		t.Errorf("expected ANSI and HTML stripped from snippet: %q", s0.BodyExcerpt)
	}

	s1 := sources[1]
	if s1.CanonicalURL != "https://example.net/guide" || s1.ProviderRank == nil || *s1.ProviderRank != 2 {
		t.Errorf("unexpected second result: %+v", s1)
	}
	if !strings.Contains(s1.BodyExcerpt, "'quotes'") {
		t.Errorf("expected HTML entities decoded, got %q", s1.BodyExcerpt)
	}
}

func TestSearchDDGFallbackBlocksOnCaptchaAndChallengeStatuses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"http_202", http.StatusAccepted, "<html><body>Checking browser</body></html>"},
		{"http_403", http.StatusForbidden, "<html><body>Forbidden</body></html>"},
		{"http_429", http.StatusTooManyRequests, "<html><body>Too Many Requests</body></html>"},
		{"anomaly_modal", http.StatusOK, `<html><body><div class="anomaly-modal">Please verify</div></body></html>`},
		{"bots_challenge", http.StatusOK, `<html><body>Unfortunately, bots use DuckDuckGo too.</body></html>`},
		{"captcha_no_results", http.StatusOK, `<html><body>Please complete the captcha</body></html>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := SearchDDGFallback(context.Background(), srv.Client(), srv.URL, "test", 5)
			if err == nil {
				t.Fatalf("expected block error for %s", tc.name)
			}
			if !IsBlockError(err) || IsRetryableError(err) {
				t.Fatalf("expected non-retryable Block error for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestSearXNGFallsBackToDDGWhenUnreachableAndHonorsHealthyPartial(t *testing.T) {
	var ddgCalls int32
	ddgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&ddgCalls, 1)
		_, _ = w.Write([]byte(`<html><body>
			<div class="result">
				<a class="result__a" href="https://example.org/fb1">Fallback Result 1</a>
				<a class="result__snippet">Snippet from DDG fallback</a>
			</div>
			<div class="result">
				<a class="result__a" href="https://example.org/fb2">Fallback Result 2</a>
				<a class="result__snippet">Second snippet</a>
			</div>
		</body></html>`))
	}))
	defer ddgSrv.Close()

	// Closed server simulates unreachable SearXNG (Docker not running).
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadSrv.URL
	deadSrv.Close()

	cfg := config.Default().Adapters
	cfg.SearXNGURL = deadURL
	adapter := NewSearXNGAdapter(cfg, ddgSrv.Client())
	adapter.FallbackBaseURL = ddgSrv.URL

	var got []model.Source
	st, err := adapter.Search(
		context.Background(),
		model.SearchRequest{Query: "fusion fallback", TimeRange: model.TimeRangeMonth},
		model.DefaultModeLimits(model.ModeQuick),
		func(ev model.AdapterEvent) {
			if ev.Source != nil {
				got = append(got, *ev.Source)
			}
		},
	)
	if err != nil {
		t.Fatalf("expected graceful fallback with nil error, got %v", err)
	}
	if atomic.LoadInt32(&ddgCalls) != 1 {
		t.Fatalf("expected 1 DDG fallback call, got %d", ddgCalls)
	}
	if st.State != model.ProviderPartial || st.AdapterBackend != "ddg_fallback" || st.AvailabilityClass != model.AvailabilityBestEffort {
		t.Fatalf("unexpected fallback status: %+v", st)
	}
	if st.DegradedReason == nil || !strings.Contains(*st.DegradedReason, "DuckDuckGo web fallback") {
		t.Fatalf("expected honest degraded reason, got %v", st.DegradedReason)
	}
	if st.ResultCount != 2 || len(got) != 2 {
		t.Fatalf("expected 2 emitted fallback sources, got status=%d emitted=%d", st.ResultCount, len(got))
	}

	// Healthy SearXNG returning <5 results must NOT invoke DDG fallback.
	healthyLowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"url":"https://example.org/only","title":"Only","content":"One","engine":"google"}]}`))
	}))
	defer healthyLowSrv.Close()

	cfg.SearXNGURL = healthyLowSrv.URL
	healthyAdapter := NewSearXNGAdapter(cfg, healthyLowSrv.Client())
	healthyAdapter.FallbackBaseURL = ddgSrv.URL

	st2, err := healthyAdapter.Search(context.Background(), model.SearchRequest{Query: "niche"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if atomic.LoadInt32(&ddgCalls) != 1 {
		t.Fatalf("healthy SearXNG with <5 results must NOT call DDG fallback (got %d calls)", ddgCalls)
	}
	if st2.AdapterBackend != searXNGBackend || st2.State != model.ProviderPartial {
		t.Fatalf("unexpected healthy partial status: %+v", st2)
	}
}
