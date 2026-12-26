package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/ui"
)

type socialFixtureTransport struct{}

func (socialFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var payload string
	switch req.URL.Host {
	case "api.fxtwitter.com":
		payload = `{"tweet":{"id":"12345678","url":"https://x.com/alice/status/12345678","text":"hello","author":{"screen_name":"alice"}}}`
	case "oauth.reddit.com":
		payload = `{"data":{"children":[{"kind":"t3","data":{"id":"abc","subreddit_type":"public","permalink":"/r/go/comments/abc/title/","title":"Example","selftext":"body"}}]}}`
	default:
		return nil, fmt.Errorf("unexpected route %s", req.URL.Host)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
}

func TestSocialSearchThroughController(t *testing.T) {
	t.Setenv("REDDIT_ACCESS_TOKEN", "fixture")
	t.Setenv("REDDIT_USER_AGENT", "test-client")
	for _, tc := range []struct {
		provider model.Provider
		query    string
		display  bool
	}{
		{model.ProviderReddit, "Go CLI", true}, {model.ProviderX, "https://x.com/alice/status/12345678", true}, {model.ProviderReddit, "hidden", false},
	} {
		cfg := config.Default()
		cfg.Adapters.RedditBackend = config.RedditBackendOAuth
		cfg.Permissions = map[model.Provider]model.PermissionScope{tc.provider: {Collect: true, Display: tc.display}}
		c := newFusionControllerWithHooks(cfg, nil, false, nil, &http.Client{Transport: socialFixtureTransport{}}, nil, func(context.Context, config.Config) bool { return false })
		sink := &recordingSink{}
		err := c.Search(context.Background(), ui.SearchOptions{Query: tc.query, Providers: []model.Provider{tc.provider}, NoAI: true}, sink)
		if err != nil {
			t.Fatal(err)
		}
		state := c.State()
		if tc.display {
			if len(state.Sources) != 1 || state.Sources[0].Provider != tc.provider || state.Sources[0].ID == "" {
				t.Fatalf("missing %s source in final results: %+v", tc.provider, state.ProviderStatuses)
			}
		} else {
			if len(state.Sources) != 0 {
				t.Fatal("unapproved display")
			}
			for _, ev := range sink.events {
				if ev.Source != nil {
					t.Fatal("unapproved source streamed")
				}
			}
		}
	}
}
