package ui

import (
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

// Pure black (#000000), soft, quiet palette — zero blue-slate tints, zero neon.
const (
	ColorBG          = lipgloss.Color("#000000")
	ColorText        = lipgloss.Color("#E0E8E4")
	ColorMuted       = lipgloss.Color("#A1B2AB")
	ColorWhisper     = lipgloss.Color("#798C84")
	ColorBorder      = lipgloss.Color("#2A3A37")
	ColorBorderFocus = lipgloss.Color("#4E8A75")
	ColorMint        = lipgloss.Color("#92DFC4")
	ColorAmber       = lipgloss.Color("#C9AD7A")
	ColorRose        = lipgloss.Color("#C47B7B")
)

type themeStyles struct {
	canvas     lipgloss.Style
	text       lipgloss.Style
	textBold   lipgloss.Style
	muted      lipgloss.Style
	whisper    lipgloss.Style
	mint       lipgloss.Style
	mintBold   lipgloss.Style
	amber      lipgloss.Style
	amberBold  lipgloss.Style
	rose       lipgloss.Style
	divider    lipgloss.Style
	inputBox   lipgloss.Style
	inputIdle  lipgloss.Style
	pill       lipgloss.Style
	pillFocus  lipgloss.Style
	panel      lipgloss.Style
	panelFocus lipgloss.Style
	modal      lipgloss.Style
	modalWarn  lipgloss.Style
}

func newTheme() themeStyles {
	bg := ColorBG
	return themeStyles{
		canvas: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText),
		text: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText),
		textBold: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText).
			Bold(true),
		muted: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorMuted),
		whisper: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorWhisper),
		mint: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorMint),
		mintBold: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorMint).
			Bold(true),
		amber: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorAmber),
		amberBold: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorAmber).
			Bold(true),
		rose: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorRose),
		divider: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorBorder),
		inputBox: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorBorderFocus).
			BorderBackground(bg).
			Padding(0, 1),
		inputIdle: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorBorder).
			BorderBackground(bg).
			Padding(0, 1),
		pill:      lipgloss.NewStyle().Background(bg).Foreground(ColorMuted).Padding(0, 1),
		pillFocus: lipgloss.NewStyle().Background(bg).Foreground(ColorMint).Bold(true).Underline(true).Padding(0, 1),
		panel: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorBorder).
			BorderBackground(bg).
			Padding(0, 1),
		panelFocus: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorBorderFocus).
			BorderBackground(bg).
			Padding(0, 1),
		modal: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorBorderFocus).
			BorderBackground(bg).
			Padding(1, 2),
		modalWarn: lipgloss.NewStyle().
			Background(bg).
			Foreground(ColorText).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorAmber).
			BorderBackground(bg).
			Padding(1, 2),
	}
}

func sanitize(s string) string {
	return security.SanitizeTerminal(s)
}

func sanitizeOneLine(s string) string {
	clean := security.SanitizeTerminal(s)
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\t", " ")
	return strings.Join(strings.Fields(clean), " ")
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	return ansi.Truncate(sanitizeOneLine(s), max, "…")
}

func formatProviderName(p model.Provider) string {
	switch p {
	case model.ProviderGoogle:
		return "web"
	case model.ProviderReddit:
		return "reddit"
	case model.ProviderX:
		return "x"
	case model.ProviderTopicTrends:
		return "trends"
	default:
		return strings.ToLower(string(p))
	}
}

func (t themeStyles) providerBadge(state model.ProviderState, avail model.AvailabilityClass, hasStatus bool) (string, lipgloss.Style, string) {
	if !hasStatus {
		if avail == model.AvailabilityBestEffort {
			return "~", t.amber, "best-effort"
		}
		return "·", t.muted, "not checked"
	}
	switch state {
	case model.ProviderOK:
		if avail == model.AvailabilityBestEffort {
			return "~", t.amber, "best-effort"
		}
		return "✓", t.mint, "available"
	case model.ProviderPartial:
		return "~", t.amber, "partial"
	case model.ProviderDegraded:
		return "~", t.amber, "degraded"
	case model.ProviderSkippedCircuitOpen:
		return "!", t.rose, "circuit open"
	case model.ProviderUnsupportedByConfig:
		return "–", t.muted, "unavailable"
	case model.ProviderDisabled:
		return "–", t.whisper, "disabled"
	case model.ProviderTimeout:
		return "!", t.amber, "timeout"
	case model.ProviderCancelled:
		return "–", t.muted, "cancelled"
	case model.ProviderFailed:
		return "✗", t.rose, "failed"
	default:
		return "~", t.muted, string(state)
	}
}

// sparkGlyphs map non-nil relative interest (0..100). Missing/nil points ALWAYS use '·', never '▁' or '0'.
var sparkGlyphs = []rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// renderSparkline renders a normalized 0..100 time series preserving nil gaps as '·' (never '0').
func (t themeStyles) renderSparkline(points []model.TopicTrendPoint) string {
	if len(points) == 0 {
		return t.whisper.Render("(no points)")
	}
	var b strings.Builder
	hasPartial := false
	for _, pt := range points {
		if pt.Partial != nil && *pt.Partial {
			hasPartial = true
		}
		if pt.Interest == nil {
			b.WriteString(t.whisper.Render("·"))
			continue
		}
		v := *pt.Interest
		if v < 0 {
			v = 0
		}
		if v > 100 {
			v = 100
		}
		idx := (v * (len(sparkGlyphs) - 1)) / 100
		glyph := string(sparkGlyphs[idx])
		if pt.Partial != nil && *pt.Partial {
			b.WriteString(t.amber.Render(glyph))
		} else {
			b.WriteString(t.mint.Render(glyph))
		}
	}
	if hasPartial {
		b.WriteString(t.whisper.Render(" (amber=partial)"))
	}
	return b.String()
}

// formatTrendValue renders a trend interest value without converting nil to "0".
func formatTrendValue(v *int) string {
	if v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%d", *v)
}

func wrapText(s string, width int) []string {
	return strings.Split(ansi.Wrap(sanitize(s), max(4, width), ""), "\n")
}

func padRightWidth(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + lipgloss.NewStyle().Background(ColorBG).Render(strings.Repeat(" ", width-w))
}

func clampInt(v, minV, maxV int) int {
	if maxV < minV {
		return minV
	}
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}
