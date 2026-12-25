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

func TestXLocalDefaultUnsupportedSearchAndBrowserFallbackOff(t *testing.T) {
	cfg := config.Default().Adapters
	if cfg.XBrowserFallback {
		t.Fatal("x_browser_fallback must default to false (BR-6)")
	}
	adapter := NewXLocalAdapter(cfg, nil)
	if adapter.BrowserFallback {
		t.Fatal("adapter BrowserFallback must default to false")
	}

	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "golang"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if err != nil {
		t.Fatalf("expected nil error for unsupported_by_config, got %v", err)
	}
	if st.State != model.ProviderUnsupportedByConfig {
		t.Fatalf("expected unsupported_by_config, got %s", st.State)
	}
	if st.AvailabilityClass != model.AvailabilityBestEffort {
		t.Fatalf("expected best_effort, got %s", st.AvailabilityClass)
	}
	if st.DegradedReason == nil || !strings.Contains(*st.DegradedReason, "Nitter") {
		t.Fatalf("expected honest Nitter requirement message, got %v", st.DegradedReason)
	}

	_, convStatus, err := adapter.ExpandConversation(context.Background(), []string{"1900000000000000101"}, 10)
	if err != nil || convStatus.State != model.ProviderPartial {
		t.Fatalf("expected partial status for conversation expansion without Nitter, got st=%+v err=%v", convStatus, err)
	}
}

func TestXLocalFetchTweetFxTwitterAndRetryRules(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if r.URL.Path != "/status/1900000000000000123" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("expected conservative User-Agent header")
		}
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"code": 200,
			"tweet": {
				"id": "1900000000000000123",
				"url": "https://x.com/alice/status/1900000000000000123",
				"text": "Hello \u001b[31mworld\u001b[0m",
				"author": {"name": "Alice", "screen_name": "alice"},
				"created_timestamp": 1766000000,
				"replying_to_status": "1900000000000000100",
				"likes": 12,
				"retweets": 3,
				"replies": 1,
				"views": 500
			}
		}`))
	}))
	defer srv.Close()

	adapter := NewXLocalAdapter(config.Default().Adapters, srv.Client())
	adapter.FxTwitterBaseURL = srv.URL

	src, st, err := adapter.FetchTweet(context.Background(), "https://x.com/alice/status/1900000000000000123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("expected 1 retry after 503, got %d calls", calls)
	}
	if st.State != model.ProviderOK || st.AvailabilityClass != model.AvailabilityReliable {
		t.Fatalf("expected reliable OK status for single tweet, got %+v", st)
	}
	if src.EvidenceKind != model.EvidenceKindXReply || *src.ParentProviderID != "1900000000000000100" {
		t.Fatalf("expected reply metadata preserved, got %+v", src)
	}
	if strings.Contains(src.BodyExcerpt, "\x1b") {
		t.Fatalf("expected ANSI stripped, got %q", src.BodyExcerpt)
	}
	if src.Engagement["likes"] != 12 || *src.Community != "@alice" {
		t.Fatalf("unexpected engagement/community: %+v", src)
	}

	// 403 must NOT retry and must return Block=true.
	var calls403 int32
	srv403 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls403, 1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv403.Close()
	adapter.FxTwitterBaseURL = srv403.URL

	_, _, err = adapter.FetchTweet(context.Background(), "1900000000000000123")
	if !IsBlockError(err) || atomic.LoadInt32(&calls403) != 1 {
		t.Fatalf("expected single-call block error on 403, got calls=%d err=%v", calls403, err)
	}

	// Invalid tweet ID rejected cleanly.
	if _, _, err := adapter.FetchTweet(context.Background(), "not-a-tweet"); err == nil {
		t.Fatal("expected invalid_input error for bad tweet ID")
	}
}

func TestXLocalNitterRSSSearchAndSanitization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:dc="http://purl.org/dc/elements/1.1/">
  <channel>
    <item>
      <title>R to @alice: Reply post</title>
      <description>&lt;p&gt;Nice &#x202e;result&lt;/p&gt;</description>
      <link>https://x.com/bob/status/1900000000000000999</link>
      <pubDate>Mon, 21 Dec 2026 12:00:00 GMT</pubDate>
      <creator>bob</creator>
    </item>
    <item>
      <title>Bad link</title>
      <description>Should skip</description>
      <link>javascript:evil()</link>
    </item>
  </channel>
</rss>`))
	}))
	defer srv.Close()

	cfg := config.Default().Adapters
	cfg.XBackend = config.XBackendNitter
	cfg.XNitterURL = srv.URL
	adapter := NewXLocalAdapter(cfg, srv.Client())

	var sources []model.Source
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "test"}, model.DefaultModeLimits(model.ModeQuick), func(ev model.AdapterEvent) {
		if ev.Source != nil {
			sources = append(sources, *ev.Source)
		}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if st.State != model.ProviderOK || st.ResultCount != 1 || st.SkippedCount != 1 {
		t.Fatalf("unexpected status: %+v", st)
	}
	if sources[0].EvidenceKind != model.EvidenceKindXReply || *sources[0].ProviderItemID != "1900000000000000999" {
		t.Fatalf("unexpected parsed Nitter reply: %+v", sources[0])
	}
	if sources[0].AvailabilityClass != model.AvailabilityBestEffort || sources[0].AdapterBackend != config.XBackendNitter {
		t.Fatalf("unexpected Nitter metadata: %+v", sources[0])
	}
	if strings.ContainsRune(sources[0].BodyExcerpt, '\u202e') || strings.Contains(sources[0].BodyExcerpt, "<p>") {
		t.Fatalf("expected bidi override and HTML stripped, got %q", sources[0].BodyExcerpt)
	}

	run, err := adapter.HealthCheck(context.Background())
	if err != nil || run.Result != "ok" {
		t.Fatalf("expected ok HealthCheck on Nitter, got run=%+v err=%v", run, err)
	}
}
