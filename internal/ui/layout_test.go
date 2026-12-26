package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestMultilingualRefreshStaysInsideViewport(t *testing.T) {
	items := []model.TrendingNowItem{
		{Keyword: "அஜித் குமார்"}, {Keyword: "பாகிஸ்தான் தேசிய கிரிக்கெட் அணி"},
		{Keyword: "भारतीय वायुसेना"}, {Keyword: "investment fund"},
		{Keyword: "東京" + strings.Repeat("界", 50)}, {Keyword: "shaheen afridi"},
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 40, Height: 14}, {Width: 80, Height: 24}, {Width: 120, Height: 36}} {
		st := sampleViewState()
		st.TrendingNow = nil
		st.Screen = ScreenHome
		start := NewModel(context.Background(), &stubController{state: st})
		resized, _ := start.Update(size)
		before := ansi.Strip(resized.View())
		loaded, _ := resized.Update(trendsLoadedMsg{items: items})
		m := loaded.(Model)
		after := ansi.Strip(m.View())
		if !strings.Contains(before, "loading trends") || strings.Contains(after, "loading trends") || strings.Contains(after, "no live trends") {
			t.Fatalf("bad refresh\n%s\n%s", before, after)
		}
		if strings.Index(before, "ask anything") != strings.Index(after, "ask anything") {
			t.Fatal("input moved while loading")
		}
		for i, word := range []string{"அஜித்", "பாகிஸ்தான்", "भारतीय", "investment", "東京", "shaheen"} {
			if strings.Count(after, word) != 1 {
				t.Fatalf("trend %d missing or duplicated\n%s", i, after)
			}
		}
		for _, v := range []viewKind{viewHome, viewTrending, viewResearch, viewHistory, viewHealth, viewSetup} {
			m.view = v
			lines := strings.Split(m.View(), "\n")
			if len(lines) != size.Height {
				t.Fatalf("height %d, want %d", len(lines), size.Height)
			}
			for _, line := range lines {
				if ansi.StringWidth(line) >= size.Width {
					t.Fatalf("wrapping row in %d: %q", v, line)
				}
			}
		}
	}
}

func TestWrapUnbrokenContentAndDisabledSources(t *testing.T) {
	s := strings.Repeat("東京", 50)
	rows := wrapText(s, 17)
	if strings.Join(rows, "") != s {
		t.Fatal("lost content during wrap")
	}
	for _, row := range rows {
		if ansi.StringWidth(row) > 17 {
			t.Fatal("line too wide")
		}
	}
	st := sampleViewState()
	st.UnavailableProviders = map[model.Provider]string{model.ProviderX: "search needs Nitter"}
	m := NewModel(context.Background(), &stubController{state: st})
	m.toggleProviderLocal(model.ProviderX)
	if m.enabledProv[model.ProviderX] || !strings.Contains(m.statusNotice, "Nitter") || !strings.Contains(m.renderSourcesPicker(68), "Nitter") {
		t.Fatal("disabled source advertised as available")
	}
}

func TestStreamingBeforeIDAssignment(t *testing.T) {
	m := NewModel(context.Background(), nil)
	for _, body := range []string{"one", "two"} {
		m.applyAdapterEvent(model.AdapterEvent{Source: &model.Source{Provider: model.ProviderGoogle, BodyExcerpt: body}})
	}
	if _, empty := m.state.SourcesByID[""]; empty || len(m.state.Sources) != 2 || m.state.SourceCounts[model.ProviderGoogle] != 2 {
		t.Fatal("unassigned sources must not overwrite one another")
	}
}
