// Package ui defines the TUI-library-agnostic controller contract, view state
// snapshots, and minimal Bubble Tea interactive terminal UI entrypoint for fusion.
package ui

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/providers"
)

// ErrTUIPendingReference is kept for backwards compatibility with callers that
// checked the pre-implementation placeholder error.
//
// Deprecated: The interactive TUI is now implemented; Run launches Bubble Tea.
var ErrTUIPendingReference = errors.New(
	"final TUI design is paused awaiting user visual reference; use CLI commands meanwhile (doctor --local, search, trends, history, export, resynth, health, cache)",
)

// Screen identifies the logical screen of the TUI without prescribing layout.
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
	Screen                        Screen
	Query                         string
	Mode                          model.Mode
	Geo                           string
	TimeRange                     model.TimeRange
	Demo                          bool
	Loading                       bool
	EstimatedCost                 model.MicroUSD
	CostState                     model.CostState
	DegradedBanners               []string
	StatusMessage                 string
	ErrorMessage                  string
	SourceCounts                  map[model.Provider]int
	Sources                       []model.Source
	SourcesByID                   map[string]model.Source
	ProviderStatuses              []model.ProviderStatus
	Report                        *model.Report
	TopicTrend                    *model.TopicTrendReport
	SnapshotHash                  string
	TrendingNow                   []model.TrendingNowItem
	TrendsFetchedAt               *time.Time
	TrendsStale                   bool
	DashboardOff                  bool
	AdapterHealth                 []model.AdapterHealth
	Manifest                      []model.AdapterManifestEntry
	RecentSmokeTests              []model.SmokeTestRun
	History                       []model.SearchRecord
	LastSearchID                  *uuid.UUID
	LocalRuntime                  string
	LocalModel                    string
	LocalOnline                   bool
	GroqEnabled                   bool
	NeedsSetup                    bool
	NeedsBrowserlessPrompt        bool
	HasBrowserlessKey             bool
	PythonBrowserlessKeyAvailable bool
	NeedsMonidPrompt              bool
	InferenceBackend              model.InferenceBackend
	HasGroqKey                    bool
	HasMonidKey                   bool
	EnabledProviders              []model.Provider
	UnavailableProviders          map[model.Provider]string
	ProviderNotes                 map[model.Provider]string
}

// EventSink receives incremental adapter events during a search or enrichment run.
type EventSink interface {
	OnAdapterEvent(ev model.AdapterEvent)
}

// SearchOptions describes a user-initiated search request from the UI.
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

// Controller defines the backend operations consumed by the TUI.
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
	LoadSearch(ctx context.Context, searchID uuid.UUID) error
	OpenURL(rawURL string) error
	RunDoctor(ctx context.Context) error
	SaveSetup(ctx context.Context, backend model.InferenceBackend, groqKey string) error
	SaveBrowserlessKey(ctx context.Context, key string, usePythonKey bool) error
	SaveMonidKey(ctx context.Context, apiKey string) error
	SetMode(mode model.Mode)
	SetGeo(geo string)
	ToggleProvider(p model.Provider)
}

// Run launches the interactive terminal UI bound to ctrl until the user quits or ctx is cancelled.
func Run(ctx context.Context, ctrl Controller) error {
	if ctrl == nil {
		return errors.New("ui: controller is nil")
	}
	return runProgram(ctx, ctrl)
}
