package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

type mockRunner struct {
	lookPathFn func(file string) (string, error)
	runFn      func(ctx context.Context, name string, args ...string) ([]byte, error)
	lastName   string
	lastArgs   []string
}

func (m *mockRunner) LookPath(file string) (string, error) {
	if m.lookPathFn != nil {
		return m.lookPathFn(file)
	}
	return "/usr/local/bin/" + file, nil
}

func (m *mockRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	m.lastName = name
	m.lastArgs = append([]string(nil), args...)
	if m.runFn != nil {
		return m.runFn(ctx, name, args...)
	}
	return nil, nil
}

func TestRedditLocalAdaptiveStealthDefaultAndQuickSearch(t *testing.T) {
	cfg := config.Default().Adapters
	if cfg.RedditStealth != config.RedditStealthAdaptive {
		t.Fatalf("default config reddit_stealth = %q, want adaptive", cfg.RedditStealth)
	}

	payload := `{
		"posts": [
			{
				"id": "t3_p1",
				"title": "Post \u001b[32mTitle\u001b[0m",
				"body": "Body text",
				"permalink": "/r/golang/comments/p1/test/",
				"subreddit": "golang",
				"score": 42,
				"num_comments": 5,
				"created_utc": 1766000000,
				"comments": [
					{
						"id": "t1_c1",
						"body": "Top comment",
						"permalink": "/r/golang/comments/p1/test/c1/",
						"parent_id": "t3_p1",
						"depth": 1,
						"score": 10,
						"replies": [
							{
								"id": "t1_c2",
								"body": "Nested reply with missing parent link",
								"permalink": "/r/golang/comments/p1/test/c2/",
								"parent_id": "t1_deleted_parent",
								"depth": 2,
								"score": 3
							},
							{
								"id": "t1_c3_too_deep",
								"body": "Depth 3 should be skipped in Quick mode",
								"permalink": "/r/golang/comments/p1/test/c3/",
								"parent_id": "t1_c2",
								"depth": 3
							}
						]
					}
				]
			},
			{
				"id": "t3_bad_url",
				"title": "Bad",
				"url": "javascript:alert(1)"
			}
		]
	}`

	runner := &mockRunner{
		runFn: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte(payload), nil
		},
	}

	// Empty stealth defaults to adaptive — never silently escalated to true!
	cfg.RedditStealth = ""
	adapter := NewRedditLocalAdapter(cfg, runner)
	if adapter.Stealth != config.RedditStealthAdaptive {
		t.Fatalf("expected adaptive stealth default, got %q", adapter.Stealth)
	}

	var sources []model.Source
	st, err := adapter.Search(
		context.Background(),
		model.SearchRequest{Query: "golang tui", Mode: model.ModeQuick, TimeRange: model.TimeRangeMonth},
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
	if !slices.Contains(runner.lastArgs, "adaptive") || slices.Contains(runner.lastArgs, "true") {
		t.Fatalf("expected --stealth adaptive (never true), got args=%v", runner.lastArgs)
	}
	if st.State != model.ProviderOK || st.AvailabilityClass != model.AvailabilityBestEffort {
		t.Fatalf("unexpected status: %+v", st)
	}
	if st.AdapterBackend != "reddrix:adaptive" || st.AdapterSlug != "reddit_local" {
		t.Fatalf("unexpected adapter metadata: %+v", st)
	}
	if len(sources) != 3 {
		t.Fatalf("expected 3 valid sources (1 post + 2 comments), got %d", len(sources))
	}
	if strings.Contains(*sources[0].Title, "\x1b") {
		t.Fatalf("expected ANSI stripped from title: %q", *sources[0].Title)
	}
	// Missing parent must stay intact as ParentProviderID and ParentSourceID remains nil (never reconstructed).
	if sources[2].ParentProviderID == nil || *sources[2].ParentProviderID != "t1_deleted_parent" {
		t.Fatalf("expected missing ParentProviderID preserved, got %v", sources[2].ParentProviderID)
	}
	if sources[2].ParentSourceID != nil {
		t.Fatalf("expected ParentSourceID nil for missing parent, got %v", sources[2].ParentSourceID)
	}
}

func TestRedditLocalDeepEnrichThreads(t *testing.T) {
	runner := &mockRunner{
		runFn: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte(`{
				"comments": [
					{
						"id": "t1_deep3",
						"body": "Depth 3 reply allowed in Deep mode",
						"permalink": "/r/golang/comments/p1/test/d3/",
						"parent_id": "t1_c2",
						"root_id": "t3_p1",
						"depth": 3,
						"subreddit": "golang",
						"score": 8
					}
				]
			}`), nil
		},
	}

	cfg := config.Default().Adapters
	cfg.RedditStealth = config.RedditStealthFalse
	adapter := NewRedditLocalAdapter(cfg, runner)

	var enriched []model.Source
	st, err := adapter.EnrichThreads(
		context.Background(),
		model.SearchRequest{Query: "golang tui", Mode: model.ModeDeep},
		[]string{"https://www.reddit.com/r/golang/comments/p1/test/", "ftp://invalid.local/x"},
		10, 3, func(ev model.AdapterEvent) {
			if ev.Source != nil {
				enriched = append(enriched, *ev.Source)
			}
		},
	)
	if err != nil {
		t.Fatalf("unexpected enrich error: %v", err)
	}
	if !slices.Contains(runner.lastArgs, "false") {
		t.Fatalf("expected explicit stealth=false honored, got %v", runner.lastArgs)
	}
	if st.ResultCount != 1 || st.SkippedCount != 1 || len(enriched) != 1 {
		t.Fatalf("unexpected enrich status/result: %+v len=%d", st, len(enriched))
	}
	if *enriched[0].ReplyDepth != 3 || enriched[0].AdapterBackend != "reddrix:false" {
		t.Fatalf("unexpected enriched comment: %+v", enriched[0])
	}
}

func TestRedditLocalNotInstalledAndBlockDetection(t *testing.T) {
	missingRunner := &mockRunner{
		lookPathFn: func(file string) (string, error) {
			return "", exec.ErrNotFound
		},
	}
	adapter := NewRedditLocalAdapter(config.Default().Adapters, missingRunner)
	adapter.DisableFallback = true
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "test"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if !IsBlockError(err) || st.State != model.ProviderDegraded || *st.ErrorCode != "init_failed" {
		t.Fatalf("expected init_failed block error, got err=%v st=%+v", err, st)
	}
	if run, hErr := adapter.HealthCheck(context.Background()); hErr == nil || run.Result != "fail" {
		t.Fatalf("expected failed HealthCheck when missing, got run=%+v err=%v", run, hErr)
	}

	cases := []struct {
		name string
		err  error
		code string
	}{
		{"403", errors.New("exit status 1: HTTP 403 Forbidden"), "403"},
		{"cloudflare", errors.New("exit status 1: Cloudflare challenge detected"), "403"},
		{"429", errors.New("exit status 1: HTTP 429 rate limit"), "429"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &mockRunner{
				runFn: func(ctx context.Context, name string, args ...string) ([]byte, error) {
					return nil, tc.err
				},
			}
			a := NewRedditLocalAdapter(config.Default().Adapters, r)
			status, err := a.Search(context.Background(), model.SearchRequest{Query: "test"}, model.DefaultModeLimits(model.ModeQuick), nil)
			if !IsBlockError(err) || IsRetryableError(err) {
				t.Fatalf("expected non-retryable block error, got %v", err)
			}
			if status.ErrorCode == nil || *status.ErrorCode != tc.code {
				t.Fatalf("expected code %q, got %v", tc.code, status.ErrorCode)
			}
		})
	}
}

func TestRedditInstallerOnlyCLI(t *testing.T) {
	if os.Getenv("FUSION_TEST_INSTALLER_ONLY") == "1" {
		os.Stderr.WriteString("reddrix: error: argument command: invalid choice: 'search' (choose from 'install')")
		os.Exit(2)
	}
	t.Setenv("FUSION_TEST_INSTALLER_ONLY", "1")
	runner := &mockRunner{runFn: func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		return ExecCommandRunner{}.Run(ctx, os.Args[0], "-test.run=^TestRedditInstallerOnlyCLI$")
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<a class="result__a" href="https://www.reddit.com/r/test/comments/abc123/test/">Test</a>`))
	}))
	defer srv.Close()
	adapter := NewRedditLocalAdapter(config.Default().Adapters, runner)
	adapter.FallbackBaseURL = srv.URL
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "test"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if err != nil || st.AdapterBackend != ddgRedditFallback || st.State != model.ProviderPartial || st.ResultCount != 1 {
		t.Fatalf("expected partial fallback for installer-only CLI: %+v, %v", st, err)
	}
}

func TestRedditLocalMissingReddrixFallsBackToDDG(t *testing.T) {
	var seenQuery string
	ddgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.Query().Get("q")
		_, _ = w.Write([]byte(`<html><body>
			<div class="result">
				<a class="result__a" href="https://www.reddit.com/r/golang/comments/abc123/tui_frameworks/">Best Go TUI frameworks?</a>
				<a class="result__snippet">Comparing Bubble Tea and tview for local tools.</a>
			</div>
			<div class="result">
				<a class="result__a" href="https://www.reddit.com/r/selfhosted/comments/def456/searxng/">SearXNG setup notes</a>
				<a class="result__snippet">Docker tips and rate limits.</a>
			</div>
		</body></html>`))
	}))
	defer ddgSrv.Close()

	missingRunner := &mockRunner{
		lookPathFn: func(file string) (string, error) {
			return "", exec.ErrNotFound
		},
	}
	adapter := NewRedditLocalAdapter(config.Default().Adapters, missingRunner)
	adapter.Client = ddgSrv.Client()
	adapter.FallbackBaseURL = ddgSrv.URL

	var sources []model.Source
	st, err := adapter.Search(
		context.Background(),
		model.SearchRequest{Query: "go tui", Mode: model.ModeQuick},
		model.DefaultModeLimits(model.ModeQuick),
		func(ev model.AdapterEvent) {
			if ev.Source != nil {
				sources = append(sources, *ev.Source)
			}
		},
	)
	if err != nil {
		t.Fatalf("expected non-blocking fallback with nil error, got %v", err)
	}
	if IsBlockError(err) {
		t.Fatal("fallback must not return Block error")
	}
	if seenQuery != "site:reddit.com go tui" {
		t.Fatalf("expected query %q, got %q", "site:reddit.com go tui", seenQuery)
	}
	if st.State != model.ProviderPartial || st.AdapterBackend != "ddg_reddit_fallback" || st.AvailabilityClass != model.AvailabilityBestEffort {
		t.Fatalf("unexpected fallback status: %+v", st)
	}
	if st.DegradedReason == nil || !strings.Contains(*st.DegradedReason, "site:reddit.com") {
		t.Fatalf("expected honest degraded reason, got %v", st.DegradedReason)
	}
	if len(sources) != 2 {
		t.Fatalf("expected 2 fallback sources, got %d", len(sources))
	}
	s0 := sources[0]
	if s0.Provider != model.ProviderReddit || s0.AdapterSlug != redditLocalSlug || s0.AdapterBackend != "ddg_reddit_fallback" {
		t.Errorf("unexpected source attribution: %+v", s0)
	}
	if s0.EvidenceKind != model.EvidenceKindRedditPost || s0.EvidenceLabel != model.EvidenceCommunityAnecdote {
		t.Errorf("unexpected evidence kind/label: %+v", s0)
	}
	if s0.Community == nil || *s0.Community != "r/golang" {
		t.Errorf("expected community r/golang, got %v", s0.Community)
	}
	if sources[1].Community == nil || *sources[1].Community != "r/selfhosted" {
		t.Errorf("expected community r/selfhosted, got %v", sources[1].Community)
	}
}
