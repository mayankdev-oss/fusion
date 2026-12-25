package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestRegistryCRUDAndOrder(t *testing.T) {
	reg := NewRegistry()
	if got := reg.AvailableProviders(); len(got) != 0 {
		t.Fatalf("expected empty registry, got %v", got)
	}

	demo := BuildDemoRegistry()
	gotProviders := demo.AvailableProviders()
	want := []model.Provider{
		model.ProviderGoogle,
		model.ProviderReddit,
		model.ProviderTopicTrends,
		model.ProviderX,
	}
	if len(gotProviders) != len(want) {
		t.Fatalf("AvailableProviders len = %d, want %d (%v)", len(gotProviders), len(want), gotProviders)
	}
	for i := range want {
		if gotProviders[i] != want[i] {
			t.Errorf("provider[%d] = %q, want %q", i, gotProviders[i], want[i])
		}
	}

	metas := demo.List()
	if len(metas) != 4 {
		t.Fatalf("List len = %d, want 4", len(metas))
	}
	for _, m := range metas {
		if m.Slug == "" || m.Backend == "" || m.Version == "" || !m.AvailabilityClass.Valid() {
			t.Errorf("incomplete AdapterMeta: %+v", m)
		}
	}

	// Registering nil adapter is ignored cleanly.
	reg.Register(model.ProviderReddit, nil)
	if _, ok := reg.Get(model.ProviderReddit); ok {
		t.Error("expected nil Register to be ignored")
	}
}

func TestRegistryAdapterSwapXBackend(t *testing.T) {
	nitterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
  <item>
    <title>Go TUI discussion</title>
    <description>Swapped backend works seamlessly.</description>
    <link>https://x.com/builder/status/1900000000000000201</link>
    <pubDate>Mon, 21 Dec 2026 10:00:00 GMT</pubDate>
  </item>
</channel></rss>`))
	}))
	defer nitterSrv.Close()

	reg := NewRegistry()
	req := model.SearchRequest{Query: "Go TUI", Mode: model.ModeQuick, TimeRange: model.TimeRangeMonth}
	limits := model.DefaultModeLimits(model.ModeQuick)

	// Start with fxtwitter (no Nitter) -> unsupported_by_config.
	fxCfg := config.Default().Adapters
	fxCfg.XBackend = config.XBackendFxTwitter
	fxCfg.XNitterURL = ""
	reg.Register(model.ProviderX, NewXLocalAdapter(fxCfg, nitterSrv.Client()))

	adapter, ok := reg.Get(model.ProviderX)
	if !ok {
		t.Fatal("expected X adapter registered")
	}
	st1, err := adapter.Search(context.Background(), req, limits, nil)
	if err != nil {
		t.Fatalf("unexpected error on fxtwitter unsupported search: %v", err)
	}
	if st1.State != model.ProviderUnsupportedByConfig || st1.AdapterBackend != config.XBackendFxTwitter {
		t.Fatalf("got state=%s backend=%s, want unsupported_by_config/fxtwitter", st1.State, st1.AdapterBackend)
	}

	// Swap to self-hosted nitter through Registry (same interface, zero schema change).
	nitterCfg := config.Default().Adapters
	nitterCfg.XBackend = config.XBackendNitter
	nitterCfg.XNitterURL = nitterSrv.URL
	reg.Register(model.ProviderX, NewXLocalAdapter(nitterCfg, nitterSrv.Client()))

	adapter, _ = reg.Get(model.ProviderX)
	var sources []model.Source
	st2, err := adapter.Search(context.Background(), req, limits, func(ev model.AdapterEvent) {
		if ev.Source != nil {
			sources = append(sources, *ev.Source)
		}
	})
	if err != nil {
		t.Fatalf("unexpected error on nitter search: %v", err)
	}
	if st2.State != model.ProviderOK || st2.AdapterBackend != config.XBackendNitter || len(sources) != 1 {
		t.Fatalf("got state=%s backend=%s sources=%d, want ok/nitter/1", st2.State, st2.AdapterBackend, len(sources))
	}
	if sources[0].AvailabilityClass != model.AvailabilityBestEffort || sources[0].AdapterSlug != xLocalSlug {
		t.Fatalf("unexpected source metadata: %+v", sources[0])
	}

	// Swap back to fxtwitter cleanly.
	reg.Register(model.ProviderX, NewXLocalAdapter(fxCfg, nitterSrv.Client()))
	adapter, _ = reg.Get(model.ProviderX)
	if adapter.Meta().Backend != config.XBackendFxTwitter {
		t.Fatalf("expected swap back to fxtwitter, got %s", adapter.Meta().Backend)
	}
}

func TestDefaultManifestAndLiveRegistry(t *testing.T) {
	manifest := DefaultManifest()
	if len(manifest) != 4 {
		t.Fatalf("manifest len = %d, want 4", len(manifest))
	}
	seen := map[string]bool{}
	for _, entry := range manifest {
		if entry.AdapterSlug == "" || entry.Version == "" || !entry.AvailabilityClass.Valid() {
			t.Errorf("invalid manifest entry: %+v", entry)
		}
		if entry.Permissions.Cache || entry.Permissions.InferenceGroq {
			t.Errorf("live manifest entry %q should default Cache and InferenceGroq to false", entry.AdapterSlug)
		}
		seen[entry.AdapterSlug] = true
	}
	for _, slug := range []string{"searxng", "reddit_local", "x_local", "trends_local"} {
		if !seen[slug] {
			t.Errorf("missing manifest entry %q", slug)
		}
	}

	reg := BuildLiveRegistry(config.Default(), nil)
	if len(reg.AvailableProviders()) != 4 {
		t.Fatalf("BuildLiveRegistry expected 4 providers, got %v", reg.AvailableProviders())
	}
}

func TestTypedAdapterErrorClassification(t *testing.T) {
	blockErr := &TypedAdapterError{Code: "403", Message: "forbidden", Block: true, Retryable: true}
	if !IsBlockError(blockErr) {
		t.Error("expected IsBlockError(403) = true")
	}
	if IsRetryableError(blockErr) {
		t.Error("block error must never be retryable (BR-8)")
	}

	transientErr := &TypedAdapterError{Code: "http_503", Message: "upstream unavailable", Retryable: true}
	if IsBlockError(transientErr) {
		t.Error("expected IsBlockError(503) = false")
	}
	if !IsRetryableError(transientErr) {
		t.Error("expected IsRetryableError(503) = true")
	}

	plain := errors.New("other")
	if IsBlockError(plain) || IsRetryableError(plain) {
		t.Error("plain error should be neither block nor retryable")
	}
}
