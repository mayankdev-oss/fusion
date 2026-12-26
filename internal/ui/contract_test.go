package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
)

type stubEventSink struct {
	events []model.AdapterEvent
}

func (s *stubEventSink) OnAdapterEvent(ev model.AdapterEvent) {
	s.events = append(s.events, ev)
}

type setupCall struct {
	backend model.InferenceBackend
	key     string
}

type stubController struct {
	state           ViewState
	searchCalls     int
	lastSearchOpts  SearchOptions
	cancelCalls     int
	retryCalls      int
	loadSearchCalls []uuid.UUID
	openURLCalls    []string
	doctorCalls     int
	groqCalls       int
	exportCalls     int
	setupCalls      []setupCall
	monidCalls      []string
	modeCalls       []model.Mode
	geoCalls        []string
	toggleCalls     []model.Provider
	saveSetupErr    error
	searchFn        func(ctx context.Context, opts SearchOptions, sink EventSink) error
}

func (s *stubController) State() ViewState { return s.state }
func (s *stubController) Search(ctx context.Context, opts SearchOptions, sink EventSink) error {
	s.searchCalls++
	s.lastSearchOpts = opts
	if s.searchFn != nil {
		return s.searchFn(ctx, opts, sink)
	}
	return nil
}
func (s *stubController) Cancel() { s.cancelCalls++ }
func (s *stubController) Retry(ctx context.Context, sink EventSink) error {
	s.retryCalls++
	if s.searchFn != nil {
		return s.searchFn(ctx, s.lastSearchOpts, sink)
	}
	return nil
}
func (s *stubController) Export(context.Context, ExportOptions) (string, error) {
	s.exportCalls++
	return "fusion-export.md", nil
}
func (s *stubController) TrendingNow(context.Context, string, int, bool) ([]model.TrendingNowItem, bool, error) {
	return s.state.TrendingNow, s.state.TrendsStale, nil
}
func (s *stubController) Health(context.Context) ([]model.AdapterHealth, []model.AdapterManifestEntry, []model.SmokeTestRun, error) {
	return s.state.AdapterHealth, s.state.Manifest, s.state.RecentSmokeTests, nil
}
func (s *stubController) ReSynthGroq(context.Context, uuid.UUID, bool) (*model.Report, error) {
	s.groqCalls++
	return s.state.Report, nil
}
func (s *stubController) LoadSearch(_ context.Context, id uuid.UUID) error {
	s.loadSearchCalls = append(s.loadSearchCalls, id)
	return nil
}
func (s *stubController) OpenURL(rawURL string) error {
	s.openURLCalls = append(s.openURLCalls, rawURL)
	return nil
}
func (s *stubController) RunDoctor(context.Context) error {
	s.doctorCalls++
	return nil
}
func (s *stubController) SaveSetup(_ context.Context, backend model.InferenceBackend, groqKey string) error {
	s.setupCalls = append(s.setupCalls, setupCall{backend: backend, key: groqKey})
	if s.saveSetupErr != nil {
		return s.saveSetupErr
	}
	s.state.NeedsSetup = false
	s.state.InferenceBackend = backend
	s.state.GroqEnabled = backend == model.InferenceGroq
	if strings.TrimSpace(groqKey) != "" {
		s.state.HasGroqKey = true
	}
	return nil
}
func (s *stubController) SaveBrowserlessKey(_ context.Context, key string, reuse bool) error {
	s.state.NeedsBrowserlessPrompt = false
	s.state.HasBrowserlessKey = key != "" || reuse
	return nil
}
func (s *stubController) SaveMonidKey(_ context.Context, apiKey string) error {
	s.monidCalls = append(s.monidCalls, apiKey)
	s.state.NeedsMonidPrompt = false
	if strings.TrimSpace(apiKey) != "" {
		s.state.HasMonidKey = true
	}
	return nil
}
func (s *stubController) SetMode(mode model.Mode) {
	s.modeCalls = append(s.modeCalls, mode)
	s.state.Mode = mode
}
func (s *stubController) SetGeo(geo string) {
	s.geoCalls = append(s.geoCalls, geo)
	s.state.Geo = geo
}
func (s *stubController) ToggleProvider(p model.Provider) {
	s.toggleCalls = append(s.toggleCalls, p)
}

func TestRunRejectsNilController(t *testing.T) {
	err := Run(context.Background(), nil)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "nil") {
		t.Fatalf("expected nil controller error, got %v", err)
	}
	if !errors.Is(ErrTUIPendingReference, ErrTUIPendingReference) {
		t.Fatal("ErrTUIPendingReference must remain exported for compatibility")
	}

	sink := &stubEventSink{}
	status := model.ProviderStatus{Provider: model.ProviderGoogle, State: model.ProviderOK}
	sink.OnAdapterEvent(model.AdapterEvent{Status: &status})
	if len(sink.events) != 1 {
		t.Fatalf("expected 1 recorded event, got %d", len(sink.events))
	}
}
