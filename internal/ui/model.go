package ui

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
)

const (
	splitBreakpoint  = 100
	maxHomeTrends    = 6
	defaultWidth     = 120
	defaultHeight    = 36
	eventChannelSize = 128
)

type viewKind int

const (
	viewSetup viewKind = iota
	viewHome
	viewResearch
	viewTrending
	viewHistory
	viewHealth
)

type setupStep int

const (
	setupStepChoose setupStep = iota
	setupStepKey
	setupStepMonid
	setupStepMonidKey
	setupStepBrowserless
)

type homeSubMode int

const (
	homeModeInput homeSubMode = iota
	homeModeTrends
	homeModeGeo
	homeModeSources
)

type researchPane int

const (
	paneSources researchPane = iota
	paneReport
)

type overlayKind int

const (
	overlayNone overlayKind = iota
	overlayHelp
	overlayGroqConfirm
)

type slashCommand struct {
	name string
	desc string
}

var slashCommands = []slashCommand{
	{name: "/quick", desc: "quick mode · faster"},
	{name: "/deep", desc: "deep mode · thorough"},
	{name: "/local", desc: "local ai · $0.00"},
	{name: "/cloud", desc: "cloud (groq)"},
	{name: "/key", desc: "paste groq api key"},
	{name: "/browserless", desc: "Google AI Mode API key"},
	{name: "/monid", desc: "paste monid api key (reddit & x)"},
	{name: "/geo", desc: "set region (e.g. /geo US)"},
	{name: "/sources", desc: "toggle web / reddit / x / trends"},
	{name: "/trends", desc: "latest trending now list"},
	{name: "/history", desc: "saved searches"},
	{name: "/health", desc: "provider status & doctor"},
	{name: "/export", desc: "export last report (markdown)"},
	{name: "/setup", desc: "re-run first-launch setup"},
	{name: "/quit", desc: "exit fusion"},
}

var geoChoices = []string{"IN", "US", "GB", "DE", "JP", "CA", "AU"}

type providerChoice struct {
	provider model.Provider
	label    string
}

var defaultProviderChoices = []providerChoice{
	{provider: model.ProviderGoogle, label: "web"},
	{provider: model.ProviderReddit, label: "reddit"},
	{provider: model.ProviderX, label: "x"},
	{provider: model.ProviderTopicTrends, label: "trends"},
}

// Async messages
type adapterEventMsg struct {
	ev model.AdapterEvent
}

type searchDoneMsg struct {
	err error
}

type trendsLoadedMsg struct {
	items []model.TrendingNowItem
	stale bool
	err   error
}

type healthLoadedMsg struct {
	health   []model.AdapterHealth
	manifest []model.AdapterManifestEntry
	smoke    []model.SmokeTestRun
	err      error
}

type doctorDoneMsg struct {
	err error
}

type exportDoneMsg struct {
	path string
	err  error
}

type loadSearchDoneMsg struct {
	err error
}

type groqDoneMsg struct {
	report *model.Report
	err    error
}

type openURLDoneMsg struct {
	err error
}

type setupSavedMsg struct {
	backend model.InferenceBackend
	hasKey  bool
	err     error
}

type browserlessSavedMsg struct {
	skipped bool
	err     error
}

type monidSavedMsg struct {
	skipped bool
	err     error
}

type chanEventSink struct {
	ctx context.Context
	ch  chan model.AdapterEvent
}

func (s *chanEventSink) OnAdapterEvent(ev model.AdapterEvent) {
	if s == nil || s.ch == nil {
		return
	}
	select {
	case s.ch <- ev:
	case <-s.ctx.Done():
	}
}

// Model implements tea.Model for the calm, minimal pure-black fusion TUI.
type Model struct {
	ctx   context.Context
	ctrl  Controller
	theme themeStyles

	state  ViewState
	width  int
	height int

	view    viewKind
	overlay overlayKind

	// Setup state (first launch or /setup or /key or /monid)
	setupStep         setupStep
	setupIdx          int
	monidIdx          int
	setupCancelToHome bool
	keyReturnHome     bool
	monidReturnHome   bool
	keyInput          textinput.Model
	monidInput        textinput.Model
	browserlessInput  textinput.Model
	setupErr          string

	// Home state
	input       textinput.Model
	homeMode    homeSubMode
	trendChip   int
	paletteIdx  int
	geoIdx      int
	sourceOpt   int
	enabledProv map[model.Provider]bool

	// Research state
	resPane      researchPane
	sourceIdx    int
	sourceTop    int
	reportScroll int
	citationIdx  int
	highlightSrc string

	// Secondary view cursors
	trendIdx   int
	historyIdx int
	diagScroll int

	// Async / status state
	loading       bool
	trendsLoading bool
	statusNotice  string
	errorNotice   string
	eventCh       chan model.AdapterEvent
	errCh         chan error
	searchCancel  context.CancelFunc
	lastErr       error
	quitting      bool
}

// NewModel constructs the Bubble Tea model initialized from ctrl.State().
func NewModel(ctx context.Context, ctrl Controller) Model {
	if ctx == nil {
		ctx = context.Background()
	}
	th := newTheme()

	ti := textinput.New()
	ti.Placeholder = "ask anything…"
	ti.Prompt = ""
	ti.CharLimit = 512
	ti.TextStyle = th.text
	ti.PlaceholderStyle = th.whisper
	ti.Cursor.Style = th.mint
	ti.Cursor.TextStyle = th.text

	ki := textinput.New()
	ki.Placeholder = "gsk_…"
	ki.Prompt = ""
	ki.CharLimit = 256
	ki.EchoMode = textinput.EchoPassword
	ki.EchoCharacter = '•'
	ki.TextStyle = th.text
	ki.PlaceholderStyle = th.whisper
	ki.Cursor.Style = th.mint
	ki.Cursor.TextStyle = th.text

	mi := textinput.New()
	mi.Placeholder = "monid api key…"
	mi.Prompt = ""
	mi.CharLimit = 256
	mi.EchoMode = textinput.EchoPassword
	mi.EchoCharacter = '•'
	mi.TextStyle = th.text
	mi.PlaceholderStyle = th.whisper
	mi.Cursor.Style = th.mint
	mi.Cursor.TextStyle = th.text

	bi := textinput.New()
	bi.Placeholder = "Browserless API key…"
	bi.Prompt = ""
	bi.EchoMode = textinput.EchoPassword
	bi.EchoCharacter = '•'
	bi.CharLimit = 512
	bi.TextStyle = th.text
	bi.PlaceholderStyle = th.whisper
	bi.Cursor.Style = th.mint
	bi.Cursor.TextStyle = th.text

	st := ViewState{
		Screen:           ScreenHome,
		Mode:             model.ModeQuick,
		Geo:              "IN",
		TimeRange:        model.TimeRangeMonth,
		InferenceBackend: model.InferenceLocal,
	}
	if ctrl != nil {
		st = normalizeState(ctrl.State())
	}
	if st.Query != "" {
		ti.SetValue(st.Query)
	}

	enabled := map[model.Provider]bool{
		model.ProviderGoogle:      true,
		model.ProviderReddit:      true,
		model.ProviderX:           true,
		model.ProviderTopicTrends: st.Demo,
	}
	if len(st.EnabledProviders) > 0 {
		for k := range enabled {
			enabled[k] = false
		}
		for _, p := range st.EnabledProviders {
			enabled[p] = true
		}
	}

	for p := range st.UnavailableProviders {
		enabled[p] = false
	}
	v := screenToView(st.Screen)
	initSetupStep := setupStepChoose
	if st.NeedsSetup {
		v = viewSetup
		initSetupStep = setupStepChoose
	} else if st.NeedsMonidPrompt && !st.HasMonidKey {
		v = viewSetup
		initSetupStep = setupStepMonid
	} else if st.NeedsBrowserlessPrompt && !st.HasBrowserlessKey {
		v = viewSetup
		initSetupStep = setupStepBrowserless
		bi.Focus()
	}

	m := Model{
		ctx:              ctx,
		ctrl:             ctrl,
		theme:            th,
		state:            st,
		width:            defaultWidth,
		height:           defaultHeight,
		view:             v,
		setupStep:        initSetupStep,
		input:            ti,
		keyInput:         ki,
		monidInput:       mi,
		browserlessInput: bi,
		homeMode:         homeModeInput,
		enabledProv:      enabled,
		loading:          st.Loading,
		trendsLoading:    ctrl != nil && !st.DashboardOff && v != viewSetup && len(st.TrendingNow) == 0,
	}
	if st.Screen == ScreenEvidence {
		m.resPane = paneSources
	} else {
		m.resPane = paneReport
	}
	if m.view == viewHome {
		m.input.Focus()
	}
	m.updateInputWidths()
	return m
}

func screenToView(s Screen) viewKind {
	switch s {
	case ScreenResults, ScreenEvidence:
		return viewResearch
	case ScreenTrends:
		return viewTrending
	case ScreenHistory:
		return viewHistory
	case ScreenHealth:
		return viewHealth
	default:
		return viewHome
	}
}

func normalizeState(st ViewState) ViewState {
	if !st.Mode.Valid() {
		st.Mode = model.ModeQuick
	}
	if !st.TimeRange.Valid() {
		st.TimeRange = model.TimeRangeMonth
	}
	if st.Geo == "" {
		st.Geo = "IN"
	}
	if !st.InferenceBackend.Valid() {
		if st.GroqEnabled {
			st.InferenceBackend = model.InferenceGroq
		} else {
			st.InferenceBackend = model.InferenceLocal
		}
	}
	if st.SourceCounts == nil {
		st.SourceCounts = make(map[model.Provider]int)
	}
	if st.SourcesByID == nil {
		st.SourcesByID = make(map[string]model.Source, len(st.Sources))
		for _, src := range st.Sources {
			st.SourcesByID[src.ID] = src
		}
	}
	return st
}

func runProgram(ctx context.Context, ctrl Controller) error {
	m := NewModel(ctx, ctrl)
	p := tea.NewProgram(
		m,
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
		tea.WithContext(ctx),
	)
	_, err := p.Run()
	if err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// Init loads live trends/health when not yet populated (skipped while waiting on first-run setup).
func (m Model) Init() tea.Cmd {
	if m.view == viewSetup {
		return nil
	}
	var cmds []tea.Cmd
	if m.ctrl != nil && !m.state.DashboardOff && len(m.state.TrendingNow) == 0 {
		cmds = append(cmds, m.fetchTrendsCmd(m.state.Geo, 10, m.state.Demo))
	}
	if m.ctrl != nil && len(m.state.AdapterHealth) == 0 {
		cmds = append(cmds, m.fetchHealthCmd())
	}
	return tea.Batch(cmds...)
}

func (m *Model) updateInputWidths() {
	boxW := m.homeBoxWidth(m.width - 1)
	w := boxW - 7
	if w < 16 {
		w = 16
	}
	m.input.Width = w

	kw := m.setupBoxWidth(m.width-1) - 5
	if kw < 16 {
		kw = 16
	}
	m.keyInput.Width = kw
	m.monidInput.Width = kw
	m.browserlessInput.Width = kw
}

func (m Model) homeBoxWidth(w int) int {
	bw := w - 8
	if bw > 74 {
		bw = 74
	}
	if bw < 28 {
		bw = w - 2
	}
	if bw < 20 {
		bw = 20
	}
	return bw
}

func (m Model) setupBoxWidth(w int) int {
	bw := 46
	if bw > w-6 {
		bw = w - 6
	}
	if bw < 22 {
		bw = 22
	}
	return bw
}

func (m *Model) syncFromController() {
	if m.ctrl == nil {
		return
	}
	st := normalizeState(m.ctrl.State())
	m.state = st
	m.loading = st.Loading
	if len(st.EnabledProviders) > 0 {
		for k := range m.enabledProv {
			m.enabledProv[k] = false
		}
		for _, p := range st.EnabledProviders {
			m.enabledProv[p] = true
		}
	}
	if st.ErrorMessage != "" {
		m.errorNotice = st.ErrorMessage
	}
}

func (m Model) paletteOpen() bool {
	return m.view == viewHome && m.homeMode == homeModeInput && strings.HasPrefix(m.input.Value(), "/")
}

func (m Model) filteredCommands() []slashCommand {
	val := strings.TrimSpace(m.input.Value())
	if !strings.HasPrefix(val, "/") {
		return slashCommands
	}
	token := strings.ToLower(strings.Fields(val)[0])
	var out []slashCommand
	for _, c := range slashCommands {
		if strings.HasPrefix(c.name, token) || strings.Contains(strings.ToLower(c.desc), strings.TrimPrefix(token, "/")) {
			out = append(out, c)
		}
	}
	return out
}

func (m Model) homeTrends() []model.TrendingNowItem {
	if len(m.state.TrendingNow) > maxHomeTrends {
		return m.state.TrendingNow[:maxHomeTrends]
	}
	return m.state.TrendingNow
}

func (m Model) selectedProviders() []model.Provider {
	var out []model.Provider
	for _, ch := range defaultProviderChoices {
		if m.enabledProv[ch.provider] {
			out = append(out, ch.provider)
		}
	}
	if len(out) == 0 {
		out = append(out, model.ProviderGoogle)
	}
	return out
}

func (m Model) activeBackendLabel() string {
	if m.state.Demo {
		return "demo"
	}
	if m.state.InferenceBackend == model.InferenceGroq {
		return "groq"
	}
	return "local"
}

func (m *Model) fillQueryAndFocus(q string) {
	clean := sanitizeOneLine(q)
	m.input.SetValue(clean)
	m.input.CursorEnd()
	m.state.Query = clean
	m.view = viewHome
	m.state.Screen = ScreenHome
	m.homeMode = homeModeInput
	m.input.Focus()
	m.statusNotice = "enter to search"
	m.errorNotice = ""
}

func (m *Model) toggleProviderLocal(p model.Provider) {
	if reason := m.state.UnavailableProviders[p]; reason != "" {
		m.statusNotice = formatProviderName(p) + " · " + reason
		return
	}
	currently := m.enabledProv[p]
	if currently {
		count := 0
		for _, v := range m.enabledProv {
			if v {
				count++
			}
		}
		if count <= 1 {
			m.statusNotice = "keep at least one source enabled"
			return
		}
	}
	m.enabledProv[p] = !currently
	if m.ctrl != nil {
		m.ctrl.ToggleProvider(p)
	}
	word := "enabled"
	if !m.enabledProv[p] {
		word = "disabled"
	}
	m.statusNotice = fmt.Sprintf("%s %s", formatProviderName(p), word)
}

func (m *Model) openKeyInput(returnHome bool) {
	m.view = viewSetup
	m.setupStep = setupStepKey
	m.keyReturnHome = returnHome
	m.monidReturnHome = false
	m.setupCancelToHome = returnHome
	m.setupErr = ""
	m.keyInput.SetValue("")
	m.keyInput.Focus()
	m.monidInput.Blur()
	m.input.Blur()
}

func (m *Model) openBrowserlessInput() {
	m.view = viewSetup
	m.setupStep = setupStepBrowserless
	m.setupErr = ""
	m.browserlessInput.SetValue("")
	m.input.Blur()
	m.browserlessInput.Focus()
}

func (m Model) saveBrowserlessCmd(key string, reuse bool) tea.Cmd {
	return func() tea.Msg {
		if m.ctrl == nil {
			return browserlessSavedMsg{err: errors.New("no controller configured")}
		}
		return browserlessSavedMsg{skipped: key == "" && !reuse, err: m.ctrl.SaveBrowserlessKey(m.ctx, key, reuse)}
	}
}

func (m *Model) openMonidInput(returnHome bool) {
	m.view = viewSetup
	m.setupStep = setupStepMonidKey
	m.monidReturnHome = returnHome
	m.keyReturnHome = false
	m.setupCancelToHome = returnHome
	m.setupErr = ""
	m.monidInput.SetValue("")
	m.monidInput.Focus()
	m.keyInput.Blur()
	m.input.Blur()
}

func (m *Model) startSearch(query string) tea.Cmd {
	q := strings.TrimSpace(sanitizeOneLine(query))
	if q == "" {
		m.statusNotice = "type a question first"
		return nil
	}
	if m.ctrl == nil {
		m.errorNotice = "no controller configured"
		return nil
	}
	if m.searchCancel != nil {
		m.searchCancel()
	}

	m.input.Blur()
	m.state.Query = q
	m.view = viewResearch
	m.state.Screen = ScreenResults
	m.loading = true
	m.state.Loading = true
	m.errorNotice = ""
	m.statusNotice = "researching…"
	m.sourceIdx, m.sourceTop = 0, 0
	m.reportScroll = 0
	m.citationIdx = 0
	m.highlightSrc = ""
	m.state.Report = nil
	m.state.Sources = nil
	m.state.SourcesByID = make(map[string]model.Source)
	m.state.SourceCounts = make(map[model.Provider]int)
	m.state.ProviderStatuses = nil
	m.state.TopicTrend = nil
	m.state.DegradedBanners = nil

	searchCtx, cancel := context.WithCancel(m.ctx)
	m.searchCancel = cancel

	eventCh := make(chan model.AdapterEvent, eventChannelSize)
	errCh := make(chan error, 1)
	m.eventCh = eventCh
	m.errCh = errCh

	useGroq := m.state.InferenceBackend == model.InferenceGroq
	opts := SearchOptions{
		Query:       q,
		Mode:        m.state.Mode,
		Providers:   m.selectedProviders(),
		Geo:         m.state.Geo,
		TimeRange:   m.state.TimeRange,
		Demo:        m.state.Demo,
		UseGroq:     useGroq,
		ConfirmGroq: useGroq,
	}

	sink := &chanEventSink{ctx: searchCtx, ch: eventCh}
	ctrl := m.ctrl
	go func() {
		err := ctrl.Search(searchCtx, opts, sink)
		close(eventCh)
		errCh <- err
		close(errCh)
	}()

	return waitNextAdapterEvent(eventCh, errCh)
}

func (m *Model) startRetry() tea.Cmd {
	if m.ctrl == nil {
		return nil
	}
	if m.searchCancel != nil {
		m.searchCancel()
	}
	m.loading = true
	m.state.Loading = true
	m.errorNotice = ""
	m.statusNotice = "retrying…"
	searchCtx, cancel := context.WithCancel(m.ctx)
	m.searchCancel = cancel

	eventCh := make(chan model.AdapterEvent, eventChannelSize)
	errCh := make(chan error, 1)
	m.eventCh = eventCh
	m.errCh = errCh

	sink := &chanEventSink{ctx: searchCtx, ch: eventCh}
	ctrl := m.ctrl
	go func() {
		err := ctrl.Retry(searchCtx, sink)
		close(eventCh)
		errCh <- err
		close(errCh)
	}()
	return waitNextAdapterEvent(eventCh, errCh)
}

func waitNextAdapterEvent(eventCh chan model.AdapterEvent, errCh chan error) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-eventCh
		if ok {
			return adapterEventMsg{ev: ev}
		}
		err := <-errCh
		return searchDoneMsg{err: err}
	}
}

func (m Model) saveSetupCmd(backend model.InferenceBackend, key string) tea.Cmd {
	ctrl := m.ctrl
	ctx := m.ctx
	hasKey := strings.TrimSpace(key) != ""
	return func() tea.Msg {
		if ctrl == nil {
			return setupSavedMsg{backend: backend, hasKey: hasKey, err: errors.New("no controller configured")}
		}
		return setupSavedMsg{
			backend: backend,
			hasKey:  hasKey,
			err:     ctrl.SaveSetup(ctx, backend, key),
		}
	}
}

func (m Model) saveMonidCmd(key string) tea.Cmd {
	ctrl := m.ctrl
	ctx := m.ctx
	trimmed := strings.TrimSpace(key)
	return func() tea.Msg {
		if ctrl == nil {
			return monidSavedMsg{skipped: trimmed == "", err: errors.New("no controller configured")}
		}
		return monidSavedMsg{
			skipped: trimmed == "",
			err:     ctrl.SaveMonidKey(ctx, trimmed),
		}
	}
}

func (m Model) fetchTrendsCmd(geo string, limit int, demo bool) tea.Cmd {
	ctrl := m.ctrl
	ctx := m.ctx
	return func() tea.Msg {
		items, stale, err := ctrl.TrendingNow(ctx, geo, limit, demo)
		return trendsLoadedMsg{items: items, stale: stale, err: err}
	}
}

func (m Model) fetchHealthCmd() tea.Cmd {
	ctrl := m.ctrl
	ctx := m.ctx
	return func() tea.Msg {
		h, mf, sm, err := ctrl.Health(ctx)
		return healthLoadedMsg{health: h, manifest: mf, smoke: sm, err: err}
	}
}

func (m Model) runDoctorCmd() tea.Cmd {
	ctrl := m.ctrl
	ctx := m.ctx
	return func() tea.Msg {
		return doctorDoneMsg{err: ctrl.RunDoctor(ctx)}
	}
}

func (m Model) exportCmd(id uuid.UUID) tea.Cmd {
	ctrl := m.ctrl
	ctx := m.ctx
	return func() tea.Msg {
		path, err := ctrl.Export(ctx, ExportOptions{
			SearchID: id,
			Format:   "markdown",
		})
		return exportDoneMsg{path: path, err: err}
	}
}

func (m Model) loadSearchCmd(id uuid.UUID) tea.Cmd {
	ctrl := m.ctrl
	ctx := m.ctx
	return func() tea.Msg {
		return loadSearchDoneMsg{err: ctrl.LoadSearch(ctx, id)}
	}
}

func (m Model) resynthGroqCmd(id uuid.UUID) tea.Cmd {
	ctrl := m.ctrl
	ctx := m.ctx
	return func() tea.Msg {
		rep, err := ctrl.ReSynthGroq(ctx, id, true)
		return groqDoneMsg{report: rep, err: err}
	}
}

func (m Model) openURLCmd(rawURL string) tea.Cmd {
	ctrl := m.ctrl
	return func() tea.Msg {
		return openURLDoneMsg{err: ctrl.OpenURL(rawURL)}
	}
}

func (m *Model) applyAdapterEvent(ev model.AdapterEvent) {
	if ev.Source != nil {
		src := *ev.Source
		if m.state.SourcesByID == nil {
			m.state.SourcesByID = make(map[string]model.Source)
		}
		replaced := false
		for i := range m.state.Sources {
			if src.ID != "" && m.state.Sources[i].ID == src.ID {
				m.state.Sources[i] = src
				replaced = true
				break
			}
		}
		if !replaced {
			m.state.Sources = append(m.state.Sources, src)
		}
		if src.ID != "" {
			m.state.SourcesByID[src.ID] = src
		}
		counts := make(map[model.Provider]int)
		for _, s := range m.state.Sources {
			counts[s.Provider]++
		}
		m.state.SourceCounts = counts
	}
	if ev.Trend != nil {
		t := *ev.Trend
		m.state.TopicTrend = &t
	}
	if ev.Status != nil {
		ps := *ev.Status
		replaced := false
		for i := range m.state.ProviderStatuses {
			if m.state.ProviderStatuses[i].Provider == ps.Provider && m.state.ProviderStatuses[i].AdapterSlug == ps.AdapterSlug {
				m.state.ProviderStatuses[i] = ps
				replaced = true
				break
			}
		}
		if !replaced {
			m.state.ProviderStatuses = append(m.state.ProviderStatuses, ps)
		}
		if ps.State.IsDegraded() {
			reason := string(ps.State)
			if ps.DegradedReason != nil && *ps.DegradedReason != "" {
				reason = sanitizeOneLine(*ps.DegradedReason)
			}
			label := formatProviderName(ps.Provider)
			banner := fmt.Sprintf("%s: %s", label, reason)
			found := false
			for _, b := range m.state.DegradedBanners {
				if strings.HasPrefix(b, label+":") {
					found = true
					break
				}
			}
			if !found {
				m.state.DegradedBanners = append(m.state.DegradedBanners, banner)
			}
		}
	}
}

// Update handles Bubble Tea messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.MouseMsg:
		m.handleResearchMouse(msg)
		return m, nil

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.updateInputWidths()
		return m, nil

	case setupSavedMsg:
		if msg.err != nil {
			m.setupErr = sanitizeOneLine(msg.err.Error())
			return m, nil
		}
		m.keyInput.SetValue("")
		m.keyInput.Blur()
		m.setupErr = ""
		m.syncFromController()
		m.state.NeedsSetup = false
		m.state.InferenceBackend = msg.backend
		m.state.GroqEnabled = msg.backend == model.InferenceGroq
		if msg.hasKey {
			m.state.HasGroqKey = true
		}
		// During first-run / /setup flow, offer Monid next if no key is configured yet.
		if !m.keyReturnHome && !m.state.HasMonidKey && m.state.NeedsMonidPrompt {
			m.setupStep = setupStepMonid
			m.monidIdx = 0
			m.view = viewSetup
			return m, nil
		}
		if !m.keyReturnHome && m.state.NeedsBrowserlessPrompt && !m.state.HasBrowserlessKey {
			m.openBrowserlessInput()
			return m, nil
		}
		m.keyReturnHome = false
		if msg.backend == model.InferenceGroq {
			m.statusNotice = "cloud (groq) ready"
		} else {
			m.statusNotice = "local ai ready"
		}
		return m.finishSetup()

	case monidSavedMsg:
		if msg.err != nil {
			m.setupErr = sanitizeOneLine(msg.err.Error())
			return m, nil
		}
		m.monidInput.SetValue("")
		m.monidInput.Blur()
		m.monidReturnHome = false
		m.setupCancelToHome = false
		m.setupErr = ""
		m.syncFromController()
		m.state.NeedsMonidPrompt = false
		if !msg.skipped {
			m.state.HasMonidKey = true
			m.statusNotice = "monid ready"
		} else {
			m.statusNotice = "using configured social sources"
		}
		if m.state.NeedsBrowserlessPrompt && !m.state.HasBrowserlessKey {
			m.openBrowserlessInput()
			return m, nil
		}
		return m.finishSetup()

	case browserlessSavedMsg:
		if msg.err != nil {
			m.setupErr = sanitizeOneLine(msg.err.Error())
			return m, nil
		}
		m.browserlessInput.SetValue("")
		m.browserlessInput.Blur()
		m.syncFromController()
		m.state.NeedsBrowserlessPrompt = false
		m.statusNotice = "using standard web search"
		if !msg.skipped || m.state.HasBrowserlessKey {
			m.statusNotice = "Google AI Mode · Browserless"
		}
		return m.finishSetup()

	case adapterEventMsg:
		m.applyAdapterEvent(msg.ev)
		if m.eventCh != nil && m.errCh != nil {
			return m, waitNextAdapterEvent(m.eventCh, m.errCh)
		}
		return m, nil

	case searchDoneMsg:
		m.loading = false
		m.state.Loading = false
		m.eventCh = nil
		m.errCh = nil
		if m.searchCancel != nil {
			m.searchCancel()
			m.searchCancel = nil
		}
		m.lastErr = msg.err
		m.syncFromController()
		if m.state.Report == nil && len(m.state.Sources) > 0 {
			m.resPane = paneSources
			for _, src := range m.state.Sources {
				if src.IsGoogleAIAnswer() {
					m.resPane = paneReport
					break
				}
			}
		}
		switch {
		case errors.Is(msg.err, context.Canceled):
			m.statusNotice = "cancelled"
		case msg.err != nil:
			m.errorNotice = sanitizeOneLine(msg.err.Error())
		default:
			m.statusNotice = ""
		}
		return m, nil

	case trendsLoadedMsg:
		m.trendsLoading = false
		if msg.err != nil {
			if len(m.state.TrendingNow) == 0 {
				m.statusNotice = ""
			}
			return m, nil
		}
		if msg.items != nil {
			m.state.TrendingNow = msg.items
		}
		m.state.TrendsStale = msg.stale
		now := time.Now()
		m.state.TrendsFetchedAt = &now
		return m, nil

	case healthLoadedMsg:
		if msg.err == nil {
			if msg.health != nil {
				m.state.AdapterHealth = msg.health
			}
			if msg.manifest != nil {
				m.state.Manifest = msg.manifest
			}
			if msg.smoke != nil {
				m.state.RecentSmokeTests = msg.smoke
			}
		}
		return m, nil

	case doctorDoneMsg:
		if msg.err != nil {
			m.errorNotice = sanitizeOneLine(msg.err.Error())
			return m, nil
		}
		m.statusNotice = "health refreshed"
		m.syncFromController()
		if m.ctrl != nil {
			return m, m.fetchHealthCmd()
		}
		return m, nil

	case exportDoneMsg:
		if msg.err != nil {
			m.errorNotice = sanitizeOneLine(msg.err.Error())
		} else {
			m.statusNotice = "saved " + sanitizeOneLine(msg.path)
		}
		return m, nil

	case loadSearchDoneMsg:
		if msg.err != nil {
			m.errorNotice = sanitizeOneLine(msg.err.Error())
			return m, nil
		}
		m.errorNotice = ""
		m.syncFromController()
		m.view = viewResearch
		m.state.Screen = ScreenResults
		m.sourceIdx, m.sourceTop = 0, 0
		m.reportScroll = 0
		m.citationIdx = 0
		m.statusNotice = ""
		return m, nil

	case groqDoneMsg:
		m.loading = false
		if msg.err != nil {
			m.errorNotice = sanitizeOneLine(msg.err.Error())
			return m, nil
		}
		if msg.report != nil {
			m.state.Report = msg.report
		}
		m.syncFromController()
		m.statusNotice = "re-synthesized via groq"
		return m, nil

	case openURLDoneMsg:
		if msg.err != nil {
			m.errorNotice = sanitizeOneLine(msg.err.Error())
		} else {
			m.statusNotice = "opened in browser"
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	if m.view == viewSetup && m.setupStep == setupStepKey {
		var cmd tea.Cmd
		m.keyInput, cmd = m.keyInput.Update(msg)
		return m, cmd
	}
	if m.view == viewSetup && m.setupStep == setupStepBrowserless {
		var cmd tea.Cmd
		m.browserlessInput, cmd = m.browserlessInput.Update(msg)
		return m, cmd
	}
	if m.view == viewSetup && m.setupStep == setupStepMonidKey {
		var cmd tea.Cmd
		m.monidInput, cmd = m.monidInput.Update(msg)
		return m, cmd
	}
	if m.view == viewHome && m.homeMode == homeModeInput {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.state.Query = m.input.Value()
		return m, cmd
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if key == "ctrl+c" {
		if m.searchCancel != nil {
			m.searchCancel()
		}
		if m.ctrl != nil && m.loading {
			m.ctrl.Cancel()
		}
		m.quitting = true
		return m, tea.Quit
	}

	// Overlays first.
	if m.overlay == overlayHelp {
		if key == "esc" || key == "?" || key == "q" || key == "enter" {
			m.overlay = overlayNone
		}
		return m, nil
	}
	if m.overlay == overlayGroqConfirm {
		switch key {
		case "y", "Y":
			m.overlay = overlayNone
			if m.state.GroqEnabled && m.state.LastSearchID != nil && m.ctrl != nil {
				m.loading = true
				m.statusNotice = "re-synthesizing via groq…"
				return m, m.resynthGroqCmd(*m.state.LastSearchID)
			}
		case "n", "N", "esc", "q":
			m.overlay = overlayNone
			m.statusNotice = "cancelled"
		}
		return m, nil
	}

	switch m.view {
	case viewSetup:
		return m.handleSetupKey(msg)
	case viewHome:
		return m.handleHomeKey(msg)
	case viewResearch:
		return m.handleResearchKey(key)
	case viewTrending:
		return m.handleTrendingKey(key)
	case viewHistory:
		return m.handleHistoryKey(key)
	case viewHealth:
		return m.handleHealthKey(key)
	}
	return m, nil
}

func (m Model) finishSetup() (tea.Model, tea.Cmd) {
	m.setupCancelToHome = false
	m.setupErr = ""
	m.errorNotice = ""
	m.view = viewHome
	m.state.Screen = ScreenHome
	m.homeMode = homeModeInput
	m.input.SetValue("")
	m.input.Focus()
	var cmds []tea.Cmd
	if m.ctrl != nil && !m.state.DashboardOff && len(m.state.TrendingNow) == 0 {
		m.trendsLoading = true
		cmds = append(cmds, m.fetchTrendsCmd(m.state.Geo, 10, m.state.Demo))
	}
	if m.ctrl != nil && len(m.state.AdapterHealth) == 0 {
		cmds = append(cmds, m.fetchHealthCmd())
	}
	return m, tea.Batch(cmds...)
}

func (m Model) handleSetupKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.setupStep == setupStepChoose {
		switch key {
		case "up", "k":
			m.setupIdx = 0
		case "down", "j":
			m.setupIdx = 1
		case "enter":
			if m.setupIdx == 0 {
				return m, m.saveSetupCmd(model.InferenceLocal, "")
			}
			if m.state.HasGroqKey {
				return m, m.saveSetupCmd(model.InferenceGroq, "")
			}
			m.setupStep = setupStepKey
			m.setupErr = ""
			m.keyInput.SetValue("")
			m.keyInput.Focus()
		case "esc", "q":
			if m.setupCancelToHome {
				m.setupCancelToHome = false
				m.view = viewHome
				m.homeMode = homeModeInput
				m.input.Focus()
				return m, nil
			}
			m.quitting = true
			return m, tea.Quit
		}
		return m, nil
	}

	if m.setupStep == setupStepBrowserless {
		switch key {
		case "esc":
			m.browserlessInput.SetValue("")
			if !m.state.NeedsBrowserlessPrompt {
				m.browserlessInput.Blur()
				return m.finishSetup()
			}
			return m, m.saveBrowserlessCmd("", false)
		case "ctrl+r":
			if m.state.PythonBrowserlessKeyAvailable {
				return m, m.saveBrowserlessCmd("", true)
			}
			return m, nil
		case "enter":
			raw := strings.TrimSpace(m.browserlessInput.Value())
			if raw == "" {
				m.setupErr = "paste a key or press esc to skip"
				return m, nil
			}
			return m, m.saveBrowserlessCmd(raw, false)
		default:
			var cmd tea.Cmd
			m.browserlessInput, cmd = m.browserlessInput.Update(msg)
			return m, cmd
		}
	}
	if m.setupStep == setupStepMonid {
		switch key {
		case "up", "k":
			m.monidIdx = 0
		case "down", "j":
			m.monidIdx = 1
		case "enter":
			if m.monidIdx == 0 {
				m.setupStep = setupStepMonidKey
				m.setupErr = ""
				m.monidInput.SetValue("")
				m.monidInput.Focus()
				return m, nil
			}
			return m, m.saveMonidCmd("")
		case "esc", "q":
			if m.setupCancelToHome {
				m.setupCancelToHome = false
				m.view = viewHome
				m.homeMode = homeModeInput
				m.input.Focus()
				return m, nil
			}
			return m, m.saveMonidCmd("")
		}
		return m, nil
	}

	if m.setupStep == setupStepMonidKey {
		switch key {
		case "esc":
			m.monidInput.SetValue("")
			m.monidInput.Blur()
			m.setupErr = ""
			if m.monidReturnHome {
				m.monidReturnHome = false
				m.setupCancelToHome = false
				m.view = viewHome
				m.homeMode = homeModeInput
				m.input.Focus()
			} else {
				m.setupStep = setupStepMonid
			}
			return m, nil
		case "enter":
			raw := strings.TrimSpace(m.monidInput.Value())
			if raw == "" {
				m.setupErr = "monid api key cannot be empty"
				return m, nil
			}
			m.setupErr = ""
			return m, m.saveMonidCmd(raw)
		default:
			var cmd tea.Cmd
			m.monidInput, cmd = m.monidInput.Update(msg)
			return m, cmd
		}
	}

	// setupStepKey: masked Groq API key paste.
	switch key {
	case "esc":
		m.keyInput.SetValue("")
		m.keyInput.Blur()
		m.setupErr = ""
		if m.keyReturnHome {
			m.keyReturnHome = false
			m.setupCancelToHome = false
			m.view = viewHome
			m.homeMode = homeModeInput
			m.input.Focus()
		} else {
			m.setupStep = setupStepChoose
		}
		return m, nil
	case "enter":
		raw := strings.TrimSpace(m.keyInput.Value())
		if raw == "" {
			m.setupErr = "api key cannot be empty"
			return m, nil
		}
		m.setupErr = ""
		return m, m.saveSetupCmd(model.InferenceGroq, raw)
	default:
		var cmd tea.Cmd
		m.keyInput, cmd = m.keyInput.Update(msg)
		return m, cmd
	}
}

func (m Model) handleHomeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Mini pickers opened from /geo and /sources.
	if m.homeMode == homeModeGeo {
		switch key {
		case "esc":
			m.homeMode = homeModeInput
			m.input.Focus()
		case "up", "k":
			m.geoIdx = (m.geoIdx - 1 + len(geoChoices)) % len(geoChoices)
		case "down", "j":
			m.geoIdx = (m.geoIdx + 1) % len(geoChoices)
		case "enter":
			geo := geoChoices[clampInt(m.geoIdx, 0, len(geoChoices)-1)]
			m.state.Geo = geo
			if m.ctrl != nil {
				m.ctrl.SetGeo(geo)
			}
			m.homeMode = homeModeInput
			m.input.SetValue("")
			m.input.Focus()
			m.statusNotice = "region set to " + geo
			if m.ctrl != nil {
				m.trendsLoading = true
				return m, m.fetchTrendsCmd(geo, 10, m.state.Demo)
			}
		}
		return m, nil
	}

	if m.homeMode == homeModeSources {
		switch key {
		case "esc":
			m.homeMode = homeModeInput
			m.input.Focus()
		case "up", "k":
			m.sourceOpt = (m.sourceOpt - 1 + len(defaultProviderChoices)) % len(defaultProviderChoices)
		case "down", "j":
			m.sourceOpt = (m.sourceOpt + 1) % len(defaultProviderChoices)
		case "enter", " ":
			m.toggleProviderLocal(defaultProviderChoices[m.sourceOpt].provider)
		}
		return m, nil
	}

	// Browsing trends list below the input box.
	if m.homeMode == homeModeTrends {
		trends := m.homeTrends()
		switch key {
		case "q":
			m.quitting = true
			return m, tea.Quit
		case "?":
			m.overlay = overlayHelp
		case "/":
			m.homeMode = homeModeInput
			m.input.SetValue("/")
			m.input.CursorEnd()
			m.input.Focus()
			m.paletteIdx = 0
		case "esc":
			m.homeMode = homeModeInput
			m.input.Focus()
		case "up", "k":
			if m.trendChip == 0 || len(trends) == 0 {
				m.homeMode = homeModeInput
				m.input.Focus()
			} else {
				m.trendChip--
			}
		case "down", "j":
			if len(trends) > 0 {
				m.trendChip = clampInt(m.trendChip+1, 0, len(trends)-1)
			}
		case "left", "h":
			if len(trends) > 0 {
				m.trendChip = (m.trendChip - 1 + len(trends)) % len(trends)
			}
		case "right", "l":
			if len(trends) > 0 {
				m.trendChip = (m.trendChip + 1) % len(trends)
			}
		case "enter":
			if len(trends) > 0 {
				// Per PRD P-09: fills input box, NEVER auto-runs search!
				m.fillQueryAndFocus(trends[clampInt(m.trendChip, 0, len(trends)-1)].Keyword)
			}
		}
		return m, nil
	}

	// Slash command palette open when input starts with "/".
	if m.paletteOpen() {
		cmds := m.filteredCommands()
		switch key {
		case "esc":
			m.input.SetValue("")
			m.paletteIdx = 0
			return m, nil
		case "up", "ctrl+p":
			if len(cmds) > 0 {
				m.paletteIdx = (m.paletteIdx - 1 + len(cmds)) % len(cmds)
			}
			return m, nil
		case "down", "ctrl+n":
			if len(cmds) > 0 {
				m.paletteIdx = (m.paletteIdx + 1) % len(cmds)
			}
			return m, nil
		case "tab":
			if len(cmds) > 0 {
				sel := cmds[clampInt(m.paletteIdx, 0, len(cmds)-1)]
				if sel.name == "/geo" {
					m.input.SetValue("/geo ")
				} else {
					m.input.SetValue(sel.name)
				}
				m.input.CursorEnd()
			}
			return m, nil
		case "enter":
			return m.executeSlashInput(cmds)
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			m.state.Query = m.input.Value()
			m.paletteIdx = 0
			return m, cmd
		}
	}

	// Normal home input box.
	switch key {
	case "enter":
		if strings.TrimSpace(m.input.Value()) != "" {
			return m, m.startSearch(m.input.Value())
		}
		return m, nil
	case "down":
		if len(m.homeTrends()) > 0 {
			m.input.Blur()
			m.homeMode = homeModeTrends
			m.trendChip = 0
		}
		return m, nil
	case "esc":
		if m.loading {
			if m.searchCancel != nil {
				m.searchCancel()
			}
			if m.ctrl != nil {
				m.ctrl.Cancel()
			}
			m.loading = false
			m.statusNotice = "cancelling…"
			return m, nil
		}
		if m.input.Value() != "" {
			m.input.SetValue("")
			m.state.Query = ""
		}
		return m, nil
	default:
		if key == "q" && m.input.Value() == "" {
			// Wait: user might type a query starting with 'q' like "quantum".
			// Keep 'q' typing naturally in input; '/quit' and ctrl+c exit from input!
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.state.Query = m.input.Value()
		if strings.HasPrefix(m.input.Value(), "/") {
			m.paletteIdx = 0
		}
		return m, cmd
	}
}

func (m Model) executeSlashInput(filtered []slashCommand) (tea.Model, tea.Cmd) {
	raw := strings.TrimSpace(m.input.Value())
	fields := strings.Fields(raw)
	cmdName := ""
	arg := ""
	if len(fields) > 0 {
		cmdName = strings.ToLower(fields[0])
	}
	if len(fields) > 1 {
		arg = strings.ToUpper(fields[1])
	}
	// If typing a partial slash command without args, run highlighted filtered item.
	if len(fields) == 1 && len(filtered) > 0 {
		exact := false
		for _, c := range filtered {
			if c.name == cmdName {
				exact = true
				break
			}
		}
		if !exact {
			cmdName = filtered[clampInt(m.paletteIdx, 0, len(filtered)-1)].name
		}
	}

	m.input.SetValue("")
	m.paletteIdx = 0
	m.errorNotice = ""

	switch cmdName {
	case "/quick":
		m.state.Mode = model.ModeQuick
		if m.ctrl != nil {
			m.ctrl.SetMode(model.ModeQuick)
		}
		m.statusNotice = "mode: quick"
	case "/deep":
		m.state.Mode = model.ModeDeep
		if m.ctrl != nil {
			m.ctrl.SetMode(model.ModeDeep)
		}
		m.statusNotice = "mode: deep"
	case "/local":
		return m, m.saveSetupCmd(model.InferenceLocal, "")
	case "/cloud":
		if m.state.HasGroqKey {
			return m, m.saveSetupCmd(model.InferenceGroq, "")
		}
		m.openKeyInput(true)
	case "/key":
		m.openKeyInput(true)
	case "/browserless":
		m.openBrowserlessInput()
	case "/monid":
		m.openMonidInput(true)
	case "/geo":
		if arg != "" && len(arg) == 2 {
			m.state.Geo = arg
			if m.ctrl != nil {
				m.ctrl.SetGeo(arg)
			}
			m.statusNotice = "region set to " + arg
			if m.ctrl != nil {
				m.trendsLoading = true
				return m, m.fetchTrendsCmd(arg, 10, m.state.Demo)
			}
		} else {
			m.homeMode = homeModeGeo
			m.input.Blur()
			for i, g := range geoChoices {
				if g == m.state.Geo {
					m.geoIdx = i
					break
				}
			}
		}
	case "/sources":
		m.homeMode = homeModeSources
		m.input.Blur()
	case "/trends":
		m.view = viewTrending
		m.state.Screen = ScreenTrends
		m.input.Blur()
		if m.ctrl != nil {
			m.trendsLoading = true
			return m, m.fetchTrendsCmd(m.state.Geo, 10, m.state.Demo)
		}
	case "/history":
		m.view = viewHistory
		m.state.Screen = ScreenHistory
		m.input.Blur()
	case "/health":
		m.view = viewHealth
		m.state.Screen = ScreenHealth
		m.input.Blur()
		if m.ctrl != nil {
			return m, m.fetchHealthCmd()
		}
	case "/export":
		if m.state.LastSearchID == nil {
			m.statusNotice = "no search to export"
			return m, nil
		}
		if m.ctrl != nil {
			m.statusNotice = "exporting…"
			return m, m.exportCmd(*m.state.LastSearchID)
		}
	case "/setup":
		m.view = viewSetup
		m.setupStep = setupStepChoose
		m.setupCancelToHome = true
		m.keyReturnHome = false
		m.monidReturnHome = false
		m.state.NeedsMonidPrompt = true
		m.setupErr = ""
		m.input.Blur()
	case "/quit":
		m.quitting = true
		return m, tea.Quit
	default:
		m.statusNotice = "unknown command"
	}
	return m, nil
}

func (m *Model) handleResearchMouse(msg tea.MouseMsg) {
	if m.view != viewResearch || m.overlay != overlayNone || m.width < 37 || m.height < 14 {
		return
	}
	delta := 1
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		delta = -1
	case tea.MouseButtonWheelDown:
	default:
		return
	}
	layout := m.researchLayout(m.width-1, m.height)
	if msg.Y < layout.top || msg.Y >= layout.top+layout.height || msg.X < 0 || msg.X >= m.width-1 {
		return
	}
	if layout.split {
		if msg.X == layout.sourceW {
			return
		}
		m.resPane = paneReport
		if msg.X < layout.sourceW {
			m.resPane = paneSources
		}
	}
	if m.resPane == paneSources {
		rows := max(1, (layout.height-4)/2)
		top := m.sourceStart(layout.height)
		m.sourceTop = clampInt(top+2*delta, 0, max(0, len(m.state.Sources)-rows))
		m.sourceIdx = clampInt(m.sourceIdx+m.sourceTop-top, 0, max(0, len(m.state.Sources)-1))
	} else {
		m.scrollReport(layout, 3*delta)
	}
}

func (m *Model) scrollReport(layout researchLayout, delta int) {
	limit := reportMaxScroll(m.reportLines(layout.reportW), layout.height)
	m.reportScroll = clampInt(min(m.reportScroll, limit)+delta, 0, limit)
}

func (m Model) handleResearchKey(key string) (tea.Model, tea.Cmd) {
	cites := extractCitationIDs(m.state.Report)
	switch key {
	case "esc":
		if m.loading {
			if m.searchCancel != nil {
				m.searchCancel()
			}
			if m.ctrl != nil {
				m.ctrl.Cancel()
			}
			m.loading = false
			m.state.Loading = false
			m.statusNotice = "cancelling…"
			return m, nil
		}
		m.view = viewHome
		m.state.Screen = ScreenHome
		m.homeMode = homeModeInput
		m.input.Focus()
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "?":
		m.overlay = overlayHelp
	case "/":
		m.view = viewHome
		m.state.Screen = ScreenHome
		m.homeMode = homeModeInput
		m.input.SetValue("/")
		m.input.CursorEnd()
		m.input.Focus()
		m.paletteIdx = 0
	case "tab", "shift+tab":
		if m.resPane == paneSources {
			m.resPane = paneReport
		} else {
			m.resPane = paneSources
		}
	case "j", "down":
		if m.resPane == paneSources {
			if len(m.state.Sources) > 0 {
				m.sourceTop = m.sourceStart(m.researchLayout(m.width-1, m.height).height)
				m.sourceIdx = clampInt(m.sourceIdx+1, 0, len(m.state.Sources)-1)
			}
		} else {
			m.scrollReport(m.researchLayout(m.width-1, m.height), 1)
			if len(cites) > 0 {
				m.citationIdx = (m.citationIdx + 1) % len(cites)
			}
		}
	case "k", "up":
		if m.resPane == paneSources {
			if len(m.state.Sources) > 0 {
				m.sourceTop = m.sourceStart(m.researchLayout(m.width-1, m.height).height)
				m.sourceIdx = clampInt(m.sourceIdx-1, 0, len(m.state.Sources)-1)
			}
		} else {
			m.scrollReport(m.researchLayout(m.width-1, m.height), -1)
			if len(cites) > 0 {
				m.citationIdx = (m.citationIdx - 1 + len(cites)) % len(cites)
			}
		}
	case "n":
		if len(cites) > 0 {
			m.citationIdx = (m.citationIdx + 1) % len(cites)
		}
	case "p":
		if len(cites) > 0 {
			m.citationIdx = (m.citationIdx - 1 + len(cites)) % len(cites)
		}
	case "enter":
		if m.resPane == paneReport && len(cites) > 0 {
			m.jumpToSource(cites[clampInt(m.citationIdx, 0, len(cites)-1)])
		} else if m.resPane == paneSources && len(m.state.Sources) > 0 {
			src := m.state.Sources[clampInt(m.sourceIdx, 0, len(m.state.Sources)-1)]
			m.highlightSrc = src.ID
			if src.CanonicalURL != "" && m.ctrl != nil {
				return m, m.openURLCmd(src.CanonicalURL)
			}
		}
	case "o":
		if len(m.state.Sources) > 0 && m.ctrl != nil {
			src := m.state.Sources[clampInt(m.sourceIdx, 0, len(m.state.Sources)-1)]
			if src.CanonicalURL != "" {
				return m, m.openURLCmd(src.CanonicalURL)
			}
		}
	case "e":
		if m.state.LastSearchID == nil {
			m.statusNotice = "no search to export"
			return m, nil
		}
		if m.ctrl != nil {
			m.statusNotice = "exporting…"
			return m, m.exportCmd(*m.state.LastSearchID)
		}
	case "r":
		if m.ctrl != nil {
			return m, m.startRetry()
		}
	case "g":
		if !m.state.GroqEnabled {
			m.statusNotice = "groq disabled (use /cloud)"
			return m, nil
		}
		if m.state.LastSearchID == nil {
			m.statusNotice = "no search to re-synthesize"
			return m, nil
		}
		m.overlay = overlayGroqConfirm
	}
	return m, nil
}

func (m *Model) jumpToSource(id string) {
	for i, src := range m.state.Sources {
		if src.ID == id {
			m.sourceIdx = i
			m.highlightSrc = id
			m.resPane = paneSources

			m.statusNotice = "source [" + id + "]"
			return
		}
	}
	m.statusNotice = "source [" + id + "] not found"
}

func (m Model) handleTrendingKey(key string) (tea.Model, tea.Cmd) {
	n := len(m.state.TrendingNow)
	switch key {
	case "esc":
		m.view = viewHome
		m.state.Screen = ScreenHome
		m.homeMode = homeModeInput
		m.input.Focus()
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "j", "down":
		if n > 0 {
			m.trendIdx = clampInt(m.trendIdx+1, 0, n-1)
		}
	case "k", "up":
		if n > 0 {
			m.trendIdx = clampInt(m.trendIdx-1, 0, n-1)
		}
	case "enter":
		if n > 0 {
			m.fillQueryAndFocus(m.state.TrendingNow[clampInt(m.trendIdx, 0, n-1)].Keyword)
		}
	case "o":
		if n > 0 && m.ctrl != nil {
			item := m.state.TrendingNow[clampInt(m.trendIdx, 0, n-1)]
			url := ""
			if item.OriginalURL != nil && *item.OriginalURL != "" {
				url = *item.OriginalURL
			} else if len(item.NewsLinks) > 0 {
				url = item.NewsLinks[0]
			}
			if url != "" {
				return m, m.openURLCmd(url)
			}
		}
	case "r":
		if m.ctrl != nil {
			m.trendsLoading = true
			return m, m.fetchTrendsCmd(m.state.Geo, 10, m.state.Demo)
		}
	}
	return m, nil
}

func (m Model) handleHistoryKey(key string) (tea.Model, tea.Cmd) {
	n := len(m.state.History)
	switch key {
	case "esc":
		m.view = viewHome
		m.state.Screen = ScreenHome
		m.homeMode = homeModeInput
		m.input.Focus()
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "j", "down":
		if n > 0 {
			m.historyIdx = clampInt(m.historyIdx+1, 0, n-1)
		}
	case "k", "up":
		if n > 0 {
			m.historyIdx = clampInt(m.historyIdx-1, 0, n-1)
		}
	case "enter":
		if n > 0 && m.ctrl != nil {
			return m, m.loadSearchCmd(m.state.History[clampInt(m.historyIdx, 0, n-1)].ID)
		}
	}
	return m, nil
}

func (m Model) handleHealthKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc":
		m.view = viewHome
		m.state.Screen = ScreenHome
		m.homeMode = homeModeInput
		m.input.Focus()
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "j", "down":
		m.diagScroll++
	case "k", "up":
		if m.diagScroll > 0 {
			m.diagScroll--
		}
	case "r":
		if m.ctrl != nil {
			m.statusNotice = "checking…"
			return m, m.runDoctorCmd()
		}
	}
	return m, nil
}

var citePattern = regexp.MustCompile(`\[([A-Z]\d+(?:,[A-Z]\d+)*)\]`)

func extractCitationIDs(rep *model.Report) []string {
	if rep == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	add := func(ids []string) {
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	add(rep.ShortAnswer.CitationIDs)
	for _, f := range rep.Findings {
		add(f.CitationIDs)
	}
	for _, d := range rep.Disagreements {
		add(d.CitationIDs)
	}
	add(rep.TrendContext.CitationIDs)
	add(rep.Conclusion.CitationIDs)
	return out
}

func formatInlineCitations(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return "[" + strings.Join(ids, ",") + "]"
}
