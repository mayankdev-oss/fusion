package research

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

type mapAdapterLookup map[model.Provider]model.Adapter

func (m mapAdapterLookup) Get(p model.Provider) (model.Adapter, bool) {
	a, ok := m[p]
	return a, ok
}

type fakeAdapter struct {
	meta        model.AdapterMeta
	searchFn    func(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error)
	enrichFn    func(ctx context.Context, req model.SearchRequest, postURLs []string, maxCommentsPerPost, maxDepth int, emit func(model.AdapterEvent)) (model.ProviderStatus, error)
	mu          sync.Mutex
	searchCalls int
	enrichCalls int
	enrichedURLs []string
}

func (f *fakeAdapter) Meta() model.AdapterMeta { return f.meta }
func (f *fakeAdapter) HealthCheck(_ context.Context) (model.SmokeTestRun, error) {
	return model.SmokeTestRun{AdapterSlug: f.meta.Slug, Backend: f.meta.Backend, Result: "ok"}, nil
}
func (f *fakeAdapter) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	f.mu.Lock()
	f.searchCalls++
	f.mu.Unlock()
	return f.searchFn(ctx, req, limits, emit)
}
func (f *fakeAdapter) EnrichThreads(ctx context.Context, req model.SearchRequest, postURLs []string, maxCommentsPerPost, maxDepth int, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	f.mu.Lock()
	f.enrichCalls++
	f.enrichedURLs = append([]string(nil), postURLs...)
	f.mu.Unlock()
	if f.enrichFn == nil {
		return model.ProviderStatus{State: model.ProviderOK}, nil
	}
	return f.enrichFn(ctx, req, postURLs, maxCommentsPerPost, maxDepth, emit)
}

type fakeHealthGate struct {
	mu           sync.Mutex
	allowMap     map[string]bool
	openRecorded []string
	okRecorded   []string
}

func (g *fakeHealthGate) Allow(slug, backend string, _ time.Time) (bool, model.CircuitState, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok, exists := g.allowMap[slug]; exists && !ok {
		return false, model.CircuitOpen, "circuit open after repeated 403"
	}
	return true, model.CircuitClosed, ""
}
func (g *fakeHealthGate) RecordSuccess(slug, _ string, _ time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.okRecorded = append(g.okRecorded, slug)
	return nil
}
func (g *fakeHealthGate) RecordFailure(slug, backend, errCode string, openImmediately bool, _ time.Time) (model.AdapterHealth, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	state := model.CircuitClosed
	if openImmediately {
		state = model.CircuitOpen
		g.openRecorded = append(g.openRecorded, slug+":"+errCode)
	}
	return model.AdapterHealth{AdapterSlug: slug, Backend: backend, CircuitState: state}, nil
}

type fakeSpendRecorder struct {
	mu          sync.Mutex
	localZeros  int
	reserved    model.MicroUSD
	reconciled  []string
	reserveErr  error
	lastActual  *model.MicroUSD
	lastStatus  string
}

func (s *fakeSpendRecorder) RecordLocalZero(_, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localZeros++
	return nil
}
func (s *fakeSpendRecorder) Reserve(_ context.Context, _, _ string, estimate, softLimit model.MicroUSD) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reserveErr != nil {
		return "", s.reserveErr
	}
	if estimate > softLimit {
		return "", errors.New("over soft limit")
	}
	s.reserved = estimate
	return "res-123", nil
}
func (s *fakeSpendRecorder) Reconcile(id string, actual *model.MicroUSD, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reconciled = append(s.reconciled, id)
	s.lastActual = actual
	s.lastStatus = status
	return nil
}

func TestOrchestratorPartialFailureCircuitOpenAndNoRetryOn403(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	// Reddit returns 403 -> MUST NOT retry and MUST open circuit immediately.
	reddit := &fakeAdapter{
		meta: model.AdapterMeta{Slug: "reddit_local", Provider: model.ProviderReddit, Backend: "reddrix:adaptive", AvailabilityClass: model.AvailabilityBestEffort},
		searchFn: func(_ context.Context, _ model.SearchRequest, _ model.ModeLimits, _ func(model.AdapterEvent)) (model.ProviderStatus, error) {
			return model.ProviderStatus{State: model.ProviderDegraded}, errors.New("HTTP 403 forbidden")
		},
	}

	// X is circuit-open -> skipped cleanly!
	xAd := &fakeAdapter{
		meta: model.AdapterMeta{Slug: "x_local", Provider: model.ProviderX, Backend: "fxtwitter", AvailabilityClass: model.AvailabilityBestEffort},
		searchFn: func(_ context.Context, _ model.SearchRequest, _ model.ModeLimits, _ func(model.AdapterEvent)) (model.ProviderStatus, error) {
			t.Fatal("circuit-open X adapter must not be invoked")
			return model.ProviderStatus{}, nil
		},
	}

	// Google fails transiently with 503 once, then succeeds on retry!
	googleAttempts := 0
	google := &fakeAdapter{
		meta: model.AdapterMeta{Slug: "searxng", Provider: model.ProviderGoogle, Backend: "searxng:json", AvailabilityClass: model.AvailabilityReliable},
		searchFn: func(_ context.Context, _ model.SearchRequest, _ model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
			googleAttempts++
			if googleAttempts == 1 {
				return model.ProviderStatus{State: model.ProviderFailed}, errors.New("HTTP 503 service unavailable")
			}
			src := model.Source{
				Provider:          model.ProviderGoogle,
				AdapterSlug:       "searxng",
				AdapterBackend:    "searxng:json",
				AvailabilityClass: model.AvailabilityReliable,
				CanonicalURL:      "https://example.com/go-tui",
				Title:             strPtr("Go TUI"),
				BodyExcerpt:       "Reliable search snippet.",
				RetrievedAt:       now,
				EvidenceKind:      model.EvidenceKindSERPSnippet,
				EvidenceLabel:     model.EvidenceSearchSnippet,
				PermissionScope:   security.DemoPermissionScope(),
			}
			emit(model.AdapterEvent{Source: &src})
			return model.ProviderStatus{State: model.ProviderOK, ResultCount: 1}, nil
		},
	}

	health := &fakeHealthGate{allowMap: map[string]bool{"x_local": false}}
	spend := &fakeSpendRecorder{}

	var events []model.AdapterEvent
	var evMu sync.Mutex

	orch := NewOrchestrator(OrchestratorOptions{
		Adapters: mapAdapterLookup{
			model.ProviderReddit: reddit,
			model.ProviderX:      xAd,
			model.ProviderGoogle: google,
		},
		Health: health,
		Spend:  spend,
		Policy: security.NewPolicy(nil, true),
		LLM:    StubLocalClient{},
		Sleep:  func(_ context.Context, _ time.Duration) error { return nil },
		Now:    func() time.Time { return now },
		OnEvent: func(ev model.AdapterEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})

	cfg := config.Default()
	plan, err := Plan(model.SearchRequest{
		Query:     "go tui",
		Mode:      model.ModeQuick,
		Providers: []model.Provider{model.ProviderReddit, model.ProviderX, model.ProviderGoogle},
		AIEnabled: true,
	}, cfg, security.NewPolicy(nil, true))
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	res, err := orch.Run(context.Background(), plan)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	if reddit.searchCalls != 1 {
		t.Fatalf("expected NO retry on 403, got %d calls", reddit.searchCalls)
	}
	if len(health.openRecorded) != 1 {
		t.Fatalf("expected circuit opened immediately on 403, got %v", health.openRecorded)
	}
	if xAd.searchCalls != 0 {
		t.Fatalf("expected circuit-open X skipped, got %d calls", xAd.searchCalls)
	}
	if google.searchCalls != 2 {
		t.Fatalf("expected 1 retry on transient 503 for google, got %d calls", google.searchCalls)
	}
	if len(res.Snapshot.SourceIDs) != 1 || res.Snapshot.SourceIDs[0] != "W1" {
		t.Fatalf("expected partial google evidence W1 preserved, got %v", res.Snapshot.SourceIDs)
	}
	if len(res.Snapshot.DegradedProviders) < 2 {
		t.Fatalf("expected reddit & x in degraded_providers, got %v", res.Snapshot.DegradedProviders)
	}
	if res.Report == nil || res.SynthesisErr != nil {
		t.Fatalf("expected local demo report generated, err=%v", res.SynthesisErr)
	}
	if spend.localZeros != 1 {
		t.Fatalf("expected local $0.00 recorded once, got %d", spend.localZeros)
	}
	if len(events) == 0 {
		t.Fatal("expected incremental AdapterEvents streamed via OnEvent")
	}
}

func TestOrchestratorDeepEnrichmentAndDeadlineCancel(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	reddit := &fakeAdapter{
		meta: model.AdapterMeta{
			Slug:                 "reddit_local",
			Provider:             model.ProviderReddit,
			Backend:              "reddrix:adaptive",
			AvailabilityClass:    model.AvailabilityBestEffort,
			SupportsThreadEnrich: true,
		},
		searchFn: func(_ context.Context, _ model.SearchRequest, _ model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
			for i := 1; i <= 7; i++ {
				src := model.Source{
					Provider:          model.ProviderReddit,
					AdapterSlug:       "reddit_local",
					AdapterBackend:    "reddrix:adaptive",
					AvailabilityClass: model.AvailabilityBestEffort,
					ProviderItemID:    strPtr("p" + string(rune('0'+i))),
					CanonicalURL:      "https://reddit.com/r/go/comments/p" + string(rune('0'+i)),
					Title:             strPtr("go tui post"),
					BodyExcerpt:       "experience",
					ProviderRank:      intPtr(i),
					RetrievedAt:       now,
					EvidenceKind:      model.EvidenceKindRedditPost,
					EvidenceLabel:     model.EvidenceCommunityAnecdote,
					PermissionScope:   security.DemoPermissionScope(),
				}
				emit(model.AdapterEvent{Source: &src})
			}
			return model.ProviderStatus{State: model.ProviderOK, ResultCount: 7}, nil
		},
		enrichFn: func(_ context.Context, _ model.SearchRequest, urls []string, _, _ int, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
			c := model.Source{
				Provider:          model.ProviderReddit,
				AdapterSlug:       "reddit_local",
				AdapterBackend:    "reddrix:adaptive",
				AvailabilityClass: model.AvailabilityBestEffort,
				ProviderItemID:    strPtr("c_enriched"),
				ParentProviderID:  strPtr("p1"),
				RootProviderID:    strPtr("p1"),
				CanonicalURL:      urls[0],
				BodyExcerpt:       "Enriched comment reply.",
				RetrievedAt:       now,
				EvidenceKind:      model.EvidenceKindRedditComment,
				EvidenceLabel:     model.EvidenceCommunityAnecdote,
				PermissionScope:   security.DemoPermissionScope(),
			}
			emit(model.AdapterEvent{Source: &c})
			return model.ProviderStatus{State: model.ProviderOK, ResultCount: 1}, nil
		},
	}

	orch := NewOrchestrator(OrchestratorOptions{
		Adapters: mapAdapterLookup{model.ProviderReddit: reddit},
		Policy:   security.NewPolicy(nil, true),
		Now:      func() time.Time { return now },
	})
	plan, err := Plan(model.SearchRequest{
		Query:     "go tui",
		Mode:      model.ModeDeep,
		Providers: []model.Provider{model.ProviderReddit},
	}, config.Default(), security.NewPolicy(nil, true))
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	res, err := orch.Run(context.Background(), plan)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if reddit.enrichCalls != 1 {
		t.Fatalf("expected 1 enrichment stage call, got %d", reddit.enrichCalls)
	}
	if len(reddit.enrichedURLs) != 5 {
		t.Fatalf("expected Deep enrichment capped at 5 posts, got %d", len(reddit.enrichedURLs))
	}
	if len(res.Edges) == 0 {
		t.Fatal("expected SourceEdge built for enriched comment")
	}

	// Cancel context immediately -> orchestrator returns cleanly with cancelled status.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	resCancel, err := orch.Run(cancelledCtx, plan)
	if err != nil {
		t.Fatalf("expected graceful partial result on cancel, got err: %v", err)
	}
	if len(resCancel.ProviderStatuses) == 0 || resCancel.ProviderStatuses[0].State != model.ProviderCancelled {
		t.Fatalf("expected cancelled provider status, got %+v", resCancel.ProviderStatuses)
	}
}

func TestReSynthesizeGroqFrozenSnapshotAndSpendReconciliation(t *testing.T) {
	snap, byID := sampleSnapshotForSynthesis()
	// Make sure sources permit Groq for this test.
	for id, s := range byID {
		s.PermissionScope.InferenceGroq = true
		byID[id] = s
	}
	for i := range snap.SourcesForModel {
		snap.SourcesForModel[i].PermissionScope.InferenceGroq = true
	}

	// Adapter must NEVER be called during ReSynthesizeGroq (BR-10).
	noFetch := &fakeAdapter{
		meta: model.AdapterMeta{Slug: "searxng", Provider: model.ProviderGoogle, Backend: "searxng:json"},
		searchFn: func(_ context.Context, _ model.SearchRequest, _ model.ModeLimits, _ func(model.AdapterEvent)) (model.ProviderStatus, error) {
			t.Fatal("ReSynthesizeGroq must NEVER re-fetch adapters")
			return model.ProviderStatus{}, nil
		},
	}

	spend := &fakeSpendRecorder{}
	orch := NewOrchestrator(OrchestratorOptions{
		Adapters: mapAdapterLookup{model.ProviderGoogle: noFetch},
		Spend:    spend,
		Policy: security.NewPolicy(map[model.Provider]model.PermissionScope{
			model.ProviderGoogle:      {Collect: true, Display: true, InferenceLocal: true, InferenceGroq: true, Export: true},
			model.ProviderTopicTrends: {Collect: true, Display: true, InferenceLocal: true, InferenceGroq: true, Export: true},
		}, false),
	})

	cfg := config.Default()
	validJSON := `{
		"short_answer": {"text": "Bubble Tea uses Elm architecture.", "citation_ids": ["W1"]},
		"findings": [{"text": "Docs describe Elm architecture.", "citation_ids": ["W1"]}],
		"disagreements": [{"text": "No disagreement observed in the retrieved sample.", "citation_ids": []}],
		"trend_context": {"text": "Normalized relative interest only.", "citation_ids": ["T1"], "status": "available"},
		"limitations": ["Reddit skipped (circuit open)."],
		"conclusion": {"text": "Evaluate further with live Reddit data.", "citation_ids": ["W1"]},
		"coverage": "limited",
		"insufficient_evidence": false
	}`
	actualCost := model.MicroUSD(420)
	groqMock := &mockLLM{
		name:      "groq",
		backend:   model.InferenceGroq,
		modelName: "openai/gpt-oss-20b",
		responses: []LLMResponse{{Text: validJSON, Model: "openai/gpt-oss-20b", ActualCostUSD: &actualCost}},
	}

	// Refused when groq_enabled=false.
	if _, err := orch.ReSynthesizeGroq(context.Background(), snap, byID, groqMock, cfg, true, model.MicroUSD(1000)); err == nil {
		t.Fatal("expected error when groq_enabled=false")
	}

	cfg.Inference.GroqEnabled = true
	cfg.SetGroqAPIKey("gsk_test_key_1234567890")

	// Refused when confirmed=false.
	if _, err := orch.ReSynthesizeGroq(context.Background(), snap, byID, groqMock, cfg, false, model.MicroUSD(1000)); err == nil {
		t.Fatal("expected error when confirmed=false")
	}

	// Succeeds when explicitly confirmed + enabled + key present.
	res, err := orch.ReSynthesizeGroq(context.Background(), snap, byID, groqMock, cfg, true, model.MicroUSD(1000))
	if err != nil {
		t.Fatalf("expected ReSynthesizeGroq success, got %v", err)
	}
	if res.Backend != model.InferenceGroq {
		t.Fatalf("expected groq backend, got %s", res.Backend)
	}
	if len(spend.reconciled) != 1 || spend.lastStatus != string(model.CostReconciled) {
		t.Fatalf("expected spend reconciled, got %+v", spend)
	}
	if spend.lastActual == nil || *spend.lastActual != actualCost {
		t.Fatalf("expected actual cost %d reconciled, got %v", actualCost, spend.lastActual)
	}
	if noFetch.searchCalls != 0 {
		t.Fatalf("expected zero adapter calls, got %d", noFetch.searchCalls)
	}

	// Missing usage receipt on Groq must reconcile as "unknown" with nil actual (never $0.00).
	groqNoReceipt := &mockLLM{
		name:      "groq",
		backend:   model.InferenceGroq,
		modelName: "openai/gpt-oss-20b",
		responses: []LLMResponse{{Text: validJSON, Model: "openai/gpt-oss-20b", ActualCostUSD: nil}},
	}
	if _, err := orch.ReSynthesizeGroq(context.Background(), snap, byID, groqNoReceipt, cfg, true, model.MicroUSD(1000)); err != nil {
		t.Fatalf("expected ReSynthesizeGroq no-receipt success, got %v", err)
	}
	if spend.lastStatus != string(model.CostUnknown) || spend.lastActual != nil {
		t.Fatalf("expected unknown status and nil actual when receipt missing, got status=%q actual=%v", spend.lastStatus, spend.lastActual)
	}
}

func TestOrchestratorRejectsAutoGroqFallback(t *testing.T) {
	orch := NewOrchestrator(OrchestratorOptions{
		Adapters: mapAdapterLookup{
			model.ProviderGoogle: &fakeAdapter{
				meta: model.AdapterMeta{Slug: "searxng", Provider: model.ProviderGoogle, Backend: "searxng:json", AvailabilityClass: model.AvailabilityReliable},
				searchFn: func(_ context.Context, _ model.SearchRequest, _ model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
					src := model.Source{
						Provider:          model.ProviderGoogle,
						AdapterSlug:       "searxng",
						AdapterBackend:    "searxng:json",
						AvailabilityClass: model.AvailabilityReliable,
						CanonicalURL:      "https://example.com",
						BodyExcerpt:       "ok",
						RetrievedAt:       time.Now().UTC(),
						EvidenceKind:      model.EvidenceKindSERPSnippet,
						EvidenceLabel:     model.EvidenceSearchSnippet,
						PermissionScope:   security.DemoPermissionScope(),
					}
					emit(model.AdapterEvent{Source: &src})
					return model.ProviderStatus{State: model.ProviderOK, ResultCount: 1}, nil
				},
			},
		},
		LLM: &mockLLM{name: "groq", backend: model.InferenceGroq, modelName: "openai/gpt-oss-20b"},
		// GroqConfirmed intentionally false!
	})

	plan, err := Plan(model.SearchRequest{
		Query:     "go tui",
		Providers: []model.Provider{model.ProviderGoogle},
		AIEnabled: true,
	}, config.Default(), security.NewPolicy(nil, true))
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	res, err := orch.Run(context.Background(), plan)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.SynthesisErr == nil {
		t.Fatal("expected unconfirmed Groq synthesis refused")
	}
	if res.Report != nil {
		t.Fatal("expected nil report when Groq refused")
	}
}

var _ = uuid.Nil
