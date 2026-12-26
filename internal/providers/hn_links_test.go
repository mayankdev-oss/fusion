package providers

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestIndexedPostDiscovery(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.RedditBackend = config.SocialBackendHNLinks
	cfg.Adapters.XBackend = config.SocialBackendHNLinks
	scope := model.PermissionScope{Collect: true, Display: true}
	cfg.Permissions = map[model.Provider]model.PermissionScope{model.ProviderReddit: scope, model.ProviderX: scope}
	calls := 0
	code := 200
	client := &http.Client{Transport: socialTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if r.URL.Host != "hn.algolia.com" || r.Header.Get("Authorization") != "" || q.Get("tags") != "story" || !strings.HasSuffix(q.Get("query"), " C++ & Linux") || !strings.HasPrefix(q.Get("numericFilters"), "created_at_i>=") {
			t.Fatalf("bad query %s", r.URL)
		}
		body := `{"hits":[
 {"title":"One","url":"https://old.reddit.com/r/linux/comments/abc/topic/?utm_source=bad","created_at_i":2100000000},
 {"title":"Duplicate","url":"https://reddit.com/r/linux/comments/abc/","created_at_i":2100000000},
 {"title":"Expired","url":"https://reddit.com/r/linux/comments/def/","created_at_i":1},
 {"title":"Impostor","url":"https://reddit.com.attacker.invalid/r/linux/comments/def/","created_at_i":2100000000},
 {"title":"X post","url":"https://twitter.com/alice/status/12345678?s=10","created_at_i":2100000000},
 {"title":"X profile","url":"https://x.com/alice","created_at_i":2100000000}
 ]}`
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	req := model.SearchRequest{Query: "C++ & Linux", TimeRange: model.TimeRangeMonth}
	for p, want := range map[model.Provider]string{model.ProviderX: "https://x.com/alice/status/12345678", model.ProviderReddit: "https://www.reddit.com/r/linux/comments/abc/"} {
		a, _ := BuildLiveRegistry(cfg, client).Get(p)
		var got []model.Source
		st, err := a.Search(context.Background(), req, model.ModeLimits{}, func(ev model.AdapterEvent) {
			if ev.Source != nil {
				got = append(got, *ev.Source)
			}
		})
		if err != nil || st.ResultCount != 1 || len(got) != 1 || got[0].CanonicalURL != want || got[0].PermissionScope != scope || got[0].EvidenceKind != model.EvidenceKindSERPSnippet || got[0].PublishedAt != nil {
			t.Fatalf("unexpected %s results %+v %v", p, got, err)
		}
	}
	code = 429
	calls = 0
	a, _ := BuildLiveRegistry(cfg, client).Get(model.ProviderX)
	if _, err := a.Search(context.Background(), req, model.ModeLimits{}, nil); !IsBlockError(err) || calls != 1 {
		t.Fatal("retry or fallback on block")
	}
	cfg.Permissions = nil
	a, _ = BuildLiveRegistry(cfg, client).Get(model.ProviderX)
	if st, _ := a.Search(context.Background(), req, model.ModeLimits{}, nil); st.State != model.ProviderDisabled || calls != 1 {
		t.Fatal("implicit collection without permission")
	}
}
