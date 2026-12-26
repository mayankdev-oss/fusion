package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/mayankdev-oss/fusion/internal/model"
)

// View renders the entire viewport on pure #000000 black background.
func (m Model) View() string {
	w := m.width
	h := m.height
	// Leave the last column free so ConHost cannot wrap into the next row.
	w = max(1, w-1)
	h = max(1, h)
	if w < 36 || h < 14 {
		return ansi.Truncate("fusion · resize to 37 × 14", w, "…")
	}

	var screen string
	switch m.view {
	case viewSetup:
		screen = m.renderSetup(w, h)
	case viewResearch:
		screen = m.renderResearch(w, h)
	case viewTrending:
		screen = m.renderTrending(w, h)
	case viewHistory:
		screen = m.renderHistory(w, h)
	case viewHealth:
		screen = m.renderHealth(w, h)
	default:
		screen = m.renderHome(w, h)
	}

	if m.overlay == overlayHelp {
		screen = m.centerModal(m.renderHelpModal(w), w, h)
	} else if m.overlay == overlayGroqConfirm {
		screen = m.centerModal(m.renderGroqConfirmModal(w), w, h)
	}

	// Bubble Tea erases the rest of each line. Full-width padding after
	// complex scripts can wrap on terminals with different cell metrics.
	lines := strings.Split(screen, "\n")
	frame := make([]string, h)
	for i, line := range lines[:min(h, len(lines))] {
		frame[i] = ansi.Truncate(strings.TrimRight(line, " "), w, "")
	}
	return strings.Join(frame, "\n")
}

func (m Model) centerModal(modal string, w, h int) string {
	return lipgloss.Place(
		w, h,
		lipgloss.Center, lipgloss.Center,
		modal,
		lipgloss.WithWhitespaceBackground(ColorBG),
	)
}

// renderSetup renders the calm, sparse first-launch (or /setup or /key) flow.
func (m Model) renderSetup(w, h int) string {
	t := m.theme
	var lines []string

	lines = append(lines, t.mintBold.Render("◇  fusion"))
	lines = append(lines, "")

	if m.setupStep == setupStepChoose {
		lines = append(lines, t.text.Render("choose inference"))
		lines = append(lines, "")

		groqLabel := "paste API key"
		if m.state.HasGroqKey {
			groqLabel = "use saved key"
		}
		opts := []struct {
			title string
			desc  string
		}{
			{"local ai", "local model required"},
			{"cloud (groq)", groqLabel},
		}
		for i, opt := range opts {
			cursor := "  "
			nameStyle := t.muted
			descStyle := t.whisper
			if i == m.setupIdx {
				cursor = t.mint.Render("› ")
				nameStyle = t.textBold
				descStyle = t.muted
			}
			paddedName := padRightWidth(nameStyle.Render(opt.title), 15)
			lines = append(lines, cursor+paddedName+descStyle.Render(truncateRunes(opt.desc, w-17)))
		}
		if m.setupIdx == 1 {
			lines = append(lines, "", t.amber.Render("Groq receives your query and"), t.amber.Render("permitted excerpts. Fees may apply."))
		} else {
			lines = append(lines, "", t.muted.Render("Reports run locally. Live search"), t.muted.Render("still contacts selected providers."))
		}
		if m.setupErr != "" {
			lines = append(lines, "")
			lines = append(lines, t.rose.Render(truncateRunes(m.setupErr, w-8)))
		}
		lines = append(lines, "")
		escLabel := "esc quit"
		if m.setupCancelToHome {
			escLabel = "esc back"
		}
		lines = append(lines, t.whisper.Render("↑↓ move   enter select   "+escLabel))
	} else if m.setupStep == setupStepMonid {
		lines = append(lines, t.text.Render("use monid for reddit & x?"))
		lines = append(lines, "")

		useDesc := "API key · paid fallback possible"
		if m.state.HasMonidKey {
			useDesc = "update saved api key"
		}
		opts := []struct {
			title string
			desc  string
		}{
			{"use monid", useDesc},
			{"skip", "keep configured sources"},
		}
		for i, opt := range opts {
			cursor := "  "
			nameStyle := t.muted
			descStyle := t.whisper
			if i == m.monidIdx {
				cursor = t.mint.Render("› ")
				nameStyle = t.textBold
				descStyle = t.muted
			}
			paddedName := padRightWidth(nameStyle.Render(opt.title), 13)
			lines = append(lines, cursor+paddedName+descStyle.Render(truncateRunes(opt.desc, w-17)))
		}
		if m.setupErr != "" {
			lines = append(lines, "")
			lines = append(lines, t.rose.Render(truncateRunes(m.setupErr, w-8)))
		}
		lines = append(lines, "")
		lines = append(lines, t.whisper.Render("↑↓ move   enter select   esc skip"))
	} else if m.setupStep == setupStepBrowserless {
		bw := m.setupBoxWidth(w)
		lines = append(lines, t.textBold.Render("Google AI Mode · Browserless"))
		lines = append(lines, t.muted.Render("Queries use Browserless units."))
		for _, line := range wrapText("https://www.browserless.io/account/home", bw) {
			lines = append(lines, t.mint.Render(line))
		}
		lines = append(lines, t.inputBox.Width(bw-2).Render(padRightWidth(m.browserlessInput.View(), bw-4)))
		if m.setupErr != "" {
			lines = append(lines, t.rose.Render(truncateRunes(m.setupErr, bw)))
		} else {
			lines = append(lines, t.whisper.Render(truncateRunes("save to ~/.fusion/browserless.key", bw)))
		}
		if m.state.PythonBrowserlessKeyAvailable {
			lines = append(lines, t.muted.Render("ctrl+r  use saved Python key"))
		}
		lines = append(lines, "", t.whisper.Render("enter save   esc skip"))
	} else if m.setupStep == setupStepMonidKey {
		bw := m.setupBoxWidth(w)
		innerW := bw - 4

		lines = append(lines, t.text.Render("paste monid api key"))
		lines = append(lines, "")

		inView := m.monidInput.View()
		inView = padRightWidth(inView, innerW)
		box := t.inputBox.Width(bw - 2).Render(inView)
		lines = append(lines, box)

		if m.setupErr != "" {
			lines = append(lines, t.rose.Render(truncateRunes(m.setupErr, bw)))
		} else {
			lines = append(lines, t.whisper.Render("stored locally in ~/.fusion/monid.key"))
		}
		lines = append(lines, "")
		lines = append(lines, t.whisper.Render("enter save  ·  esc back"))
	} else {
		// Step 2: masked Groq API key paste.
		bw := m.setupBoxWidth(w)
		innerW := bw - 4

		lines = append(lines, t.text.Render("paste groq api key"))
		lines = append(lines, "")

		inView := m.keyInput.View()
		inView = padRightWidth(inView, innerW)
		box := t.inputBox.Width(bw - 2).Render(inView)
		lines = append(lines, box)

		if m.setupErr != "" {
			lines = append(lines, t.rose.Render(truncateRunes(m.setupErr, bw)))
		} else {
			lines = append(lines, t.whisper.Render("stored locally in ~/.fusion/groq.key"))
		}
		lines = append(lines, "")
		lines = append(lines, t.whisper.Render("enter save  ·  esc back"))
	}

	block := lipgloss.JoinVertical(lipgloss.Left, lines...)
	return lipgloss.Place(
		w, h,
		lipgloss.Center, lipgloss.Center,
		block,
		lipgloss.WithWhitespaceBackground(ColorBG),
	)
}

// Keep the input anchored as live rows arrive. Each trend owns one line,
// without a trailing border or a second label to align across scripts.
func (m Model) renderHome(w, h int) string {
	t := m.theme
	bw := m.homeBoxWidth(w)
	mode := string(m.state.Mode) + "  ·  " + m.activeBackendLabel()
	meta := t.muted
	if m.activeBackendLabel() == "groq" {
		meta = t.amber
	}
	title := t.mintBold.Render("  ◇  fusion")
	header := padRightWidth(title, bw-lipgloss.Width(mode)-2) + meta.Render(mode)

	style := t.inputBox
	if m.homeMode != homeModeInput {
		style = t.inputIdle
	}
	field := ansi.Truncate(m.input.View(), bw-6, "")
	box := style.Width(bw - 2).Render(t.mint.Render("› ") + field)
	parts := []string{header, box}
	notice := ""
	if m.errorNotice != "" {
		notice = "  " + t.rose.Render(truncateRunes(m.errorNotice, bw-3))
	} else if m.statusNotice != "" {
		notice = "  " + t.muted.Render(truncateRunes(m.statusNotice, bw-3))
	}
	if h >= 16 || m.homeMode != homeModeGeo {
		parts = append(parts, notice)
	}
	switch {
	case m.paletteOpen():
		parts = append(parts, m.renderSlashPalette(bw, h-9))
	case m.homeMode == homeModeGeo:
		parts = append(parts, m.renderGeoPicker(bw))
	case m.homeMode == homeModeSources:
		parts = append(parts, m.renderSourcesPicker(bw))
	default:
		label := "trends  ·  " + sanitizeOneLine(m.state.Geo)
		if m.state.TrendsStale {
			label += "  ·  stale"
		}
		if m.state.Demo {
			label += "  ·  demo"
		}
		parts = append(parts, "  "+t.muted.Render(label)+"  "+t.divider.Render(strings.Repeat("─", max(0, bw-lipgloss.Width(label)-6))))
		if h >= 19 {
			parts = append(parts, "")
		}
		parts = append(parts, m.renderHomeTrends(bw))
	}
	lines := strings.Split(strings.Join(parts, "\n"), "\n")
	top := min(max(0, (h-15)/2), max(0, h-len(lines)-2))
	frame := make([]string, h)
	margin := strings.Repeat(" ", (w-bw)/2)
	for i, line := range lines[:min(len(lines), h-top-1)] {
		if line != "" {
			frame[top+i] = margin + line
		}
	}
	footer := m.renderHomeFooter(bw)
	frame[h-1] = strings.Repeat(" ", max(0, (w-lipgloss.Width(footer))/2)) + footer
	return strings.Join(frame, "\n")
}

func (m Model) renderHomeTrends(bw int) string {
	t := m.theme
	trends := m.homeTrends()
	switch {
	case m.state.DashboardOff:
		return t.whisper.Render("  trends disabled in config")
	case m.trendsLoading && len(trends) == 0:
		return t.whisper.Render("  loading trends…")
	case len(trends) == 0:
		return t.whisper.Render("  no live trends available")
	}
	rows := make([]string, len(trends))
	for i, item := range trends {
		pointer, rank, label := "  ", t.whisper, t.text
		if m.homeMode == homeModeTrends && i == m.trendChip {
			pointer, rank, label = t.mint.Render("› "), t.mint, t.mintBold
		}
		rows[i] = pointer + rank.Render(fmt.Sprintf("%02d", i+1)) + "   " + label.Render(truncateRunes(item.Keyword, bw-9))
	}
	return strings.Join(rows, "\n")
}

func (m Model) renderSlashPalette(boxW, maxRows int) string {
	t := m.theme
	cmds := m.filteredCommands()
	if len(cmds) == 0 {
		return t.panel.Width(boxW - 2).Render(t.whisper.Render("no matching command"))
	}
	limit := len(cmds)
	if maxRows < 4 {
		maxRows = 4
	}
	if limit > maxRows {
		limit = maxRows
	}
	if limit > 9 {
		limit = 9
	}
	sel := clampInt(m.paletteIdx, 0, len(cmds)-1)
	start := 0
	if sel >= limit {
		start = sel - limit + 1
	}
	innerW := boxW - 4
	var rows []string
	for i := start; i < len(cmds) && len(rows) < limit; i++ {
		c := cmds[i]
		cursor := "  "
		nameSt := t.muted
		descSt := t.whisper
		if i == sel {
			cursor = t.mint.Render("› ")
			nameSt = t.mintBold
			descSt = t.muted
		}
		name := padRightWidth(nameSt.Render(c.name), 14)
		desc := truncateRunes(c.desc, innerW-16)
		rows = append(rows, cursor+name+descSt.Render(desc))
	}
	return t.panelFocus.Width(boxW - 2).Render(strings.Join(rows, "\n"))
}

func (m Model) renderGeoPicker(boxW int) string {
	t := m.theme
	var rows []string
	rows = append(rows, t.muted.Render("region"))
	for i, g := range geoChoices {
		cursor := "  "
		st := t.muted
		if i == m.geoIdx {
			cursor = t.mint.Render("› ")
			st = t.textBold
		}
		mark := ""
		if g == m.state.Geo {
			mark = t.mint.Render(" · current")
		}
		rows = append(rows, cursor+st.Render(g)+mark)
	}
	return t.panelFocus.Width(boxW - 2).Render(strings.Join(rows, "\n"))
}

func (m Model) renderSourcesPicker(boxW int) string {
	t := m.theme
	var rows []string
	rows = append(rows, t.muted.Render("sources"))
	for i, ch := range defaultProviderChoices {
		cursor := "  "
		st := t.muted
		if i == m.sourceOpt {
			cursor = t.mint.Render("› ")
			st = t.textBold
		}
		if reason := m.state.UnavailableProviders[ch.provider]; reason != "" {
			rows = append(rows, cursor+t.whisper.Render("– ")+padRightWidth(st.Render(ch.label), 8)+t.muted.Render(truncateRunes(reason, boxW-16)))
			continue
		}
		box := t.whisper.Render("○")
		if m.enabledProv[ch.provider] {
			box = t.mint.Render("●")
		}
		label := st.Render(ch.label)
		if note := m.state.ProviderNotes[ch.provider]; note != "" {
			label = padRightWidth(label, 8) + t.whisper.Render(truncateRunes(note, boxW-16))
		}
		rows = append(rows, cursor+box+" "+label)
	}
	return t.panelFocus.Width(boxW - 2).Render(strings.Join(rows, "\n"))
}

func (m Model) renderHomeFooter(w int) string {
	t := m.theme
	hints := "/ settings    enter search"
	switch {
	case m.paletteOpen(), m.homeMode == homeModeGeo:
		hints = "↑↓ move   enter select   esc back"
	case m.homeMode == homeModeSources:
		hints = "↑↓ move   space toggle   esc back"
	case m.homeMode == homeModeTrends:
		hints = "↑↓ move   enter fill   esc back"
	case w >= 46 && len(m.homeTrends()) > 0:
		hints += "    ↓ trends"
	}
	if w >= 60 && m.homeMode == homeModeInput && !m.paletteOpen() {
		hints += "    esc clear"
	}
	return t.muted.Render(hints)
}

// Keep the wheel hit areas and viewport sizes in sync with wrapped banners.
type researchLayout struct {
	header                        string
	top, height, sourceW, reportW int
	split                         bool
}

func (m Model) researchLayout(w, h int) researchLayout {
	w, h = max(36, w), max(14, h)
	t := m.theme
	var top []string

	q := sanitizeOneLine(m.state.Query)
	if q == "" {
		q = "research"
	}
	bgSp := func(s string) string {
		return lipgloss.NewStyle().Background(ColorBG).Render(s)
	}

	rightHdr := t.whisper.Render(string(m.state.Mode) + " · " + m.activeBackendLabel() + " · esc back")
	if m.loading {
		rightHdr = t.amber.Render("running") + t.whisper.Render(" · esc cancel")
	}
	if w < 58 {
		rightHdr = t.muted.Render("esc back")
		if m.loading {
			rightHdr = t.amber.Render("esc cancel")
		}
	}
	leftHdr := t.mintBold.Render("fusion") + t.whisper.Render("  ·  ") + t.textBold.Render(truncateRunes(q, w-lipgloss.Width(rightHdr)-15))
	hdrGap := w - lipgloss.Width(leftHdr) - lipgloss.Width(rightHdr) - 2
	if hdrGap < 1 {
		hdrGap = 1
	}
	top = append(top, bgSp(" ")+leftHdr+bgSp(strings.Repeat(" ", hdrGap))+rightHdr+bgSp(" "))

	// Compact 1-line service communication strip derived strictly from live ProviderStatuses & LLM state.
	if strip := m.renderServiceStatusStrip(w - 2); strip != "" {
		top = append(top, strip)
	}

	// Honest degraded-provider banner (BR-11, P-15), deduplicated and wrapped cleanly.
	if banners := dedupeBanners(m.state.DegradedBanners); len(banners) > 0 {
		wrapW := w - 4
		if wrapW < 16 {
			wrapW = 16
		}
		for _, banner := range banners {
			for i, wl := range wrapText(banner, wrapW) {
				if i == 0 {
					top = append(top, bgSp(" ")+t.amber.Render("! "+wl))
				} else {
					top = append(top, bgSp("   ")+t.amber.Render(wl))
				}
			}
		}
	}
	if m.errorNotice != "" {
		top = append(top, " "+t.rose.Render("! "+truncateRunes(m.errorNotice, w-4)))
	} else if m.statusNotice != "" {
		top = append(top, " "+t.muted.Render(truncateRunes(m.statusNotice, w-4)))
	}

	if len(top) > h-7 {
		top = append(top[:h-8], t.amber.Render("  … more details in /health"))
	}
	layout := researchLayout{header: strings.Join(top, "\n"), sourceW: w, reportW: w, split: w+1 >= splitBreakpoint}
	layout.top = lipgloss.Height(layout.header)
	if layout.split {
		layout.sourceW = max(40, w*40/100)
		layout.reportW = w - layout.sourceW - 1
	} else {
		layout.top++ // one row for the tab bar
	}
	layout.height = h - layout.top - 1 // footer
	return layout
}

func (m Model) renderResearch(w, h int) string {
	t := m.theme
	layout := m.researchLayout(w, h)
	var body string
	if layout.split {
		srcPanel := m.renderSourcesPanel(layout.sourceW, layout.height, m.resPane == paneSources)
		repPanel := m.renderReportPanel(layout.reportW, layout.height, m.resPane == paneReport)
		sp := lipgloss.NewStyle().Background(ColorBG).Render(" ")
		body = lipgloss.JoinHorizontal(lipgloss.Top, srcPanel, sp, repPanel)
	} else {
		srcLbl := fmt.Sprintf("sources (%d)", len(m.state.Sources))
		repLbl := "report"
		var tabBar string
		if m.resPane == paneSources {
			tabBar = " " + t.pillFocus.Render(srcLbl) + " " + t.pill.Render(repLbl)
		} else {
			tabBar = " " + t.pill.Render(srcLbl) + " " + t.pillFocus.Render(repLbl)
		}
		if m.resPane == paneSources {
			body = lipgloss.JoinVertical(lipgloss.Left, tabBar, m.renderSourcesPanel(w, layout.height, true))
		} else {
			body = lipgloss.JoinVertical(lipgloss.Left, tabBar, m.renderReportPanel(w, layout.height, true))
		}
	}

	hintStr := " tab focus  ·  wheel or j/k scroll  ·  enter citation  ·  o open  ·  e export  ·  r retry"
	if m.state.GroqEnabled {
		hintStr += "  ·  g groq"
	}
	return lipgloss.JoinVertical(lipgloss.Left, layout.header, body, t.whisper.Render(truncateRunes(hintStr, w)))
}

func dedupeBanners(banners []string) []string {
	if len(banners) == 0 {
		return nil
	}
	hasNitterDetail := false
	for _, b := range banners {
		lb := strings.ToLower(b)
		if strings.Contains(lb, "self-hosted nitter") {
			hasNitterDetail = true
			break
		}
	}
	seen := make(map[string]bool, len(banners))
	var out []string
	for _, b := range banners {
		clean := sanitizeOneLine(b)
		if clean == "" {
			continue
		}
		lc := strings.ToLower(clean)
		if hasNitterDetail && strings.Contains(lc, "unsupported_by_config") && (strings.HasPrefix(lc, "x:") || strings.HasPrefix(lc, "x_local:") || strings.HasPrefix(lc, "x ")) {
			continue
		}
		if seen[lc] {
			continue
		}
		seen[lc] = true
		out = append(out, clean)
	}
	return out
}

func (m Model) renderServiceStatusStrip(maxW int) string {
	t := m.theme
	if len(m.state.ProviderStatuses) == 0 && !m.loading && m.state.Report == nil && m.errorNotice == "" {
		return ""
	}
	bgSp := func(s string) string {
		return lipgloss.NewStyle().Background(ColorBG).Render(s)
	}
	var tokens []string
	for _, ps := range m.state.ProviderStatuses {
		name := formatProviderName(ps.Provider)
		var sym, detail string
		var st lipgloss.Style
		txtSt := t.muted
		switch ps.State {
		case model.ProviderOK:
			sym, st = "✓", t.mint
			detail = fmt.Sprintf("%d", ps.ResultCount)
		case model.ProviderPartial:
			sym, st = "~", t.amber
			if ps.AdapterBackend == "ddg_fallback" {
				detail = "ddg"
			} else {
				detail = fmt.Sprintf("%d", ps.ResultCount)
			}
		case model.ProviderFailed:
			sym, st, detail = "!", t.rose, "fail"
		case model.ProviderDegraded:
			sym, st, detail = "!", t.rose, "degraded"
		case model.ProviderSkippedCircuitOpen:
			sym, st, detail = "!", t.rose, "open"
		case model.ProviderTimeout:
			sym, st, detail = "!", t.rose, "timeout"
		case model.ProviderUnsupportedByConfig:
			sym, st, txtSt = "–", t.whisper, t.whisper
			if ps.Provider == model.ProviderX {
				detail = "nitter"
			} else {
				detail = "n/a"
			}
		case model.ProviderDisabled:
			sym, st, detail, txtSt = "–", t.whisper, "off", t.whisper
		case model.ProviderCancelled:
			sym, st, detail, txtSt = "–", t.whisper, "cancel", t.whisper
		default:
			sym, st, detail = "~", t.amber, string(ps.State)
		}
		if ps.AdapterBackend == model.GoogleAIModeBackend {
			name = "google ai"
		}
		if ps.AdapterBackend == "hn_links" {
			name += "·HN"
		}
		tokens = append(tokens, st.Render(sym)+bgSp(" ")+txtSt.Render(name+" "+detail))
	}

	llm := m.activeBackendLabel()
	switch {
	case m.state.Report != nil:
		tokens = append(tokens, t.mint.Render("✓")+bgSp(" ")+t.muted.Render(llm))
	case m.loading:
		tokens = append(tokens, t.amber.Render("~")+bgSp(" ")+t.muted.Render(llm+" …"))
	case m.errorNotice != "":
		tokens = append(tokens, t.rose.Render("!")+bgSp(" ")+t.muted.Render(llm+" err"))
	default:
		tokens = append(tokens, t.whisper.Render("–")+bgSp(" ")+t.whisper.Render(llm))
	}

	sep := t.whisper.Render("  ·  ")
	sepW := lipgloss.Width(sep)
	if maxW < 20 {
		maxW = 20
	}
	var lines []string
	cur := ""
	curW := 0
	for _, tok := range tokens {
		tw := lipgloss.Width(tok)
		if cur == "" {
			cur = bgSp(" ") + tok
			curW = tw
		} else if curW+sepW+tw <= maxW {
			cur += sep + tok
			curW += sepW + tw
		} else {
			lines = append(lines, cur)
			cur = bgSp(" ") + tok
			curW = tw
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return strings.Join(lines, "\n")
}

// Each source occupies two lines. Keyboard navigation and citation jumps
// keep the selected row visible, even after a resize or a wheel gesture.
func (m Model) sourceStart(h int) int {
	rows := max(1, (h-4)/2)
	last := max(0, len(m.state.Sources)-rows)
	selected := clampInt(m.sourceIdx, 0, max(0, len(m.state.Sources)-1))
	return clampInt(m.sourceTop, max(0, selected-rows+1), min(selected, last))
}

func (m Model) renderSourcesPanel(w, h int, focused bool) string {
	t := m.theme
	innerW := w - 4
	innerH := h - 2
	if innerW < 10 {
		innerW = 10
	}
	if innerH < 3 {
		innerH = 3
	}

	var lines []string
	counts := fmt.Sprintf("web %d · reddit %d · x %d",
		m.state.SourceCounts[model.ProviderGoogle],
		m.state.SourceCounts[model.ProviderReddit],
		m.state.SourceCounts[model.ProviderX],
	)
	if count := m.state.SourceCounts[model.ProviderTopicTrends]; count > 0 {
		counts += fmt.Sprintf(" · trends %d", count)
	}
	bgSp := lipgloss.NewStyle().Background(ColorBG).Render
	lines = append(lines, t.muted.Render("sources")+bgSp("  ")+t.whisper.Render(truncateRunes(counts, innerW-9)))
	lines = append(lines, t.divider.Render(strings.Repeat("─", innerW)))

	if len(m.state.Sources) == 0 {
		if m.loading {
			lines = append(lines, t.amber.Render("gathering sources…"))
		} else {
			lines = append(lines, t.whisper.Render("no sources yet"))
		}
	} else {
		listH := innerH - 2
		if listH < 1 {
			listH = 1
		}
		// Each item uses two rows. Compute the actual viewport after banners and tabs.
		start := m.sourceStart(h)
		used := 0
		for i := start; i < len(m.state.Sources) && used < listH; i++ {
			src := m.state.Sources[i]
			selected := i == m.sourceIdx
			highlighted := src.ID != "" && src.ID == m.highlightSrc

			indent := ""
			depth := 0
			if src.ReplyDepth != nil && *src.ReplyDepth > 0 {
				depth = *src.ReplyDepth
			}
			missingParent := false
			if src.ParentSourceID != nil && *src.ParentSourceID != "" {
				if _, ok := m.state.SourcesByID[*src.ParentSourceID]; !ok {
					missingParent = true
				}
				if depth == 0 {
					depth = 1
				}
			} else if src.ParentProviderID != nil && *src.ParentProviderID != "" && depth == 0 {
				missingParent = true
				depth = 1
			}
			if depth > 0 {
				indent = "↳ "
			}

			avail := "reliable"
			if src.AvailabilityClass == model.AvailabilityBestEffort {
				avail = "best-effort"
			}
			prefix := bgSp("  ")
			if selected {
				prefix = t.mint.Render("› ")
			} else if highlighted {
				prefix = t.muted.Render("▸ ")
			}
			id := src.ID
			if id == "" {
				id = formatProviderName(src.Provider)
			}
			head := prefix + bgSp(indent) + t.mint.Render("["+id+"]") + bgSp(" ") + t.whisper.Render(avail)
			if src.Upstream != nil {
				head += t.whisper.Render(" · " + truncateRunes(sanitizeOneLine(*src.Upstream), 16))
			}
			if missingParent {
				head += bgSp(" ") + t.amber.Render("[context unavailable]")
			}
			lines = append(lines, head)
			used++
			if used >= listH {
				break
			}
			title := src.BodyExcerpt
			if src.Title != nil && *src.Title != "" {
				title = *src.Title
			}
			tSt := t.muted
			if selected {
				tSt = t.text
			}
			lines = append(lines, bgSp("    ")+tSt.Render(truncateRunes(title, innerW-4)))
			used++
		}
	}

	st := t.panel
	if focused {
		st = t.panelFocus
	}
	return renderPanel(st, lines, w, h)
}

func (m Model) reportLines(w int) []string {
	t := m.theme
	innerW := max(12, w-4)
	var lines []string
	lines = append(lines, t.muted.Render("report"))
	lines = append(lines, t.divider.Render(strings.Repeat("─", innerW)))

	// If Google AI Mode returned a full answer, show it prominently at the top.
	for _, s := range m.state.Sources {
		if s.IsGoogleAIAnswer() {
			lines = append(lines, t.mintBold.Render("google ai mode"))
			for _, para := range strings.Split(sanitize(s.BodyExcerpt), "\n") {
				if strings.TrimSpace(para) == "" {
					lines = append(lines, "")
					continue
				}
				for _, wl := range wrapText(para, innerW-2) {
					lines = append(lines, "  "+t.text.Render(wl))
				}
			}
			lines = append(lines, "")
			break
		}
	}

	rep := m.state.Report
	if rep == nil {
		if m.loading {
			lines = append(lines, t.amber.Render("synthesizing…"))
			for _, ps := range m.state.ProviderStatuses {
				sym, st, desc := t.providerBadge(ps.State, ps.AvailabilityClass, true)
				lines = append(lines, fmt.Sprintf("  %s %s — %s (%d)", st.Render(sym), t.text.Render(formatProviderName(ps.Provider)), desc, ps.ResultCount))
			}
		} else if len(lines) == 2 {
			lines = append(lines, t.whisper.Render("no report loaded"))
		}
	} else {
		cites := extractCitationIDs(rep)
		activeCite := ""
		if len(cites) > 0 {
			activeCite = cites[clampInt(m.citationIdx, 0, len(cites)-1)]
		}

		bgSp := lipgloss.NewStyle().Background(ColorBG).Render
		section := func(label string, st lipgloss.Style) string {
			return st.Render(label)
		}

		lines = append(lines, section("short answer", t.mintBold))
		for _, wl := range m.renderCitedLines(rep.ShortAnswer, innerW-2, activeCite) {
			lines = append(lines, bgSp("  ")+wl)
		}
		lines = append(lines, "", section("findings", t.mintBold))
		if len(rep.Findings) == 0 {
			lines = append(lines, t.whisper.Render("  none"))
		} else {
			for i, f := range rep.Findings {
				for _, wl := range m.renderCitedPrefixed(fmt.Sprintf("%d. ", i+1), f, innerW-2, activeCite) {
					lines = append(lines, bgSp("  ")+wl)
				}
			}
		}
		lines = append(lines, "", section("disagreements", t.mintBold))
		if len(rep.Disagreements) == 0 {
			lines = append(lines, t.whisper.Render("  none identified"))
		} else {
			for _, d := range rep.Disagreements {
				for _, wl := range m.renderCitedPrefixed("· ", d, innerW-2, activeCite) {
					lines = append(lines, bgSp("  ")+wl)
				}
			}
		}
		if rep.TrendContext.Status != model.TrendContextNotRequested {
			lines = append(lines, "", section("trend context", t.mintBold)+bgSp("  ")+t.whisper.Render("("+string(rep.TrendContext.Status)+")"))
			if m.state.TopicTrend != nil && len(m.state.TopicTrend.Timeline) > 0 {
				for _, row := range strings.Split(ansi.Hardwrap(t.renderSparkline(m.state.TopicTrend.Timeline), innerW-2, false), "\n") {
					lines = append(lines, bgSp("  ")+row)
				}
				lastPt := m.state.TopicTrend.Timeline[len(m.state.TopicTrend.Timeline)-1]
				capText := fmt.Sprintf("  %s · last=%s · gap=·", sanitizeOneLine(m.state.TopicTrend.Keyword), formatTrendValue(lastPt.Interest))
				lines = append(lines, t.whisper.Render(truncateRunes(capText, innerW)))
			}
			for _, wl := range m.renderCitedLines(model.CitedStatement{Text: rep.TrendContext.Text, CitationIDs: rep.TrendContext.CitationIDs}, innerW-2, activeCite) {
				lines = append(lines, bgSp("  ")+wl)
			}
		}
		lines = append(lines, "", section("limitations", t.amberBold))
		if len(rep.Limitations) == 0 {
			lines = append(lines, t.whisper.Render("  verify cited sources directly"))
		} else {
			for _, lim := range rep.Limitations {
				for j, wl := range wrapText(lim, innerW-4) {
					if j == 0 {
						lines = append(lines, bgSp("  ")+t.amber.Render("· ")+t.muted.Render(wl))
					} else {
						lines = append(lines, bgSp("    ")+t.muted.Render(wl))
					}
				}
			}
		}
		lines = append(lines, "", section("conclusion", t.mintBold))
		for _, wl := range m.renderCitedLines(rep.Conclusion, innerW-2, activeCite) {
			lines = append(lines, bgSp("  ")+wl)
		}

		// Show compact X / Reddit side-source highlights at the bottom of the report.
		var redditSide, xSide []model.Source
		for _, s := range m.state.Sources {
			switch s.Provider {
			case model.ProviderReddit:
				if s.EvidenceKind == model.EvidenceKindRedditPost && len(redditSide) < 4 {
					redditSide = append(redditSide, s)
				}
			case model.ProviderX:
				if s.EvidenceKind == model.EvidenceKindXPost && len(xSide) < 4 {
					xSide = append(xSide, s)
				}
			}
		}
		lines = append(lines, "", section("x / reddit", t.mintBold))
		if len(redditSide) == 0 && len(xSide) == 0 {
			lines = append(lines, t.whisper.Render("  no reddit or x side results returned"))
		} else {
			if len(xSide) > 0 {
				lines = append(lines, bgSp("  ")+t.muted.Render("x:"))
				for _, s := range xSide {
					txt := sanitizeOneLine(s.BodyExcerpt)
					if s.Title != nil && *s.Title != "" {
						txt = sanitizeOneLine(*s.Title)
					}
					for _, wl := range wrapText(txt, innerW-8) {
						lines = append(lines, bgSp("    ")+t.mint.Render("["+s.ID+"]")+bgSp(" ")+t.text.Render(wl))
						break
					}
				}
			}
			if len(redditSide) > 0 {
				lines = append(lines, bgSp("  ")+t.muted.Render("reddit:"))
				for _, s := range redditSide {
					txt := sanitizeOneLine(s.BodyExcerpt)
					if s.Title != nil && *s.Title != "" {
						txt = sanitizeOneLine(*s.Title)
					}
					if s.Community != nil && *s.Community != "" {
						txt = sanitizeOneLine(*s.Community) + " · " + txt
					}
					for _, wl := range wrapText(txt, innerW-8) {
						lines = append(lines, bgSp("    ")+t.mint.Render("["+s.ID+"]")+bgSp(" ")+t.text.Render(wl))
						break
					}
				}
			}
		}
	}

	return lines
}

const reportHeaderRows = 2

func reportMaxScroll(lines []string, h int) int {
	return max(0, len(lines)-max(3, h-2))
}

func (m Model) renderReportPanel(w, h int, focused bool) string {
	t := m.theme
	lines := m.reportLines(w)
	limit := reportMaxScroll(lines, h)
	sc := clampInt(m.reportScroll, 0, limit)
	start := reportHeaderRows + sc
	end := min(len(lines), start+max(1, h-2-reportHeaderRows))
	visible := append(lines[:reportHeaderRows:reportHeaderRows], lines[start:end]...)
	if limit > 0 {
		visible[0] += t.whisper.Render(fmt.Sprintf("  %d%%", sc*100/limit))
	}
	st := t.panel
	if focused {
		st = t.panelFocus
	}
	return renderPanel(st, visible, w, h)
}

func renderPanel(st lipgloss.Style, lines []string, w, h int) string {
	lines = lines[:min(len(lines), h-2)]
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, w-4, "…")
	}
	return st.Width(w - 2).Height(h - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderCitedLines(cs model.CitedStatement, width int, activeCite string) []string {
	t := m.theme
	full := sanitize(cs.Text)
	if csStr := formatInlineCitations(cs.CitationIDs); csStr != "" {
		full += " " + csStr
	}
	wrapped := wrapText(full, width)
	out := make([]string, len(wrapped))
	for i, wl := range wrapped {
		out[i] = t.styleInlineCitations(wl, activeCite)
	}
	return out
}

func (m Model) renderCitedPrefixed(prefix string, cs model.CitedStatement, width int, activeCite string) []string {
	t := m.theme
	indent := strings.Repeat(" ", lipgloss.Width(prefix))
	full := sanitize(cs.Text)
	if csStr := formatInlineCitations(cs.CitationIDs); csStr != "" {
		full += " " + csStr
	}
	wrapped := wrapText(full, width-lipgloss.Width(prefix))
	out := make([]string, len(wrapped))
	for i, wl := range wrapped {
		p := indent
		if i == 0 {
			p = t.whisper.Render(prefix)
		}
		out[i] = p + t.styleInlineCitations(wl, activeCite)
	}
	return out
}

func (t themeStyles) styleInlineCitations(line, activeCite string) string {
	idxs := citePattern.FindAllStringIndex(line, -1)
	if len(idxs) == 0 {
		return t.text.Render(line)
	}
	var b strings.Builder
	last := 0
	for _, pair := range idxs {
		if pair[0] > last {
			b.WriteString(t.text.Render(line[last:pair[0]]))
		}
		token := line[pair[0]:pair[1]]
		if activeCite != "" && strings.Contains(token, activeCite) {
			b.WriteString(t.mintBold.Render(token))
		} else {
			b.WriteString(t.mint.Render(token))
		}
		last = pair[1]
	}
	if last < len(line) {
		b.WriteString(t.text.Render(line[last:]))
	}
	return b.String()
}

// renderTrending renders the full quiet Trending Now list.
func (m Model) renderTrending(w, h int) string {
	t := m.theme
	innerW := w - 4
	var lines []string
	hdr := " " + t.mint.Render("trends") + t.whisper.Render("  ·  "+sanitizeOneLine(m.state.Geo))
	if m.state.TrendsStale {
		hdr += "  " + t.amber.Render("stale")
	}
	if m.state.TrendsFetchedAt != nil {
		hdr += "  " + t.whisper.Render(m.state.TrendsFetchedAt.Format("15:04"))
	}
	lines = append(lines, "", hdr, " "+t.divider.Render(strings.Repeat("─", innerW)))

	items := m.state.TrendingNow
	if len(items) == 0 {
		if m.state.DashboardOff {
			lines = append(lines, " "+t.whisper.Render("trends dashboard disabled in config"))
		} else if m.trendsLoading {
			lines = append(lines, " "+t.whisper.Render("loading trends…"))
		} else {
			lines = append(lines, " "+t.whisper.Render("no live trends available · press r to retry"))
		}
	} else {
		limit := len(items)
		if limit > 10 {
			limit = 10
		}
		for i := 0; i < limit; i++ {
			it := items[i]
			selected := i == clampInt(m.trendIdx, 0, limit-1)
			cursor := "  "
			nameSt := t.muted
			if selected {
				cursor = t.mint.Render("› ")
				nameSt = t.textBold
			}
			vol := ""
			if it.ReportedVolume != nil && *it.ReportedVolume != "" {
				vol = "  " + sanitizeOneLine(*it.ReportedVolume)
			}
			growth := ""
			if it.GrowthPct != nil {
				growth = fmt.Sprintf("  +%.0f%%", *it.GrowthPct)
			}
			lines = append(lines, fmt.Sprintf(" %s%2d  %s%s%s", cursor, i+1, nameSt.Render(truncateRunes(it.Keyword, innerW/2)), t.whisper.Render(vol), t.mint.Render(growth)))
		}
		sel := items[clampInt(m.trendIdx, 0, limit-1)]
		if len(lines)+6 <= h && (len(sel.RelatedQueries) > 0 || len(sel.NewsLinks) > 0) {
			lines = append(lines, "", " "+t.divider.Render(strings.Repeat("─", innerW)))
			if len(sel.RelatedQueries) > 0 {
				lines = append(lines, " "+t.whisper.Render("related: "+truncateRunes(strings.Join(sel.RelatedQueries, " · "), innerW-10)))
			}
			if len(sel.NewsLinks) > 0 {
				lines = append(lines, " "+t.whisper.Render("link: "+truncateRunes(sel.NewsLinks[0], innerW-8)))
			}
		}
	}
	lines = append(lines, "", " "+t.whisper.Render("enter fill query  ·  o open link  ·  r refresh  ·  esc back"))
	_ = h
	return strings.Join(lines, "\n")
}

// renderHistory renders saved searches quietly.
func (m Model) renderHistory(w, h int) string {
	t := m.theme
	innerW := w - 4
	var lines []string
	lines = append(lines, "", " "+t.mint.Render("history")+t.whisper.Render(fmt.Sprintf("  ·  %d saved", len(m.state.History))), " "+t.divider.Render(strings.Repeat("─", innerW)))

	if len(m.state.History) == 0 {
		lines = append(lines, " "+t.whisper.Render("no saved searches yet"))
	} else {
		for i, rec := range m.state.History {
			if len(lines) >= h-3 {
				break
			}
			selected := i == clampInt(m.historyIdx, 0, len(m.state.History)-1)
			cursor := "  "
			qSt := t.muted
			if selected {
				cursor = t.mint.Render("› ")
				qSt = t.textBold
			}
			ts := rec.CreatedAt.Format("2006-01-02 15:04")
			lines = append(lines, fmt.Sprintf(" %s%s  %s", cursor, qSt.Render(truncateRunes(rec.Query, innerW-22)), t.whisper.Render(ts)))
		}
	}
	lines = append(lines, "", " "+t.whisper.Render("j/k select  ·  enter open  ·  esc back"))
	return strings.Join(lines, "\n")
}

// renderHealth renders a clean, minimal provider health & runtime view.
func (m Model) renderHealth(w, h int) string {
	t := m.theme
	innerW := w - 4
	var lines []string
	lines = append(lines, "", " "+t.mint.Render("health")+t.whisper.Render("  ·  providers & runtime"), " "+t.divider.Render(strings.Repeat("─", innerW)))

	rt := sanitizeOneLine(m.state.LocalRuntime)
	if rt == "" {
		rt = "local"
	} else if rt == "llama_cpp" {
		rt = "llama.cpp"
	}
	mdl := sanitizeOneLine(m.state.LocalModel)
	if mdl == "" {
		mdl = "none"
	}
	localSt := t.whisper.Render("offline")
	if m.state.LocalOnline {
		localSt = t.mint.Render("online")
	}
	backendStr := t.mint.Render("local")
	if m.state.InferenceBackend == model.InferenceGroq {
		backendStr = t.amber.Render("cloud (groq)")
	}
	lines = append(lines, fmt.Sprintf("  active: %s  ·  local runtime: %s (%s) %s", backendStr, t.muted.Render(rt), t.whisper.Render(mdl), localSt))
	lines = append(lines, "")

	lines = append(lines, " "+t.muted.Render("adapters"))
	for _, ch := range defaultProviderChoices {
		if reason := m.state.UnavailableProviders[ch.provider]; reason != "" {
			lines = append(lines, "  "+t.whisper.Render("– ")+padRightWidth(t.text.Render(ch.label), 9)+t.muted.Render(truncateRunes(reason, w-14)))
		}
	}
	if len(m.state.AdapterHealth) == 0 {
		lines = append(lines, "  "+t.whisper.Render("no health records yet · press r to run doctor"))
	} else {
		for _, ah := range m.state.AdapterHealth {
			if (ah.AdapterSlug == "reddit_local" && m.state.UnavailableProviders[model.ProviderReddit] != "") || (ah.AdapterSlug == "x_local" && m.state.UnavailableProviders[model.ProviderX] != "") {
				continue
			}
			sym, st := "✓", t.mint
			if ah.CircuitState == model.CircuitOpen {
				sym, st = "!", t.rose
			} else if ah.CircuitState == model.CircuitHalfOpen || ah.ConsecutiveFailures > 0 {
				sym, st = "~", t.amber
			}
			errTxt := ""
			if ah.LastErrorCode != nil && *ah.LastErrorCode != "" {
				errTxt = "  " + t.rose.Render(truncateRunes(*ah.LastErrorCode, innerW/3))
			}
			lines = append(lines, fmt.Sprintf("  %s %-18s %-10s %-9s fails:%d%s",
				st.Render(sym),
				truncateRunes(ah.AdapterSlug, 18),
				truncateRunes(ah.Backend, 10),
				string(ah.CircuitState),
				ah.ConsecutiveFailures,
				errTxt,
			))
		}
	}

	if len(m.state.Manifest) > 0 {
		lines = append(lines, "", " "+t.muted.Render("manifest"))
		for _, mf := range m.state.Manifest {
			note := ""
			if mf.Notes != "" {
				note = " · " + truncateRunes(mf.Notes, innerW-38)
			}
			lines = append(lines, fmt.Sprintf("  %-18s v%-8s %s%s",
				truncateRunes(mf.AdapterSlug, 18),
				truncateRunes(mf.Version, 8),
				t.whisper.Render(string(mf.AvailabilityClass)),
				t.whisper.Render(note),
			))
		}
	}

	if len(m.state.RecentSmokeTests) > 0 {
		lines = append(lines, "", " "+t.muted.Render("smoke tests"))
		for _, sm := range m.state.RecentSmokeTests {
			st := t.mint
			if strings.Contains(strings.ToLower(sm.Result), "fail") || strings.Contains(strings.ToLower(sm.Result), "err") {
				st = t.rose
			}
			lines = append(lines, fmt.Sprintf("  %-18s %s  %s",
				truncateRunes(sm.AdapterSlug, 18),
				st.Render(truncateRunes(sm.Result, 10)),
				t.whisper.Render(sm.StartedAt.Format("2006-01-02 15:04")),
			))
		}
	}

	if m.errorNotice != "" {
		lines = append(lines, "", " "+t.rose.Render("! "+truncateRunes(m.errorNotice, innerW)))
	} else if m.statusNotice != "" {
		lines = append(lines, "", " "+t.muted.Render(truncateRunes(m.statusNotice, innerW)))
	}

	maxSc := len(lines) - (h - 2)
	if maxSc < 0 {
		maxSc = 0
	}
	sc := clampInt(m.diagScroll, 0, maxSc)
	end := sc + (h - 2)
	if end > len(lines) {
		end = len(lines)
	}
	return strings.Join(lines[sc:end], "\n") + "\n " + t.whisper.Render("r refresh doctor  ·  j/k scroll  ·  esc back")
}

func (m Model) renderHelpModal(w int) string {
	t := m.theme
	mw := 48
	if mw > w-4 {
		mw = w - 4
	}
	lines := []string{
		t.mint.Render("shortcuts"),
		t.divider.Render(strings.Repeat("─", mw-6)),
		t.muted.Render("/          open command palette"),
		t.muted.Render("enter      search / select"),
		t.muted.Render("↓          browse trends from home"),
		t.muted.Render("tab        switch sources ↔ report"),
		t.muted.Render("wheel, j/k scroll sources or report"),
		t.muted.Render("o          open url safely"),
		t.muted.Render("e          export markdown"),
		t.muted.Render("r          retry / refresh"),
		t.muted.Render("g          groq re-synth (if enabled)"),
		t.muted.Render("esc        back / cancel"),
		t.muted.Render("ctrl+c     quit"),
	}
	return t.modal.Width(mw).Render(strings.Join(lines, "\n"))
}

func (m Model) renderGroqConfirmModal(w int) string {
	t := m.theme
	mw := 52
	if mw > w-4 {
		mw = w - 4
	}
	lines := []string{
		t.amberBold.Render("re-synthesize with groq?"),
		t.divider.Render(strings.Repeat("─", mw-6)),
		t.muted.Render("authorized excerpts from this search will be"),
		t.muted.Render("sent to the Groq API within your spend cap."),
		"",
		t.amber.Render("[y] confirm") + "    " + t.whisper.Render("[n / esc] cancel"),
	}
	return t.modalWarn.Width(mw).Render(strings.Join(lines, "\n"))
}
