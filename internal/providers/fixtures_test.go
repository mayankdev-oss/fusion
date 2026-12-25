package providers

import (
	"context"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestDemoRegistryDefaultFixturesAllProviders(t *testing.T) {
	reg := BuildDemoRegistry()
	req := model.SearchRequest{
		Query:     "Go TUI frameworks",
		Mode:      model.ModeQuick,
		Geo:       "IN",
		TimeRange: model.TimeRangeMonth,
	}
	limits := model.DefaultModeLimits(model.ModeQuick)

	// Reddit: nested replies with one intentionally missing parent.
	reddit, _ := reg.Get(model.ProviderReddit)
	var redditSources []model.Source
	stR, err := reddit.Search(context.Background(), req, limits, func(ev model.AdapterEvent) {
		if ev.Source != nil {
			redditSources = append(redditSources, *ev.Source)
		}
	})
	if err != nil || stR.State != model.ProviderOK || len(redditSources) < 3 {
		t.Fatalf("unexpected reddit demo result: st=%+v err=%v len=%d", stR, err, len(redditSources))
	}
	presentIDs := map[string]bool{}
	for _, s := range redditSources {
		if s.ProviderItemID != nil {
			presentIDs[*s.ProviderItemID] = true
		}
		if !s.IsDemo {
			t.Errorf("expected IsDemo=true on fixture source %+v", s)
		}
	}
	foundMissingParent := false
	for _, s := range redditSources {
		if s.ParentProviderID != nil && !presentIDs[*s.ParentProviderID] {
			foundMissingParent = true
		}
	}
	if !foundMissingParent {
		t.Error("expected at least one Reddit demo comment with an intentionally missing parent")
	}

	// X: posts/replies with conversation IDs.
	xAdp, _ := reg.Get(model.ProviderX)
	var xSources []model.Source
	stX, err := xAdp.Search(context.Background(), req, limits, func(ev model.AdapterEvent) {
		if ev.Source != nil {
			xSources = append(xSources, *ev.Source)
		}
	})
	if err != nil || stX.State != model.ProviderOK || len(xSources) < 2 {
		t.Fatalf("unexpected X demo result: st=%+v err=%v len=%d", stX, err, len(xSources))
	}
	if xSources[1].EvidenceKind != model.EvidenceKindXReply || xSources[1].ParentProviderID == nil || xSources[1].RootProviderID == nil {
		t.Errorf("expected X reply with parent & root IDs, got %+v", xSources[1])
	}

	// Google / SearXNG: multi-engine snippets.
	gAdp, _ := reg.Get(model.ProviderGoogle)
	var gSources []model.Source
	stG, err := gAdp.Search(context.Background(), req, limits, func(ev model.AdapterEvent) {
		if ev.Source != nil {
			gSources = append(gSources, *ev.Source)
		}
	})
	if err != nil || stG.State != model.ProviderOK || len(gSources) < 5 {
		t.Fatalf("unexpected google demo result: st=%+v err=%v len=%d", stG, err, len(gSources))
	}
	engines := map[string]bool{}
	for _, s := range gSources {
		if s.Upstream != nil {
			engines[*s.Upstream] = true
		}
	}
	if len(engines) < 2 {
		t.Errorf("expected multi-engine SearXNG fixtures, got %v", engines)
	}

	// Topic Trends: at least one nil interest point (unknown != 0).
	tAdp, _ := reg.Get(model.ProviderTopicTrends)
	var trend *model.TopicTrendReport
	stT, err := tAdp.Search(context.Background(), req, limits, func(ev model.AdapterEvent) {
		if ev.Trend != nil {
			trend = ev.Trend
		}
	})
	if err != nil || trend == nil {
		t.Fatalf("unexpected trends demo result: st=%+v err=%v", stT, err)
	}
	hasNil := false
	for _, pt := range trend.Timeline {
		if pt.Interest == nil {
			hasNil = true
		}
	}
	if !hasNil {
		t.Error("expected at least one nil interest point in Topic Trends demo fixture")
	}

	// DemoTrendingNow helper.
	trending := DemoTrendingNow("US")
	if len(trending) < 3 || trending[0].Geo != "US" {
		t.Fatalf("unexpected DemoTrendingNow: %+v", trending)
	}
}

func TestDemoRegistryDegradedScenarios(t *testing.T) {
	req := model.SearchRequest{Query: "test", Mode: model.ModeQuick, Geo: "IN", TimeRange: model.TimeRangeMonth}
	limits := model.DefaultModeLimits(model.ModeQuick)

	// Scenario 1: Reddit 403 degraded.
	regR := BuildDemoRegistryWithScenario(DemoScenarioDegradedReddit)
	rAdp, _ := regR.Get(model.ProviderReddit)
	stR, err := rAdp.Search(context.Background(), req, limits, nil)
	if !IsBlockError(err) || stR.State != model.ProviderDegraded || stR.CircuitState != model.CircuitOpen {
		t.Fatalf("expected degraded 403 block Reddit scenario, got st=%+v err=%v", stR, err)
	}
	if run, hErr := rAdp.HealthCheck(context.Background()); hErr == nil || run.Result != "fail" {
		t.Fatalf("expected degraded Reddit HealthCheck failure, got run=%+v err=%v", run, hErr)
	}

	// Scenario 2: X unsupported_by_config.
	regX := BuildDemoRegistryWithScenario(DemoScenarioXUnsupported)
	xAdp, _ := regX.Get(model.ProviderX)
	stX, err := xAdp.Search(context.Background(), req, limits, nil)
	if err != nil || stX.State != model.ProviderUnsupportedByConfig {
		t.Fatalf("expected unsupported_by_config X scenario, got st=%+v err=%v", stX, err)
	}

	// Scenario 3: Low-volume Trends & <5 SearXNG results.
	regL := BuildDemoRegistryWithScenario(DemoScenarioLowTrends)
	tAdp, _ := regL.Get(model.ProviderTopicTrends)
	var trend *model.TopicTrendReport
	stT, _ := tAdp.Search(context.Background(), req, limits, func(ev model.AdapterEvent) {
		if ev.Trend != nil {
			trend = ev.Trend
		}
	})
	if stT.State != model.ProviderPartial || trend == nil || trend.DataStatus != model.TrendDataInsufficient {
		t.Fatalf("expected insufficient low-volume trends scenario, got st=%+v trend=%+v", stT, trend)
	}

	gAdp, _ := regL.Get(model.ProviderGoogle)
	stG, _ := gAdp.Search(context.Background(), req, limits, nil)
	if stG.State != model.ProviderPartial || stG.ResultCount >= 5 {
		t.Fatalf("expected <5 partial SearXNG scenario, got st=%+v", stG)
	}
}
