package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestGoogleAIIndependentOfMonid(t *testing.T) {
	cfg := config.Default()
	cfg.SetMonidAPIKey("monid-fixture")
	web, _ := BuildLiveRegistry(cfg, nil).Get(model.ProviderGoogle)
	if _, ok := web.(*SearXNGAdapter); !ok {
		t.Fatal("Monid alone must not activate Google AI")
	}
	cfg.SetBrowserlessAPIKey("browserless-fixture")
	cfg.Permissions = map[model.Provider]model.PermissionScope{model.ProviderGoogle: {Collect: true, Display: true}}
	reg := BuildLiveRegistry(cfg, nil)
	web, _ = reg.Get(model.ProviderGoogle)
	a := web.(*googleAIMode)
	for _, p := range []model.Provider{model.ProviderReddit, model.ProviderX} {
		social, _ := reg.Get(p)
		if social.Meta().Backend != "monid:sft" {
			t.Fatal("web provider changed social backend")
		}
	}
	calls := 0
	a.run = func(_ context.Context, in map[string]any) (aiModeResponse, error) {
		if in["check"] == true {
			if len(in) != 1 {
				t.Fatal("health check must not include credentials")
			}
			return aiModeResponse{Ready: true}, nil
		}
		calls++
		if in["key"] != "browserless-fixture" || in["query"] != "test" || in["lang"] != "en" {
			t.Fatal("wrong request")
		}
		var out aiModeResponse
		err := json.Unmarshal([]byte(`{"text":"Example browserless-fixture","citations":[{"title":"First","url":"https://example.com/story"},{"title":"Duplicate","url":"https://example.com/story"},{"title":"unsafe","url":"javascript:alert(1)"}]}`), &out)
		return out, err
	}
	if _, err := a.HealthCheck(context.Background()); err != nil || calls != 0 {
		t.Fatal("unexpected health request")
	}
	var sources []model.Source
	st, err := a.Search(context.Background(), model.SearchRequest{Query: "test", Locale: "en-US"}, model.ModeLimits{}, func(ev model.AdapterEvent) {
		if ev.Source != nil {
			sources = append(sources, *ev.Source)
		}
	})
	if err != nil || st.ResultCount != 2 || len(sources) != 2 || calls != 1 || st.CostState != model.CostUnknown {
		t.Fatalf("bad result %+v %v", st, err)
	}
	if !sources[0].IsGoogleAIAnswer() || sources[1].IsGoogleAIAnswer() || strings.Contains(sources[0].BodyExcerpt, "browserless-fixture") || sources[0].PermissionScope.Cache {
		t.Fatal("answer identity, redaction or scope failure")
	}
}

func TestPythonFailureFallsBackOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || strings.Contains(r.URL.String(), "secret") {
			t.Error("credential forwarded to fallback")
		}
		_, _ = w.Write([]byte(`{"results":[{"url":"https://example.org/","title":"web","content":"example document","engine":"mwmbl"}]}`))
	}))
	defer srv.Close()
	cfg := config.Default()
	cfg.Adapters.SearXNGURL = srv.URL
	cfg.SetBrowserlessAPIKey("secret-fixture")
	web, _ := BuildLiveRegistry(cfg, srv.Client()).Get(model.ProviderGoogle)
	a := web.(*googleAIMode)
	a.run = func(context.Context, map[string]any) (aiModeResponse, error) {
		return aiModeResponse{}, errors.New("error secret-fixture")
	}
	count := 0
	st, err := a.Search(context.Background(), model.SearchRequest{Query: "test", TimeRange: model.TimeRangeAll}, model.ModeLimits{}, func(ev model.AdapterEvent) {
		if ev.Status != nil {
			count++
		}
	})
	if err != nil || st.State != model.ProviderPartial || st.ResultCount != 1 || count != 1 || st.DegradedReason == nil || strings.Contains(*st.DegradedReason, "secret-fixture") {
		t.Fatalf("bad fallback %+v %v", st, err)
	}
}

func TestGoogleAIPageText(t *testing.T) {
	const query = "what is google neon 2?"
	const header = "Skip to main contentAccessibility help\n\nAI ModeAllImagesVideosNewsMoreShoppingMapsBooksFlightsFinanceQuick SettingsSign in\n\nOpen sidebarNew threadSearch historyPersonalizationConnected Content AppsSettings\n\nAI Mode Conversation: " + query + "\n\nCopiedCopyEdit" + query + "\n\nSearching\n\n"
	const footer = "\n\nAI can make mistakes, so double-check responses\n\nA copy of this chat will be included.\n\nThanks for letting us know\n\nSign in to get more from AI ModeAccess past threads\n\nSkip to previous promptTranscribing...Add files\n\nWaiting...Speak nowListening...\n\nAI Mode response is ready"
	const answer = "An [Highlight start] example [Highlight end] answer.\n\nDetails\n\n- One\n- Two"
	const want = "An example answer.\n\nDetails\n\n- One\n- Two"
	a := googleAIMode{key: "test-credential"}
	for _, text := range []string{header + answer + footer, header + answer, answer + footer, want} {
		sources := a.sources(aiModeResponse{Text: text}, query, 10, time.Now())
		if len(sources) != 1 || sources[0].BodyExcerpt != want {
			t.Fatalf("answer changed: %+v", sources)
		}
	}
	for _, text := range []string{header + footer, "Searching…", header, "AI Mode response is ready"} {
		if len(a.sources(aiModeResponse{Text: text}, query, 10, time.Now())) != 0 {
			t.Fatal("accepted a page without an answer")
		}
	}
	const controls = "Searching for music\n\nSearching\n\nGoogle apps\n\nAI can make mistakes when summarizing.\n\n- Open sidebar"
	if got := CleanGoogleAIAnswer(controls, query); got != controls {
		t.Fatalf("lost real content: %q", got)
	}
}
