package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestMonidInspectCacheAndRedditSFTFreePrimary(t *testing.T) {
	var mu sync.Mutex
	inspectCalls := map[string]int{}
	runCalls := map[string]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-monid-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		prov, _ := req["provider"].(string)
		ep, _ := req["endpoint"].(string)
		key := prov + ":" + ep

		mu.Lock()
		if r.URL.Path == "/v1/inspect" {
			inspectCalls[key]++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"input": map[string]any{
					"body": map[string]any{
						"properties": map[string]any{
							"query": map[string]any{"type": "string"},
							"url":   map[string]any{"type": "string"},
							"limit": map[string]any{"type": "integer"},
						},
					},
				},
			})
			return
		}
		runCalls[key]++
		mu.Unlock()

		switch key {
		case "sft:/free/reddit/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"posts": []map[string]any{
						{
							"id":           "abc123",
							"title":        "Best Go TUI?",
							"selftext":     "Trying Bubble Tea vs others.",
							"subreddit":    "golang",
							"permalink":    "/r/golang/comments/abc123/best_go_tui/",
							"score":        42,
							"num_comments": 5,
						},
					},
				},
			})
		case "sft:/free/reddit/comments":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"comments": []map[string]any{
						{
							"id":    "c1",
							"body":  "Bubble Tea is great for terminal apps.",
							"score": 12,
							"replies": []map[string]any{
								{"id": "c2", "body": "Agree, lipgloss makes styling easy.", "score": 4},
							},
						},
					},
				},
			})
		default:
			http.Error(w, "unexpected endpoint "+key, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mc := NewMonidClient(srv.URL, "test-monid-secret", srv.Client())
	cfg := config.Default().Adapters
	adapter := NewMonidRedditAdapter(cfg, mc, srv.Client())

	var sources []model.Source
	req := model.SearchRequest{Query: "go tui", Mode: model.ModeQuick, TimeRange: model.TimeRangeMonth}
	limits := model.DefaultModeLimits(model.ModeQuick)

	st, err := adapter.Search(context.Background(), req, limits, func(ev model.AdapterEvent) {
		if ev.Source != nil {
			sources = append(sources, *ev.Source)
		}
	})
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if st.State != model.ProviderOK || st.AdapterBackend != "monid:sft" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if st.CostUSD == nil || *st.CostUSD != 0 {
		t.Fatalf("expected $0.00 cost for free sft path, got %v", st.CostUSD)
	}
	if len(sources) != 3 {
		t.Fatalf("expected 1 post + 2 comments = 3 sources, got %d", len(sources))
	}
	if sources[0].Community == nil || *sources[0].Community != "r/golang" {
		t.Fatalf("expected community r/golang, got %v", sources[0].Community)
	}
	if sources[2].ParentProviderID == nil || *sources[2].ParentProviderID != "c1" {
		t.Fatalf("expected nested reply parent c1, got %v", sources[2].ParentProviderID)
	}

	// Second search should reuse cached /v1/inspect schemas.
	_, err = adapter.Search(context.Background(), req, limits, nil)
	if err != nil {
		t.Fatalf("second Search error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if inspectCalls["sft:/free/reddit/search"] != 1 {
		t.Fatalf("expected 1 cached inspect call, got %d", inspectCalls["sft:/free/reddit/search"])
	}
	if runCalls["anyapi:/reddit.search"] != 0 || runCalls["anyapi:/reddit.post_comments"] != 0 {
		t.Fatalf("AnyAPI should not be called when sft succeeds: %+v", runCalls)
	}
}

func TestMonidRedditFallsBackToAnyAPISearchAndPostCommentsOnly(t *testing.T) {
	var anySearchBody map[string]any
	calledReplyEndpoint := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		prov, _ := req["provider"].(string)
		ep, _ := req["endpoint"].(string)
		key := prov + ":" + ep

		if ep == "/reddit.comment_replies" {
			calledReplyEndpoint = true
		}

		if r.URL.Path == "/v1/inspect" {
			if key == "anyapi:/reddit.search" {
				// AnyAPI /reddit.search declares NO limit param — verify we don't send one.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"input": map[string]any{
						"body": map[string]any{
							"properties": map[string]any{
								"query": map[string]any{"type": "string"},
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"input": map[string]any{
					"body": map[string]any{
						"properties": map[string]any{
							"url": map[string]any{"type": "string"},
						},
					},
				},
			})
			return
		}

		switch key {
		case "sft:/free/reddit/search", "sft:/free/reddit/comments":
			http.Error(w, "outage", http.StatusBadGateway)
		case "anyapi:/reddit.search":
			in := req["input"].(map[string]any)
			anySearchBody = in["body"].(map[string]any)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{
						"id":        "xyz99",
						"title":     "Fallback Post",
						"selftext":  "Returned by AnyAPI.",
						"url":       "https://www.reddit.com/r/programming/comments/xyz99/fallback/",
						"subreddit": "programming",
					},
				},
			})
		case "anyapi:/reddit.post_comments":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"comments": []map[string]any{
					{"id": "ac1", "body": "Useful fallback comment.", "score": 3},
				},
			})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mc := NewMonidClient(srv.URL, "secret-key-xyz", srv.Client())
	cfg := config.Default().Adapters
	adapter := NewMonidRedditAdapter(cfg, mc, srv.Client())
	adapter.DisableDDGFallback = true

	var sources []model.Source
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "golang"}, model.DefaultModeLimits(model.ModeQuick), func(ev model.AdapterEvent) {
		if ev.Source != nil {
			sources = append(sources, *ev.Source)
		}
	})
	if err != nil {
		t.Fatalf("expected AnyAPI fallback to succeed, got %v", err)
	}
	if calledReplyEndpoint {
		t.Fatal("must NEVER call expensive /reddit.comment_replies endpoint")
	}
	if _, hasLimit := anySearchBody["limit"]; hasLimit {
		t.Fatalf("must not send unsupported 'limit' field to anyapi:/reddit.search: %+v", anySearchBody)
	}
	if st.State != model.ProviderPartial || st.AdapterBackend != "monid:anyapi" {
		t.Fatalf("unexpected fallback status: %+v", st)
	}
	if st.CostUSD == nil || *st.CostUSD != 2400 {
		t.Fatalf("expected worst-case estimate 2400 microUSD ($0.0024), got %v", st.CostUSD)
	}
	if len(sources) != 2 {
		t.Fatalf("expected 1 post + 1 comment, got %d", len(sources))
	}
}

func TestMonidRedditFallsBackToDDGWhenMonidUnavailable(t *testing.T) {
	monidSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret-token-leak-check down", http.StatusForbidden)
	}))
	defer monidSrv.Close()

	ddgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<div class="result"><a class="result__a" href="https://www.reddit.com/r/developersIndia/comments/1abc/test/">Test Thread</a><a class="result__snippet">Helpful snippet</a></div>`))
	}))
	defer ddgSrv.Close()

	mc := NewMonidClient(monidSrv.URL, "secret-token-leak-check", monidSrv.Client())
	adapter := NewMonidRedditAdapter(config.Default().Adapters, mc, ddgSrv.Client())
	adapter.FallbackBaseURL = ddgSrv.URL
	adapter.PaidFallbackEnabled = false

	var sources []model.Source
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "striver"}, model.DefaultModeLimits(model.ModeQuick), func(ev model.AdapterEvent) {
		if ev.Source != nil {
			sources = append(sources, *ev.Source)
		}
	})
	if err != nil {
		t.Fatalf("expected DDG fallback success, got %v", err)
	}
	if st.AdapterBackend != ddgRedditFallback || st.State != model.ProviderPartial || len(sources) != 1 {
		t.Fatalf("unexpected DDG fallback result: status=%+v sources=%d", st, len(sources))
	}
	if st.DegradedReason != nil && strings.Contains(*st.DegradedReason, "secret-token-leak-check") {
		t.Fatal("API key leaked into status")
	}
}

func TestMonidXSearchRepliesAndSecretRedaction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		ep, _ := req["endpoint"].(string)
		if r.URL.Path == "/v1/inspect" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"input": map[string]any{
					"body": map[string]any{
						"properties": map[string]any{
							"query":    map[string]any{"type": "string"},
							"tweet_id": map[string]any{"type": "string"},
							"limit":    map[string]any{"type": "integer"},
						},
					},
				},
			})
			return
		}
		if ep == "/free/x/search" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tweets": []map[string]any{
					{
						"id":       "1234567890",
						"username": "dev",
						"text":     "Bubble Tea v1 feels super clean.",
						"likes":    50,
					},
				},
			})
			return
		}
		if ep == "/free/x/replies" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"replies": []map[string]any{
					{
						"id":   "1234567891",
						"text": "Especially on pure black terminals.",
					},
				},
			})
			return
		}
		http.Error(w, "unknown", http.StatusNotFound)
	}))
	defer srv.Close()

	mc := NewMonidClient(srv.URL, "monid-secret-abc", srv.Client())
	adapter := NewMonidXAdapter(config.Default().Adapters, mc, srv.Client())
	limits := model.DefaultModeLimits(model.ModeDeep)

	var sources []model.Source
	st, err := adapter.Search(context.Background(), model.SearchRequest{Query: "bubble tea"}, limits, func(ev model.AdapterEvent) {
		if ev.Source != nil {
			sources = append(sources, *ev.Source)
		}
	})
	if err != nil {
		t.Fatalf("X search error: %v", err)
	}
	if st.State != model.ProviderOK || st.AdapterBackend != "monid:sft" || len(sources) != 2 {
		t.Fatalf("unexpected X result: status=%+v sources=%d", st, len(sources))
	}
	if sources[1].EvidenceKind != model.EvidenceKindXReply || sources[1].ParentProviderID == nil || *sources[1].ParentProviderID != "1234567890" {
		t.Fatalf("expected reply linked to 1234567890, got %+v", sources[1])
	}

	// Verify API key is redacted in error messages.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid key monid-secret-abc"))
	}))
	defer errSrv.Close()
	errClient := NewMonidClient(errSrv.URL, "monid-secret-abc", errSrv.Client())
	_, err = errClient.Inspect(context.Background(), "sft", "/free/x/search")
	if err == nil || strings.Contains(err.Error(), "monid-secret-abc") {
		t.Fatalf("expected redacted 401 error, got: %v", err)
	}
	if !IsBlockError(err) {
		t.Fatalf("expected 401 to classify as block error, got: %v", err)
	}
}

func TestBuildLiveRegistryAutoSelectsMonidWhenKeySet(t *testing.T) {
	cfg := config.Default()
	regNoKey := BuildLiveRegistry(cfg, nil)
	rAd, _ := regNoKey.Get(model.ProviderReddit)
	xAd, _ := regNoKey.Get(model.ProviderX)
	if rAd.Meta().Backend == "monid:sft" || xAd.Meta().Backend == "monid:sft" {
		t.Fatal("should not select monid without MONID_API_KEY")
	}

	cfg.SetMonidAPIKey("test-key-present")
	regWithKey := BuildLiveRegistry(cfg, nil)
	rAd, _ = regWithKey.Get(model.ProviderReddit)
	xAd, _ = regWithKey.Get(model.ProviderX)
	if rAd.Meta().Backend != "monid:sft" || xAd.Meta().Backend != "monid:sft" {
		t.Fatalf("expected monid:sft adapters when MONID_API_KEY set, got reddit=%s x=%s", rAd.Meta().Backend, xAd.Meta().Backend)
	}
}
