// Package ui defines the TUI-library-agnostic controller contract and view state
// snapshots for fusion.
//
// Final TUI visual design, layout, styling, and library selection are intentionally
// paused awaiting the user's visual reference.
package ui

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/providers"
)

// ErrTUIPendingReference is returned by Run until the final TUI visual reference
// is supplied by the user and the interactive UI is implemented.
var ErrTUIPendingReference = errors.New(
	"final TUI design is paused awaiting user visual reference; use CLI commands meanwhile (doctor --local, search, trends, history, export, resynth, health, cache)",
)

// Screen identifies the logical screen of the future TUI without prescribing layout.
type Screen string

const (
	ScreenHome     Screen = "home"
	ScreenResults  Screen = "results"
	ScreenEvidence Screen = "evidence"
	ScreenTrends   Screen = "trends"
	ScreenHealth   Screen = "health"
	ScreenHistory  Screen = "history"
)

// ViewState is an immutable snapshot of UI-facing application state.
// It contains domain data only and carries no terminal styling or widget types.
type ViewState struct {
	Screen           Screen
	Query            string
	Mode             model.Mode
	Geo              string
	TimeRange        model.TimeRange
	Demo             bool
	Loading          bool
	EstimatedCost    model.MicroUSD
	CostState        model.CostState
	DegradedBanners  []string
	StatusMessage    string
	ErrorMessage     string
	SourceCounts     map[model.Provider]int
	Sources          []model.Source
	ProviderStatuses []model.ProviderStatus
	Report           *model.Report
	SnapshotHash     string
	TrendingNow      []model.TrendingNowItem
	TrendsFetchedAt  *time.Time
	TrendsStale      bool
	AdapterHealth    []model.AdapterHealth
	Manifest         []model.AdapterManifestEntry
	RecentSmokeTests []model.SmokeTestRun
	History          []model.SearchRecord
	LastSearchID     *uuid.UUID
}

// EventSink receives incremental adapter events during a search or enrichment run.
type EventSink interface {
	OnAdapterEvent(ev model.AdapterEvent)
}

// SearchOptions describes a user-initiated search request from the future UI.
type SearchOptions struct {
	Query        string
	Mode         model.Mode
	Providers    []model.Provider
	Geo          string
	TimeRange    model.TimeRange
	TrendKeyword string
	NoAI         bool
	Demo         bool
	DemoScenario providers.DemoScenario
	UseGroq      bool
	ConfirmGroq  bool
}

// ExportOptions describes a user-initiated permission-gated export action.
type ExportOptions struct {
	SearchID uuid.UUID
	Format   string // "markdown" or "json"
	OutPath  string
}

// Controller defines the backend operations consumed by the future TUI.
// Implementations remain independent of Bubble Tea, lipgloss, tcell, or any other UI library.
type Controller interface {
	State() ViewState
	Search(ctx context.Context, opts SearchOptions, sink EventSink) error
	Cancel()
	Retry(ctx context.Context, sink EventSink) error
	Export(ctx context.Context, opts ExportOptions) (string, error)
	TrendingNow(ctx context.Context, geo string, limit int, demo bool) (items []model.TrendingNowItem, stale bool, err error)
	Health(ctx context.Context) (health []model.AdapterHealth, manifest []model.AdapterManifestEntry, smoke []model.SmokeTestRun, err error)
	ReSynthGroq(ctx context.Context, searchID uuid.UUID, confirmed bool) (*model.Report, error)
}

// Run is the placeholder TUI entrypoint.
// Final TUI design is paused awaiting user visual reference, so Run always returns
// ErrTUIPendingReference without initializing any terminal UI library.
func Run(ctx context.Context, ctrl Controller) error {
	_ = ctx
	_ = ctrl
	return ErrTUIPendingReference
}
