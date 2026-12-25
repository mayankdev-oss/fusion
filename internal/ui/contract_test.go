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

type stubController struct {
	state ViewState
}

func (s *stubController) State() ViewState                                           { return s.state }
func (s *stubController) Search(context.Context, SearchOptions, EventSink) error     { return nil }
func (s *stubController) Cancel()                                                    {}
func (s *stubController) Retry(context.Context, EventSink) error                     { return nil }
func (s *stubController) Export(context.Context, ExportOptions) (string, error)      { return "", nil }
func (s *stubController) TrendingNow(context.Context, string, int, bool) ([]model.TrendingNowItem, bool, error) {
	return nil, false, nil
}
func (s *stubController) Health(context.Context) ([]model.AdapterHealth, []model.AdapterManifestEntry, []model.SmokeTestRun, error) {
	return nil, nil, nil, nil
}
func (s *stubController) ReSynthGroq(context.Context, uuid.UUID, bool) (*model.Report, error) {
	return nil, nil
}

func TestRunReturnsTUIPendingReference(t *testing.T) {
	ctrl := &stubController{
		state: ViewState{
			Screen:          ScreenHome,
			Query:           "Go TUI frameworks",
			Mode:            model.ModeQuick,
			EstimatedCost:   model.ZeroUSD,
			CostState:       model.CostZeroLocal,
			DegradedBanners: []string{"reddit_local: degraded"},
			SourceCounts:    map[model.Provider]int{model.ProviderGoogle: 5},
		},
	}

	err := Run(context.Background(), ctrl)
	if !errors.Is(err, ErrTUIPendingReference) {
		t.Fatalf("expected ErrTUIPendingReference, got %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "visual reference") {
		t.Fatalf("expected error message to mention visual reference, got %q", err.Error())
	}

	sink := &stubEventSink{}
	status := model.ProviderStatus{Provider: model.ProviderGoogle, State: model.ProviderOK}
	sink.OnAdapterEvent(model.AdapterEvent{Status: &status})
	if len(sink.events) != 1 {
		t.Fatalf("expected 1 recorded event, got %d", len(sink.events))
	}
}
