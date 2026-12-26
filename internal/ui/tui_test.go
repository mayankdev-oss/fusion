package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
)

func intPtr(v int) *int           { return &v }
func boolPtr(v bool) *bool        { return &v }
func strPtr(s string) *string     { return &s }
func floatPtr(v float64) *float64 { return &v }

func typeString(m Model, s string) Model {
	for _, r := range s {
		um, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = um.(Model)
	}
	return m
}

func sampleViewState() ViewState {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	searchID := uuid.New()
	histID1 := uuid.New()
	rootID := "R1"
	replyDepth := 1

	sources := []model.Source{
		{
			ID:                "W1",
			Provider:          model.ProviderGoogle,
			AvailabilityClass: model.AvailabilityReliable,
			Title:             strPtr("Bubble Tea release notes"),
			BodyExcerpt:       "Pure Go terminal UI framework.",
			CanonicalURL:      "https://example.com/bubbletea",
		},
		{
			ID:                "R1",
			Provider:          model.ProviderReddit,
			AvailabilityClass: model.AvailabilityBestEffort,
			Title:             strPtr("Using Bubble Tea in prod"),
			BodyExcerpt:       "Works cross-platform without CGO.",
			CanonicalURL:      "https://reddit.com/r/golang/comments/123",
		},
		{
			ID:                "R2",
			Provider:          model.ProviderReddit,
			AvailabilityClass: model.AvailabilityBestEffort,
			ParentSourceID:    &rootID,
			ReplyDepth:        &replyDepth,
			BodyExcerpt:       "Clean Elm state updates.",
			CanonicalURL:      "https://reddit.com/r/golang/comments/123/reply",
		},
		{
			ID:                "R3",
			Provider:          model.ProviderReddit,
			AvailabilityClass: model.AvailabilityBestEffort,
			ParentProviderID:  strPtr("missing_99"),
			BodyExcerpt:       "Orphan reply without captured parent.",
			CanonicalURL:      "https://reddit.com/r/golang/comments/123/orphan",
		},
	}
	byID := make(map[string]model.Source, len(sources))
	for _, s := range sources {
		byID[s.ID] = s
	}

	return ViewState{
		Screen:           ScreenHome,
		Mode:             model.ModeQuick,
		Geo:              "IN",
		TimeRange:        model.TimeRangeMonth,
		InferenceBackend: model.InferenceLocal,
		LocalRuntime:     "llama_cpp",
		LocalModel:       "gemma3:4b",
		LocalOnline:      false,
		DegradedBanners:  []string{"reddit: degraded (429)"},
		SourceCounts: map[model.Provider]int{
			model.ProviderGoogle: 1,
			model.ProviderReddit: 3,
		},
		Sources:     sources,
		SourcesByID: byID,
		ProviderStatuses: []model.ProviderStatus{
			{Provider: model.ProviderGoogle, AdapterSlug: "searxng_local", State: model.ProviderOK, AvailabilityClass: model.AvailabilityReliable, ResultCount: 1},
			{Provider: model.ProviderReddit, AdapterSlug: "reddit_local", State: model.ProviderDegraded, AvailabilityClass: model.AvailabilityBestEffort, ResultCount: 3},
		},
		TopicTrend: &model.TopicTrendReport{
			SourceID: "T1",
			Keyword:  "bubble tea",
			Timeline: []model.TopicTrendPoint{
				{Timestamp: now.Add(-3 * 24 * time.Hour), Interest: intPtr(20)},
				{Timestamp: now.Add(-2 * 24 * time.Hour), Interest: nil},
				{Timestamp: now.Add(-1 * 24 * time.Hour), Interest: intPtr(100), Partial: boolPtr(true)},
			},
			DataStatus: model.TrendDataPartial,
		},
		Report: &model.Report{
			ShortAnswer: model.CitedStatement{
				Text:        "Bubble Tea is a pure-Go TUI framework.",
				CitationIDs: []string{"W1", "R1"},
			},
			Findings: []model.CitedStatement{
				{Text: "Works without CGO.", CitationIDs: []string{"R1", "R2"}},
			},
			Disagreements: []model.CitedStatement{},
			TrendContext: model.TrendContext{
				Text:        "Interest increased with one missing interval.",
				CitationIDs: []string{"T1"},
				Status:      model.TrendContextAvailable,
			},
			Limitations: []string{
				"Reddit degraded; some threads omitted.",
				"Synthesized locally — verify cited sources.",
			},
			Conclusion: model.CitedStatement{
				Text:        "Strong default for Go CLIs.",
				CitationIDs: []string{"W1"},
			},
			Coverage: model.CoverageLimited,
		},
		TrendingNow: []model.TrendingNowItem{
			{Keyword: "Rust vs Go CLI", Geo: "IN", ObservedAt: now, ReportedVolume: strPtr("50K+"), GrowthPct: floatPtr(120), NewsLinks: []string{"https://news.example.com/1"}},
			{Keyword: "Local LLM laptops", Geo: "IN", ObservedAt: now, ReportedVolume: strPtr("20K+")},
			{Keyword: "SQLite FTS5", Geo: "IN", ObservedAt: now},
		},
		TrendsFetchedAt: &now,
		AdapterHealth: []model.AdapterHealth{
			{AdapterSlug: "searxng_local", Backend: "searxng", CircuitState: model.CircuitClosed, ConsecutiveFailures: 0},
			{AdapterSlug: "reddit_local", Backend: "json", CircuitState: model.CircuitOpen, ConsecutiveFailures: 3, LastErrorCode: strPtr("http_429")},
		},
		Manifest: []model.AdapterManifestEntry{
			{AdapterSlug: "searxng_local", Version: "1.2.0", AvailabilityClass: model.AvailabilityReliable},
		},
		RecentSmokeTests: []model.SmokeTestRun{
			{ID: "sm1", AdapterSlug: "searxng_local", Backend: "searxng", StartedAt: now, Result: "ok"},
		},
		History: []model.SearchRecord{
			{ID: histID1, Query: "Textual vs Bubble Tea", CreatedAt: now.Add(-time.Hour), Status: "done"},
		},
		LastSearchID: &searchID,
	}
}

func TestThemeUsesPureBlackBackgroundOnly(t *testing.T) {
	if ColorBG != "#000000" {
		t.Fatalf("expected #000000 ColorBG, got %q", ColorBG)
	}
	data, err := os.ReadFile("theme.go")
	if err != nil {
		t.Fatalf("read theme.go: %v", err)
	}
	src := strings.ToLower(string(data))
	for _, banned := range []string{"#0f1419", "#131a20", "#0b0f13", "#11161b", "#151b21", "#1a232a"} {
		if strings.Contains(src, banned) {
			t.Fatalf("theme.go must not contain slate background tint %s", banned)
		}
	}
}

func TestSetupLocalAndCloudFlows(t *testing.T) {
	// 1) local ai flow
	st := ViewState{NeedsSetup: true}
	ctrl := &stubController{state: st}
	m := NewModel(context.Background(), ctrl)

	v := m.View()
	if !strings.Contains(v, "choose inference") || !strings.Contains(v, "local ai") || !strings.Contains(v, "cloud (groq)") {
		t.Fatalf("setup step 1 missing expected options:\n%s", v)
	}

	um, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if cmd == nil {
		t.Fatal("expected SaveSetup command on selecting local ai")
	}
	um, _ = m.Update(cmd())
	m = um.(Model)
	if len(ctrl.setupCalls) != 1 || ctrl.setupCalls[0].backend != model.InferenceLocal || ctrl.setupCalls[0].key != "" {
		t.Fatalf("unexpected SaveSetup calls: %+v", ctrl.setupCalls)
	}
	if m.view != viewHome || m.state.NeedsSetup {
		t.Fatalf("expected transition to home after local setup; view=%v needs=%v", m.view, m.state.NeedsSetup)
	}

	// 2) cloud (groq) flow: masked key paste, reject empty, Esc back, valid key saves
	ctrl2 := &stubController{state: ViewState{NeedsSetup: true}}
	m2 := NewModel(context.Background(), ctrl2)
	um, _ = m2.Update(tea.KeyMsg{Type: tea.KeyDown})
	m2 = um.(Model)
	um, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = um.(Model)
	if m2.setupStep != setupStepKey {
		t.Fatalf("expected setupStepKey, got %v", m2.setupStep)
	}
	if !strings.Contains(m2.View(), "paste groq api key") {
		t.Fatalf("missing key paste prompt:\n%s", m2.View())
	}

	// Empty key rejected
	um, cmd = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = um.(Model)
	if cmd != nil || !strings.Contains(m2.View(), "empty") {
		t.Fatal("expected empty key rejection")
	}

	// Esc goes back to choose step
	um, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m2 = um.(Model)
	if m2.setupStep != setupStepChoose {
		t.Fatal("expected Esc from key step to go back to choose step")
	}

	// Enter again, type masked secret, verify secret not echoed raw, save
	um, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = um.(Model)
	secret := "gsk_test_secret_123456"
	m2 = typeString(m2, secret)
	if strings.Contains(m2.View(), secret) {
		t.Fatal("Groq API key MUST be masked in rendered view")
	}
	um, cmd = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = um.(Model)
	if cmd == nil {
		t.Fatal("expected SaveSetup command on saving groq key")
	}
	um, _ = m2.Update(cmd())
	m2 = um.(Model)
	if len(ctrl2.setupCalls) != 1 || ctrl2.setupCalls[0].backend != model.InferenceGroq || ctrl2.setupCalls[0].key != secret {
		t.Fatalf("unexpected cloud SaveSetup calls: %+v", ctrl2.setupCalls)
	}
	if m2.view != viewHome || !m2.state.HasGroqKey || !m2.state.GroqEnabled {
		t.Fatalf("expected home with groq enabled after save; view=%v hasKey=%v groq=%v", m2.view, m2.state.HasGroqKey, m2.state.GroqEnabled)
	}
}

func TestMonidSetupStepAndSlashCommand(t *testing.T) {
	// 1) Opening prompt shown when NeedsMonidPrompt && !HasMonidKey; "use monid" -> masked paste -> home.
	ctrl := &stubController{state: ViewState{NeedsSetup: false, NeedsMonidPrompt: true, HasMonidKey: false}}
	m := NewModel(context.Background(), ctrl)
	if m.view != viewSetup || m.setupStep != setupStepMonid {
		t.Fatalf("expected setupStepMonid on open, got view=%v step=%v", m.view, m.setupStep)
	}
	if !strings.Contains(m.View(), "use monid for reddit & x?") {
		t.Fatalf("missing monid prompt:\n%s", m.View())
	}

	um, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if m.setupStep != setupStepMonidKey {
		t.Fatalf("expected setupStepMonidKey, got %v", m.setupStep)
	}
	secret := "monid_test_secret_789"
	m = typeString(m, secret)
	if strings.Contains(m.View(), secret) {
		t.Fatal("Monid API key MUST be masked in rendered view")
	}
	um, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if cmd == nil {
		t.Fatal("expected SaveMonidKey command")
	}
	um, _ = m.Update(cmd())
	m = um.(Model)
	if len(ctrl.monidCalls) != 1 || ctrl.monidCalls[0] != secret {
		t.Fatalf("unexpected monidCalls: %+v", ctrl.monidCalls)
	}
	if m.view != viewHome || !m.state.HasMonidKey || m.state.NeedsMonidPrompt {
		t.Fatalf("expected home with HasMonidKey=true, got view=%v has=%v needs=%v", m.view, m.state.HasMonidKey, m.state.NeedsMonidPrompt)
	}

	// 2) Skip saves empty string (marks prompted) and goes home.
	ctrl2 := &stubController{state: ViewState{NeedsSetup: true, NeedsMonidPrompt: true}}
	m2 := NewModel(context.Background(), ctrl2)
	um, cmd = m2.Update(tea.KeyMsg{Type: tea.KeyEnter}) // local ai
	m2 = um.(Model)
	um, _ = m2.Update(cmd())
	m2 = um.(Model)
	if m2.view != viewSetup || m2.setupStep != setupStepMonid {
		t.Fatalf("expected setupStepMonid after first-run inference choice, got view=%v step=%v", m2.view, m2.setupStep)
	}
	um, _ = m2.Update(tea.KeyMsg{Type: tea.KeyDown}) // skip
	m2 = um.(Model)
	um, cmd = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = um.(Model)
	um, _ = m2.Update(cmd())
	m2 = um.(Model)
	if len(ctrl2.monidCalls) != 1 || ctrl2.monidCalls[0] != "" {
		t.Fatalf("expected empty skip call, got %+v", ctrl2.monidCalls)
	}
	if m2.view != viewHome {
		t.Fatalf("expected home after skipping monid, got %v", m2.view)
	}

	// 3) /monid slash command opens masked Monid input directly from home.
	m2 = typeString(m2, "/monid")
	um, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = um.(Model)
	if m2.view != viewSetup || m2.setupStep != setupStepMonidKey {
		t.Fatalf("expected /monid to open setupStepMonidKey, got view=%v step=%v", m2.view, m2.setupStep)
	}
}

func TestMinimalHomeAndAllViewsAtWideAndNarrow(t *testing.T) {
	sizes := []struct{ w, h int }{{120, 36}, {80, 24}}
	for _, sz := range sizes {
		ctrl := &stubController{state: sampleViewState()}
		m := NewModel(context.Background(), ctrl)
		um, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		m = um.(Model)

		home := m.View()
		if !strings.Contains(home, "fusion") || !strings.Contains(home, "trends") || !strings.Contains(home, "/ settings") {
			t.Fatalf("%dx%d minimal home missing core elements:\n%s", sz.w, sz.h, home)
		}
		for _, banned := range []string{"What are you curious about?", "EXPLORE A QUESTION", "WORKSPACE", "██"} {
			if strings.Contains(home, banned) {
				t.Fatalf("%dx%d minimal home must NOT contain clutter %q", sz.w, sz.h, banned)
			}
		}

		// Open Research directly via view state and verify degraded banner & thread markers
		m.view = viewResearch
		res := m.View()
		if !strings.Contains(res, "reddit: degraded") {
			t.Fatalf("%dx%d research missing degraded banner:\n%s", sz.w, sz.h, res)
		}
		if sz.w >= splitBreakpoint {
			if !strings.Contains(res, "↳") || !strings.Contains(res, "[context unavailable]") {
				t.Fatalf("%dx%d research sources missing reply/orphan markers", sz.w, sz.h)
			}
		}

		// Trending, History, Health
		m.view = viewTrending
		if !strings.Contains(m.View(), "Rust vs Go CLI") {
			t.Fatalf("%dx%d trending view missing real item", sz.w, sz.h)
		}
		m.view = viewHistory
		if !strings.Contains(m.View(), "Textual vs Bubble Tea") {
			t.Fatalf("%dx%d history view missing real record", sz.w, sz.h)
		}
		m.view = viewHealth
		if !strings.Contains(m.View(), "reddit_local") || !strings.Contains(m.View(), "open") {
			t.Fatalf("%dx%d health view missing adapter state", sz.w, sz.h)
		}
	}
}

func TestSlashCommandPaletteManeuvers(t *testing.T) {
	ctrl := &stubController{state: sampleViewState()}
	m := NewModel(context.Background(), ctrl)

	// Opening '/' shows palette and filters live
	m = typeString(m, "/")
	if !m.paletteOpen() {
		t.Fatal("expected slash palette open")
	}
	if !strings.Contains(m.View(), "/quick") || !strings.Contains(m.View(), "/deep") || !strings.Contains(m.View(), "/cloud") {
		t.Fatalf("palette missing commands:\n%s", m.View())
	}

	// Esc closes and clears '/'
	um, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = um.(Model)
	if m.paletteOpen() || m.input.Value() != "" {
		t.Fatal("expected Esc to close palette and clear input")
	}

	// /deep
	m = typeString(m, "/deep")
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if m.state.Mode != model.ModeDeep || len(ctrl.modeCalls) != 1 || ctrl.modeCalls[0] != model.ModeDeep {
		t.Fatalf("expected ModeDeep, got %v calls=%v", m.state.Mode, ctrl.modeCalls)
	}

	// /quick
	m = typeString(m, "/quick")
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if m.state.Mode != model.ModeQuick {
		t.Fatalf("expected ModeQuick, got %v", m.state.Mode)
	}

	// /geo US
	m = typeString(m, "/geo US")
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if m.state.Geo != "US" || len(ctrl.geoCalls) != 1 || ctrl.geoCalls[0] != "US" {
		t.Fatalf("expected geo US, got %q calls=%v", m.state.Geo, ctrl.geoCalls)
	}

	// /cloud without key opens key paste step returning to home
	m = typeString(m, "/cloud")
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if m.view != viewSetup || m.setupStep != setupStepKey || !m.keyReturnHome {
		t.Fatalf("expected /cloud without key to open key paste; view=%v step=%v", m.view, m.setupStep)
	}
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = um.(Model)
	if m.view != viewHome {
		t.Fatal("expected Esc from /cloud key paste to return home")
	}

	// /sources opens picker and toggles provider
	m = typeString(m, "/sources")
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if m.homeMode != homeModeSources {
		t.Fatal("expected homeModeSources")
	}
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if len(ctrl.toggleCalls) != 1 {
		t.Fatalf("expected ToggleProvider called, got %v", ctrl.toggleCalls)
	}
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = um.(Model)

	// /trends, /history, /health, /setup
	for _, tc := range []struct {
		cmd  string
		want viewKind
	}{
		{"/trends", viewTrending},
		{"/history", viewHistory},
		{"/health", viewHealth},
		{"/setup", viewSetup},
	} {
		m.view = viewHome
		m.homeMode = homeModeInput
		m.input.Focus()
		m = typeString(m, tc.cmd)
		um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m = um.(Model)
		if m.view != tc.want {
			t.Fatalf("%s expected view=%v, got %v", tc.cmd, tc.want, m.view)
		}
	}

	// /quit quits cleanly
	m.view = viewHome
	m.homeMode = homeModeInput
	m.input.Focus()
	m = typeString(m, "/quit")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected quit command for /quit")
	}
}

func TestHomeTrendsIndependentOfSearchSources(t *testing.T) {
	st := sampleViewState()
	st.Demo = false
	m := NewModel(context.Background(), &stubController{state: st})
	if len(m.homeTrends()) == 0 || slices.Contains(m.selectedProviders(), model.ProviderTopicTrends) {
		t.Fatal("home feed should be visible without selecting Trends for live questions")
	}
	m.toggleProviderLocal(model.ProviderTopicTrends)
	if !slices.Contains(m.selectedProviders(), model.ProviderTopicTrends) {
		t.Fatal("explicit Trends toggle should include the provider")
	}
}

func TestTrendFillDoesNotAutoRunSearch(t *testing.T) {
	ctrl := &stubController{state: sampleViewState()}
	m := NewModel(context.Background(), ctrl)

	// Arrow down into trends list, Enter fills input without auto-running.
	um, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = um.(Model)
	if m.homeMode != homeModeTrends {
		t.Fatalf("expected homeModeTrends, got %v", m.homeMode)
	}
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if ctrl.searchCalls != 0 {
		t.Fatalf("selecting trend must NOT auto-run search; got %d calls", ctrl.searchCalls)
	}
	if m.input.Value() != "Rust vs Go CLI" {
		t.Fatalf("expected filled trend keyword, got %q", m.input.Value())
	}
}

func TestSparklineNilDistinctFromZeroAndEmptyStates(t *testing.T) {
	th := newTheme()
	zero := 0
	hundred := 100
	spark := th.renderSparkline([]model.TopicTrendPoint{
		{Interest: nil},
		{Interest: &zero},
		{Interest: &hundred},
	})
	if !strings.Contains(spark, "·") || !strings.Contains(spark, "▁") || !strings.Contains(spark, "█") {
		t.Fatalf("unexpected sparkline output: %q", spark)
	}
	if formatTrendValue(nil) != "n/a" || formatTrendValue(&zero) != "0" {
		t.Fatal("formatTrendValue must keep nil distinct from zero")
	}

	// Empty live state shows zero synthetic data.
	empty := NewModel(context.Background(), &stubController{state: ViewState{Mode: model.ModeQuick, Geo: "IN"}})
	if !strings.Contains(empty.View(), "loading trends") {
		t.Fatal("expected loading before first response")
	}
	updated, _ := empty.Update(trendsLoadedMsg{})
	v := updated.View()
	if !strings.Contains(v, "no live trends available") {
		t.Fatalf("expected honest empty trends note:\n%s", v)
	}
}

func TestStreamingEventsAndEscCancel(t *testing.T) {
	ctrl := &stubController{state: sampleViewState()}
	m := NewModel(context.Background(), ctrl)

	src := model.Source{ID: "W9", Provider: model.ProviderGoogle, AvailabilityClass: model.AvailabilityReliable, Title: strPtr("Streamed")}
	um, _ := m.Update(adapterEventMsg{ev: model.AdapterEvent{Source: &src}})
	m = um.(Model)
	if _, ok := m.state.SourcesByID["W9"]; !ok {
		t.Fatal("expected streamed source W9 in SourcesByID")
	}

	reason := "rate limited"
	ps := model.ProviderStatus{Provider: model.ProviderX, AdapterSlug: "x_nitter", State: model.ProviderDegraded, DegradedReason: &reason}
	um, _ = m.Update(adapterEventMsg{ev: model.AdapterEvent{Status: &ps}})
	m = um.(Model)
	found := false
	for _, b := range m.state.DegradedBanners {
		if strings.Contains(b, "rate limited") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected degraded banner for streamed X status, got %v", m.state.DegradedBanners)
	}

	m.view = viewResearch
	m.loading = true
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = um.(Model)
	if ctrl.cancelCalls != 1 || m.loading {
		t.Fatalf("expected cancel on Esc during loading; calls=%d loading=%v", ctrl.cancelCalls, m.loading)
	}
}

func TestSanitizesUntrustedANSI(t *testing.T) {
	st := sampleViewState()
	st.TrendingNow = []model.TrendingNowItem{{Keyword: "Safe\x1b]52;c;evil\x07Word"}}
	m := NewModel(context.Background(), &stubController{state: st})
	if strings.Contains(m.View(), "\x1b]52") {
		t.Fatal("untrusted OSC escape sequence leaked into view")
	}
}

func TestStartSearchGroqConfirmationFlags(t *testing.T) {
	// Cloud (Groq) explicitly selected -> UseGroq: true, ConfirmGroq: true.
	stGroq := sampleViewState()
	stGroq.InferenceBackend = model.InferenceGroq
	stGroq.GroqEnabled = true
	stGroq.HasGroqKey = true
	ctrlGroq := &stubController{state: stGroq}
	mGroq := NewModel(context.Background(), ctrlGroq)
	cmd := mGroq.startSearch("test cloud query")
	if cmd == nil {
		t.Fatal("expected search command for groq backend")
	}
	// Drain stream until searchDoneMsg so goroutine completes cleanly.
	for cmd != nil {
		msg := cmd()
		if _, done := msg.(searchDoneMsg); done {
			break
		}
		um, next := mGroq.Update(msg)
		mGroq = um.(Model)
		cmd = next
	}
	if !ctrlGroq.lastSearchOpts.UseGroq || !ctrlGroq.lastSearchOpts.ConfirmGroq {
		t.Fatalf("expected UseGroq=true and ConfirmGroq=true for groq backend, got %+v", ctrlGroq.lastSearchOpts)
	}

	// Local selected (even if GroqEnabled is still true) -> UseGroq: false, ConfirmGroq: false.
	stLocal := sampleViewState()
	stLocal.InferenceBackend = model.InferenceLocal
	stLocal.GroqEnabled = true
	ctrlLocal := &stubController{state: stLocal}
	mLocal := NewModel(context.Background(), ctrlLocal)
	cmd = mLocal.startSearch("test local query")
	if cmd == nil {
		t.Fatal("expected search command for local backend")
	}
	for cmd != nil {
		msg := cmd()
		if _, done := msg.(searchDoneMsg); done {
			break
		}
		um, next := mLocal.Update(msg)
		mLocal = um.(Model)
		cmd = next
	}
	if ctrlLocal.lastSearchOpts.UseGroq || ctrlLocal.lastSearchOpts.ConfirmGroq {
		t.Fatalf("expected UseGroq=false and ConfirmGroq=false for local backend, got %+v", ctrlLocal.lastSearchOpts)
	}
}

func TestDegradedBannerWrapsWithoutTruncatingAt80x24(t *testing.T) {
	st := sampleViewState()
	st.DegradedBanners = []string{
		"X search/thread expansion requires self-hosted Nitter; fxtwitter supports single-tweet/profile only (BR-7)",
		"google: SearXNG unreachable — used native DuckDuckGo web fallback",
	}
	ctrl := &stubController{state: st}
	m := NewModel(context.Background(), ctrl)
	um, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = um.(Model)
	m.view = viewResearch
	v := m.View()

	if !strings.Contains(v, "fxtwitter") || !strings.Contains(v, "(BR-7)") {
		t.Fatalf("expected full X degraded banner wrapped at 80x24:\n%s", v)
	}
	if !strings.Contains(v, "google:") || !strings.Contains(v, "DuckDuckGo web fallback") {
		t.Fatalf("expected full second provider degraded banner at 80x24:\n%s", v)
	}
}

func TestServiceStatusStripReflectsRealStatuses(t *testing.T) {
	st := sampleViewState()
	st.InferenceBackend = model.InferenceGroq
	st.ProviderStatuses = []model.ProviderStatus{
		{Provider: model.ProviderGoogle, AdapterBackend: "ddg_fallback", State: model.ProviderPartial, ResultCount: 10},
		{Provider: model.ProviderReddit, State: model.ProviderSkippedCircuitOpen},
		{Provider: model.ProviderX, State: model.ProviderUnsupportedByConfig},
		{Provider: model.ProviderTopicTrends, State: model.ProviderOK, ResultCount: 1},
	}
	ctrl := &stubController{state: st}
	m := NewModel(context.Background(), ctrl)
	m.view = viewResearch
	v := m.View()

	for _, want := range []string{"~ web ddg", "! reddit open", "– x nitter", "✓ trends 1", "✓ groq"} {
		if !strings.Contains(v, want) {
			t.Fatalf("expected %q in service status strip:\n%s", want, v)
		}
	}
}

func TestDedupeRedundantXDegradedBanners(t *testing.T) {
	got := dedupeBanners([]string{
		"x: unsupported_by_config",
		"X search/thread expansion requires self-hosted Nitter; fxtwitter supports single-tweet/profile only (BR-7)",
		"X search/thread expansion requires self-hosted Nitter; fxtwitter supports single-tweet/profile only (BR-7)",
		"google: SearXNG unreachable — used native DuckDuckGo web fallback",
	})
	if len(got) != 2 {
		t.Fatalf("expected 2 deduplicated banners, got %d: %v", len(got), got)
	}
	if strings.Contains(strings.ToLower(got[0]), "unsupported_by_config") {
		t.Fatalf("expected redundant unsupported_by_config line removed, got %v", got)
	}
}

func TestBrowserlessPromptAfterMonidOrUpgrade(t *testing.T) {
	for _, monid := range []bool{false, true} {
		ctrl := &stubController{state: ViewState{NeedsSetup: true, NeedsMonidPrompt: !monid, HasMonidKey: monid, NeedsBrowserlessPrompt: true, PythonBrowserlessKeyAvailable: true}}
		m := NewModel(context.Background(), ctrl)
		press := func(key tea.KeyType) {
			next, cmd := m.Update(tea.KeyMsg{Type: key})
			m = next.(Model)
			if cmd != nil {
				next, _ = m.Update(cmd())
				m = next.(Model)
			}
		}
		press(tea.KeyEnter)
		if !monid {
			if m.setupStep != setupStepMonid {
				t.Fatal("missing Monid step")
			}
			press(tea.KeyEsc)
		}
		if m.setupStep != setupStepBrowserless || !strings.Contains(m.View(), "https://www.browserless.io/account/home") {
			t.Fatal("missing Browserless prompt")
		}
		if monid {
			press(tea.KeyCtrlR)
		} else {
			m = typeString(m, "private-fixture")
			if strings.Contains(m.View(), "private-fixture") {
				t.Fatal("secret visible")
			}
			press(tea.KeyEnter)
		}
		if m.view != viewHome || !m.state.HasBrowserlessKey || m.browserlessInput.Value() != "" {
			t.Fatal("did not finish securely")
		}
		m = typeString(m, "/browserless")
		press(tea.KeyEnter)
		if m.setupStep != setupStepBrowserless || m.view != viewSetup {
			t.Fatal("missing slash command")
		}
		press(tea.KeyEsc)
		if m.view != viewHome || !m.state.HasBrowserlessKey {
			t.Fatal("cancel removed saved key")
		}
	}
}

func TestGoogleAnswerSurvivesMissingSynthesis(t *testing.T) {
	st := sampleViewState()
	st.Report = nil
	st.Screen = ScreenResults
	st.Sources = []model.Source{{AdapterBackend: model.GoogleAIModeBackend, Upstream: strPtr("google_ai_mode"), BodyExcerpt: "Retrieved answer"}}
	m := NewModel(context.Background(), &stubController{state: st})
	if !strings.Contains(m.View(), "Retrieved answer") {
		t.Fatal("Google answer hidden without local report")
	}
}

func TestResearchWheelScroll(t *testing.T) {
	st := sampleViewState()
	st.Screen = ScreenResults
	st.Report.ShortAnswer.Text = strings.Repeat("Detailed report with enough text for several screens. ", 40)
	st.Sources = nil
	for i := 0; i < 30; i++ {
		st.Sources = append(st.Sources, model.Source{ID: fmt.Sprintf("W%d", i+1), BodyExcerpt: fmt.Sprintf("Result number %02d", i+1)})
	}
	m := NewModel(context.Background(), &stubController{state: st})
	m.view = viewResearch
	m.width, m.height = 120, 24
	wheel := func(x, y int, button tea.MouseButton) {
		next, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: button, Action: tea.MouseActionPress})
		if cmd != nil {
			t.Fatal("wheel should not run actions")
		}
		m = next.(Model)
	}
	const up, down = tea.MouseButtonWheelUp, tea.MouseButtonWheelDown
	before := m.View()
	wheel(6, 12, down)
	if m.sourceTop != 2 || m.sourceIdx != 2 || m.reportScroll != 0 || m.resPane != paneSources || before == m.View() || strings.Contains(m.View(), "Result number 01") {
		t.Fatal("left wheel should scroll only sources and keep selection visible")
	}
	wheel(95, 12, down)
	if m.reportScroll != 3 || m.resPane != paneReport || m.sourceTop != 2 || m.citationIdx != 0 {
		t.Fatal("right wheel should scroll report independently of selection and citations")
	}
	wheel(95, 0, down)
	m.overlay = overlayHelp
	wheel(95, 12, down)
	m.overlay = overlayNone
	wheel(95, 12, tea.MouseButtonLeft)
	if m.reportScroll != 3 {
		t.Fatal("overlay, header and ordinary clicks must not scroll")
	}
	m.width = 80
	wheel(4, 12, down)
	if m.reportScroll != 6 || m.sourceTop != 2 {
		t.Fatal("narrow screen should use active report tab")
	}
	m.reportScroll = 100000
	wheel(4, 12, down)
	end := m.reportScroll
	if end >= 100000 || !strings.Contains(m.View(), "100%") {
		t.Fatal("report did not stop at bottom")
	}
	wheel(4, 12, up)
	if m.reportScroll != end-3 {
		t.Fatal("wheel must reverse immediately at end")
	}
	m.resPane = paneSources
	wheel(72, 12, up)
	wheel(72, 12, up)
	if m.sourceTop != 0 || m.sourceIdx != 0 {
		t.Fatal("source tab should stop at first item")
	}
	m.view = viewHome
	wheel(4, 12, down)
	if m.sourceTop != 0 {
		t.Fatal("wheel on home should leave results unchanged")
	}
}

func TestTerminalWheelInput(t *testing.T) {
	st := sampleViewState()
	st.Screen = ScreenResults
	st.Report.ShortAnswer.Text = strings.Repeat("long report ", 280)
	m := NewModel(context.Background(), &stubController{state: st})
	m.view = viewResearch
	m.width, m.height = 120, 24
	// An SGR wheel-down over the report followed by quit, via Bubble Tea's real input decoder.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	program := tea.NewProgram(m, tea.WithContext(ctx), tea.WithMouseCellMotion(), tea.WithInput(strings.NewReader("\x1b[<65;96;13Mq")), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	result, err := program.Run()
	if err != nil {
		t.Fatal(err)
	}
	final := result.(Model)
	if final.reportScroll != 3 || final.resPane != paneReport || final.sourceTop != 0 {
		t.Fatalf("terminal wheel was not routed to report, got %d", final.reportScroll)
	}
}
