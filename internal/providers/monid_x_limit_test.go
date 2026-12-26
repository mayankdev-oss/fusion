package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestMonidXSearchClampsLimitToTen(t *testing.T) {
	var seenLimit float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path == "/v1/inspect" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"input": map[string]any{
					"body": map[string]any{
						"properties": map[string]any{
							"query": map[string]any{"type": "string"},
							"limit": map[string]any{"type": "integer"},
						},
					},
				},
			})
			return
		}
		in := req["input"].(map[string]any)
		body := in["body"].(map[string]any)
		seenLimit, _ = body["limit"].(float64)
		_ = json.NewEncoder(w).Encode(map[string]any{"tweets": []any{}})
	}))
	defer srv.Close()

	mc := NewMonidClient(srv.URL, "key-x-limit", srv.Client())
	ad := NewMonidXAdapter(config.Default().Adapters, mc, srv.Client())
	limits := model.DefaultModeLimits(model.ModeDeep) // XItems = 50
	if _, err := ad.Search(context.Background(), model.SearchRequest{Query: "openai"}, limits, nil); err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if seenLimit != 10 {
		t.Fatalf("expected body.limit clamped to 10 for /free/x/search, got %v", seenLimit)
	}
}
