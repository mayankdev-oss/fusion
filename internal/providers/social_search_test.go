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

type socialTransport func(*http.Request) (*http.Response, error)

func (f socialTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOAuthRedditSearch(t *testing.T) {
	t.Setenv("REDDIT_ACCESS_TOKEN", "")
	t.Setenv("REDDIT_USER_AGENT", "test-client")
	cfg := config.Default()
	cfg.Adapters.RedditBackend = config.RedditBackendOAuth
	cfg.Permissions = map[model.Provider]model.PermissionScope{}
	calls, code := 0, 200
	client := &http.Client{Transport: socialTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if r.URL.Scheme != "https" || r.URL.Host != "oauth.reddit.com" || r.URL.Path != "/search" || q.Get("q") != "go & cli" || q.Get("t") != "week" || q.Get("limit") != "25" || r.Header.Get("Authorization") != "Bearer test-secret" || r.UserAgent() != "test-client" {
			t.Fatal("incorrect request")
		}
		body := `{"data":{"children":[{"kind":"t3","data":{"id":"abc","subreddit_type":"public","permalink":"/r/go/comments/abc/title/","title":"Example","selftext":"post body"}},{"kind":"t3","data":{"id":"def","subreddit_type":"private","permalink":"/r/go/comments/def/title/","title":"Secret"}}]}}`
		h := make(http.Header)
		if code != 200 {
			body = "test-secret"
			h.Set("Location", "https://example.org/redirect")
		}
		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	var sources []model.Source
	search := func() (model.ProviderStatus, error) {
		a, _ := BuildLiveRegistry(cfg, client).Get(model.ProviderReddit)
		if a.Meta().SupportsThreadEnrich || a.Meta().Backend != "oauth" {
			t.Fatal("wrong capabilities")
		}
		return a.Search(context.Background(), model.SearchRequest{Query: "go & cli", TimeRange: model.TimeRangeWeek}, model.ModeLimits{RedditDistinctPosts: 100}, func(ev model.AdapterEvent) {
			if ev.Source != nil {
				sources = append(sources, *ev.Source)
			}
		})
	}
	for _, collect := range []bool{false, true} {
		cfg.Permissions[model.ProviderReddit] = model.PermissionScope{Collect: collect, Display: true}
		if !collect {
			t.Setenv("REDDIT_ACCESS_TOKEN", "test-secret")
		} else {
			t.Setenv("REDDIT_ACCESS_TOKEN", "")
		}
		if st, err := search(); err != nil || st.State != model.ProviderUnsupportedByConfig || calls != 0 {
			t.Fatal("missing authorization must not issue request")
		}
	}
	t.Setenv("REDDIT_ACCESS_TOKEN", "test-secret")
	st, err := search()
	if err != nil || st.ResultCount != 1 || st.SkippedCount != 1 || len(sources) != 1 || sources[0].CanonicalURL != "https://www.reddit.com/r/go/comments/abc/title/" || sources[0].PermissionScope.Cache {
		t.Fatalf("bad response %+v %v %+v", st, err, sources)
	}
	for _, code = range []int{401, 403, 429, 302} {
		prev := calls
		st, err = search()
		if err == nil || calls != prev+1 || st.State != model.ProviderDegraded || strings.Contains(err.Error(), "test-secret") || (code != 302 && !IsBlockError(err)) {
			t.Fatalf("unexpected HTTP %d handling: %v", code, err)
		}
	}
}

func TestXExactLinkOnly(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: socialTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.fxtwitter.com" || r.URL.Path != "/status/12345678" || r.URL.RawQuery != "" {
			t.Fatal("wrong lookup")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"tweet":{"id":"12345678","text":"hello","author":{"screen_name":"alice"}}}`))}, nil
	})}
	a := NewXLocalAdapter(config.Default().Adapters, client)
	for _, query := range []string{"12345678", "https://x.com.invalid/alice/status/12345678", "search https://x.com/alice/status/12345678", "https://x.com@invalid.example/a/status/12345678", "cats"} {
		st, err := a.Search(context.Background(), model.SearchRequest{Query: query}, model.ModeLimits{}, nil)
		if err != nil || st.State != model.ProviderUnsupportedByConfig || calls != 0 {
			t.Fatalf("unexpected lookup %q", query)
		}
	}
	for _, query := range []string{"https://x.com/alice/status/12345678?s=20", "https://twitter.com/i/web/status/12345678"} {
		n := 0
		st, err := a.Search(context.Background(), model.SearchRequest{Query: query}, model.ModeLimits{}, func(ev model.AdapterEvent) {
			if ev.Source != nil && ev.Source.BodyExcerpt == "hello" {
				n++
			}
		})
		if err != nil || st.State != model.ProviderOK || st.ResultCount != 1 || n != 1 {
			t.Fatalf("no tweet: %+v %v", st, err)
		}
	}
}
