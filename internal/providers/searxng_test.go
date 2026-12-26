package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestSearXNGSearchSuccessAndSanitization(t *testing.T) {
	var seenQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.RawQuery
		resp := map[string]any{
			"query": "go tui",
			"results": []map[string]any{
				{
					"url":     "https://example.org/1",
					"title":   "Title \x1b[31mRed\x1b[0m",
					"content": "Clean \x1b]0;evil\x07snippet 1",
					"engine":  "google",
				},
				{
					"url":     "javascript:alert(1)",
					"title":   "Bad URL",
					"content": "Should be skipped",
					"engine":  "bing",
				},
				{
					"url":     "https://example.org/2",
					"title":   "Result 2",
					"content": "Snippet 2",
					"engine":  "bing",
				},
				{
					"url":     "https://example.org/3",
					"title":   "Result 3",
					"content": "Snippet 3",
					"engine":  "duckduckgo",
				},
				{
					"url":     "https://example.org/4",
					"title":   "Result 4",
					"content": "Snippet 4",
					"engine":  "google",
				},
				{
					"url":     "https://example.org/5",
					"title":   "Result 5",
					"content": "Snippet 5",
					"engines": []string{"brave"},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := config.Default().Adapters
	cfg.SearXNGURL = srv.URL
	adapter := NewSearXNGAdapter(cfg, srv.Client())

	var sources []model.Source
	status, err := adapter.Search(
		context.Background(),
		model.SearchRequest{Query: "go tui", Locale: "en-IN", TimeRange: model.TimeRangeMonth},
		model.DefaultModeLimits(model.ModeQuick),
		func(ev model.AdapterEvent) {
			if ev.Source != nil {
				sources = append(sources, *ev.Source)
			}
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.State != model.ProviderOK || status.ResultCount != 5 || status.SkippedCount != 1 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.AvailabilityClass != model.AvailabilityReliable || status.AdapterSlug != "searxng" {
		t.Fatalf("unexpected availability/slug: %+v", status)
	}
	if !strings.Contains(seenQuery, "format=json") || !strings.Contains(seenQuery, "time_range=month") {
		t.Fatalf("unexpected query params: %s", seenQuery)
	}
	if strings.Contains(*sources[0].Title, "\x1b") || strings.Contains(sources[0].BodyExcerpt, "\x1b") {
		t.Fatalf("expected ANSI escapes stripped, got title=%q excerpt=%q", *sources[0].Title, sources[0].BodyExcerpt)
	}
	if sources[0].EvidenceKind != model.EvidenceKindSERPSnippet || sources[0].EvidenceLabel != model.EvidenceSearchSnippet {
		t.Fatalf("unexpected evidence kind/label: %+v", sources[0])
	}
	if sources[4].Upstream == nil || *sources[4].Upstream != "brave" {
		t.Fatalf("expected fallback engine attribution 'brave', got %v", sources[4].Upstream)
	}
}

func TestSearXNGUpstreamFailuresAndDateSupport(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Get("q") == "mixed" {
			_, _ = w.Write([]byte(`{"results":[{"url":"https://example.org","title":"ok","engine":"mwmbl"}],"unresponsive_engines":[["openalex","too many requests"]]}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":[["openalex","too many requests"]]}`))
	}))
	defer srv.Close()
	cfg := config.Default().Adapters
	cfg.SearXNGURL = srv.URL
	a := NewSearXNGAdapter(cfg, srv.Client())
	a.FallbackBaseURL = srv.URL
	ctx := context.Background()
	limits := model.DefaultModeLimits(model.ModeQuick)
	st, err := a.Search(ctx, model.SearchRequest{Query: "mixed"}, limits, nil)
	if err != nil || st.State != model.ProviderPartial || st.ResultCount != 1 || st.DegradedReason == nil || !strings.Contains(*st.DegradedReason, "openalex") {
		t.Fatalf("lost results or upstream failure: %+v, %v", st, err)
	}
	if _, err := a.Search(ctx, model.SearchRequest{Query: "blocked"}, limits, nil); !IsBlockError(err) {
		t.Fatalf("expected rate limit, got %v", err)
	}
	if run, err := a.HealthCheck(ctx); !IsBlockError(err) || run.Result != "fail" {
		t.Fatalf("all upstreams failed despite HTTP 200: %+v, %v", run, err)
	}
	a.Engines = []string{"mwmbl"}
	st, err = a.Search(ctx, model.SearchRequest{Query: "restricted", TimeRange: model.TimeRangeMonth}, limits, nil)
	if err != nil || st.State != model.ProviderUnsupportedByConfig || requests.Load() != 3 {
		t.Fatalf("unexpected retry, fallback, or date-filter request: requests=%d status=%v", requests.Load(), st)
	}
}

func TestSearXNGUnderFiveReturnsPartialAndNoPaidFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{"url": "https://example.org/a", "title": "A", "content": "Snippet A", "engine": "google"},
				{"url": "https://example.org/b", "title": "B", "content": "Snippet B", "engine": "bing"},
			},
		})
	}))
	defer srv.Close()

	cfg := config.Default().Adapters
	cfg.SearXNGURL = srv.URL
	adapter := NewSearXNGAdapter(cfg, srv.Client())

	status, err := adapter.Search(context.Background(), model.SearchRequest{Query: "niche"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if err != nil {
		t.Fatalf("expected nil error on partial result, got %v", err)
	}
	if status.State != model.ProviderPartial || status.ResultCount != 2 {
		t.Fatalf("expected partial with 2 results, got state=%s count=%d", status.State, status.ResultCount)
	}
	if status.DegradedReason == nil || !strings.Contains(*status.DegradedReason, "without paid fallback") {
		t.Fatalf("expected honest no-paid-fallback reason, got %v", status.DegradedReason)
	}
}

func TestSearXNGAltEngineRetryAndCap(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		results := make([]map[string]any, 0, 25)
		for i := 0; i < 25; i++ {
			results = append(results, map[string]any{
				"url":     "https://example.org/" + strings.Repeat("a", i+1),
				"title":   "Title",
				"content": "Content",
				"engine":  "brave",
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	}))
	defer srv.Close()

	cfg := config.Default().Adapters
	cfg.SearXNGURL = srv.URL
	adapter := NewSearXNGAdapter(cfg, srv.Client())
	adapter.AltEngines = []string{"brave"}

	status, err := adapter.Search(context.Background(), model.SearchRequest{Query: "test"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if err != nil {
		t.Fatalf("expected alt-engine retry to succeed, got %v", err)
	}
	if status.ResultCount != 20 {
		t.Fatalf("expected cap of 20 results, got %d", status.ResultCount)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("expected exactly 2 calls (initial + 1 alt retry), got %d", calls)
	}
}

func TestSearXNGBlockErrorAndTimeoutAndHealthCheck(t *testing.T) {
	srv403 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv403.Close()

	cfg := config.Default().Adapters
	cfg.SearXNGURL = srv403.URL
	adapter := NewSearXNGAdapter(cfg, srv403.Client())
	adapter.DisableFallback = true
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "test"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if !IsBlockError(err) || st.State != model.ProviderDegraded {
		t.Fatalf("expected block error + degraded, got err=%v state=%s", err, st.State)
	}
	if _, err := adapter.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected HealthCheck failure on 403")
	}

	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()
	cfg.SearXNGURL = slowSrv.URL
	slowAdapter := NewSearXNGAdapter(cfg, slowSrv.Client())
	slowAdapter.DisableFallback = true
	slowAdapter.Timeout = 30 * time.Millisecond
	st, err = slowAdapter.Search(context.Background(), model.SearchRequest{Query: "slow"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if err == nil || st.State != model.ProviderTimeout || !IsRetryableError(err) {
		t.Fatalf("expected retryable timeout, got err=%v state=%s", err, st.State)
	}

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"url":"https://example.org","title":"ok","content":"ok","engine":"google"}]}`))
	}))
	defer okSrv.Close()
	cfg.SearXNGURL = okSrv.URL
	okAdapter := NewSearXNGAdapter(cfg, okSrv.Client())
	run, err := okAdapter.HealthCheck(context.Background())
	if err != nil || run.Result != "ok" {
		t.Fatalf("expected ok health check, got run=%+v err=%v", run, err)
	}
}
