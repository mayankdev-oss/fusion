package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestTrendsLocalFetchTrendingNowRSS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g := r.URL.Query().Get("geo"); g != "IN" && g != "US" {
			t.Errorf("expected geo IN or US, got %q", g)
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:ht="https://trends.google.com/trending/rss">
  <channel>
    <item>
      <title>Go 1.26 &#x202e;Release</title>
      <ht:approx_traffic>20K+</ht:approx_traffic>
      <link>https://trends.google.com/trending/rss?geo=IN</link>
      <pubDate>Mon, 21 Dec 2026 08:00:00 GMT</pubDate>
      <ht:news_item>
        <ht:news_item_title>Release notes</ht:news_item_title>
        <ht:news_item_url>https://example.org/go126</ht:news_item_url>
      </ht:news_item>
      <ht:news_item>
        <ht:news_item_title>Bad link</ht:news_item_title>
        <ht:news_item_url>javascript:alert(1)</ht:news_item_url>
      </ht:news_item>
    </item>
    <item>
      <title>Local LLM</title>
      <ht:approx_traffic>10K+</ht:approx_traffic>
      <pubDate>Mon, 21 Dec 2026 09:00:00 GMT</pubDate>
    </item>
    <item>
      <title>Third Item Exceeds Cap</title>
    </item>
  </channel>
</rss>`))
	}))
	defer srv.Close()

	adapter := NewTrendsLocalAdapter(config.Default().Adapters, srv.Client(), &mockRunner{})
	adapter.RSSBaseURL = srv.URL

	items, st, err := adapter.FetchTrendingNow(context.Background(), "in", 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if st.State != model.ProviderOK || st.AvailabilityClass != model.AvailabilityReliable {
		t.Fatalf("expected reliable OK for RSS, got %+v", st)
	}
	if len(items) != 2 {
		t.Fatalf("expected cap 2 items, got %d", len(items))
	}
	if strings.ContainsRune(items[0].Keyword, '\u202e') {
		t.Fatalf("expected bidi override stripped from keyword, got %q", items[0].Keyword)
	}
	if *items[0].ReportedVolume != "20K+" || len(items[0].NewsLinks) != 1 {
		t.Fatalf("unexpected first trending item (invalid news URL should be dropped): %+v", items[0])
	}
	if items[1].OriginalURL == nil || !strings.Contains(*items[1].OriginalURL, "trends.google.com/trends/explore") {
		t.Fatalf("expected constructed Explore fallback URL, got %v", items[1].OriginalURL)
	}

	run, err := adapter.HealthCheck(context.Background())
	if err != nil || run.Result != "ok" {
		t.Fatalf("expected ok HealthCheck on RSS, got run=%+v err=%v", run, err)
	}
}

func TestTrendspygV2Series(t *testing.T) {
	runner := &mockRunner{runFn: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		got := strings.Join(args, " ")
		if !strings.Contains(got, "--output json --quiet") || strings.Contains(got, "--format") {
			t.Fatalf("incompatible Explore arguments: %s", got)
		}
		return []byte(`[
			{"date":"2026-05-01T00:00:00+00:00","value":0,"is_partial":false},
			{"date":"2026-05-02T00:00:00+00:00","value":null,"is_partial":true}
		]`), nil
	}}
	adapter := NewTrendsLocalAdapter(config.Default().Adapters, nil, runner)
	var report *model.TopicTrendReport
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "fusion", Geo: "IN", TimeRange: model.TimeRangeAll},
		model.DefaultModeLimits(model.ModeQuick), func(ev model.AdapterEvent) {
			if ev.Trend != nil {
				report = ev.Trend
			}
		})
	if err != nil || st.State != model.ProviderPartial || report == nil || len(report.Timeline) != 2 {
		t.Fatalf("unexpected Explore result: %+v, %v", report, err)
	}
	a, b := report.Timeline[0], report.Timeline[1]
	if !report.RangeStart.Equal(a.Timestamp) {
		t.Fatalf("all-time range must begin with first observation: %v", report.RangeStart)
	}
	if a.Interest == nil || *a.Interest != 0 || b.Interest != nil || b.Partial == nil || !*b.Partial {
		t.Fatalf("lost zero, unknown or partial values: %+v", report.Timeline)
	}
}

func TestTrendsLocalExplorePreservesNilUnknownNotZero(t *testing.T) {
	payload := `{
		"keyword": "fusion tui",
		"geo": "IN",
		"timeline": [
			{"timestamp": "2026-12-01", "interest": 0, "partial": false},
			{"timestamp": "2026-12-08", "interest": null, "partial": true},
			{"timestamp": "2026-12-15", "interest": "unknown", "partial": true},
			{"timestamp": "2026-12-22", "interest": 75, "partial": false}
		],
		"related_top": [{"query": "go \u001b[31mtui\u001b[0m", "value": 100}],
		"related_rising": [{"query": "local llm", "label": "+120%"}]
	}`

	runner := &mockRunner{
		runFn: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte(payload), nil
		},
	}

	adapter := NewTrendsLocalAdapter(config.Default().Adapters, nil, runner)
	kw := "fusion tui"
	var src *model.Source
	var report *model.TopicTrendReport
	st, err := adapter.Search(
		context.Background(),
		model.SearchRequest{Query: "ignored query", TrendKeyword: &kw, Geo: "IN", TimeRange: model.TimeRangeMonth},
		model.DefaultModeLimits(model.ModeQuick),
		func(ev model.AdapterEvent) {
			if ev.Source != nil {
				src = ev.Source
			}
			if ev.Trend != nil {
				report = ev.Trend
			}
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report == nil || src == nil {
		t.Fatal("expected both Source and TopicTrendReport emitted")
	}
	if report.Normalization != "relative_0_100" || report.DataStatus != model.TrendDataPartial {
		t.Fatalf("unexpected report status/norm: %+v", report)
	}
	if report.Timeline[0].Interest == nil || *report.Timeline[0].Interest != 0 {
		t.Fatalf("explicit 0 must stay 0, got %v", report.Timeline[0].Interest)
	}
	if report.Timeline[1].Interest != nil {
		t.Fatalf("JSON null interest must stay nil (unknown != 0), got %v", *report.Timeline[1].Interest)
	}
	if report.Timeline[2].Interest != nil {
		t.Fatalf("string 'unknown' interest must stay nil (unknown != 0), got %v", *report.Timeline[2].Interest)
	}
	if report.Timeline[3].Interest == nil || *report.Timeline[3].Interest != 75 {
		t.Fatalf("expected 75, got %v", report.Timeline[3].Interest)
	}
	if src.LinkKind != model.LinkConstructedTrendsExplore || src.EvidenceKind != model.EvidenceKindTrendReport {
		t.Fatalf("unexpected trend source metadata: %+v", src)
	}
	if src.AvailabilityClass != model.AvailabilityBestEffort || st.State != model.ProviderPartial {
		t.Fatalf("expected best_effort partial status, got %+v", st)
	}
	if len(report.RelatedTop) != 1 || strings.Contains(report.RelatedTop[0].Query, "\x1b") {
		t.Fatalf("expected ANSI stripped from related_top query, got %+v", report.RelatedTop)
	}
}

func TestTrendsLocalMissingHelperAndRateLimitNeverInventZeros(t *testing.T) {
	missingRunner := &mockRunner{
		lookPathFn: func(file string) (string, error) {
			return "", exec.ErrNotFound
		},
	}
	adapter := NewTrendsLocalAdapter(config.Default().Adapters, nil, missingRunner)
	var report *model.TopicTrendReport
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "test", Geo: "US"}, model.DefaultModeLimits(model.ModeQuick), func(ev model.AdapterEvent) {
		if ev.Trend != nil {
			report = ev.Trend
		}
	})
	if err != nil || IsBlockError(err) || st.State != model.ProviderUnsupportedByConfig {
		t.Fatalf("expected non-blocking unsupported_by_config when trendspyg missing, got err=%v st=%+v", err, st)
	}
	if st.AvailabilityClass != model.AvailabilityBestEffort {
		t.Fatalf("expected best_effort availability class, got %s", st.AvailabilityClass)
	}
	if st.DegradedReason == nil || !strings.Contains(*st.DegradedReason, "RSS Trending Now works") {
		t.Fatalf("expected honest degraded reason, got %v", st.DegradedReason)
	}
	if report == nil || report.DataStatus != model.TrendDataInsufficient || len(report.Timeline) != 0 {
		t.Fatalf("expected insufficient report with empty/nil timeline (no invented zeros), got %+v", report)
	}
	if report.LinkKind != model.LinkConstructedTrendsExplore || !strings.Contains(report.ReportURL, "trends.google.com/trends/explore") {
		t.Fatalf("expected constructed Explore URL, got linkKind=%s url=%q", report.LinkKind, report.ReportURL)
	}

	rateLimitRunner := &mockRunner{
		runFn: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return nil, errors.New("HTTP 429 too many requests")
		},
	}
	rlAdapter := NewTrendsLocalAdapter(config.Default().Adapters, nil, rateLimitRunner)
	_, err = rlAdapter.Search(context.Background(), model.SearchRequest{Query: "test", Geo: "US"}, model.DefaultModeLimits(model.ModeQuick), nil)
	if !IsBlockError(err) {
		t.Fatalf("expected block error on 429, got %v", err)
	}
}
