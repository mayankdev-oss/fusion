package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/research"
	"github.com/mayankdev-oss/fusion/internal/security"
)

func sanitize(s string) string {
	return security.SanitizeTerminal(security.RedactSecrets(s))
}

func formatUsage() string {
	var b strings.Builder
	b.WriteString("fusion (v0.3 core) — local-first research engine\n\n")
	b.WriteString("Commands:\n")
	b.WriteString("  doctor   [--local] [--demo] [--config path] [--json]\n")
	b.WriteString("  search   <query> [--mode quick|deep] [--source csv] [--geo IN] [--time week|month|year]\n")
	b.WriteString("                   [--trend-keyword kw] [--no-ai] [--demo] [--demo-scenario name]\n")
	b.WriteString("                   [--format text|markdown|json] [--groq] [--confirm-groq] [--config path]\n")
	b.WriteString("  trends   [--geo IN] [--limit 10] [--demo] [--format text|json] [--config path]\n")
	b.WriteString("  history  [--limit 20] [--config path] [--json]\n")
	b.WriteString("  export   <search-id> [--format markdown|json] [--out path] [--config path]\n")
	b.WriteString("  resynth  <search-id> --groq --confirm-groq [--format markdown|json] [--config path]\n")
	b.WriteString("  health   [--reset] [--config path] [--json]\n")
	b.WriteString("  cache    <purge|clear|clear-history> [--config path]\n")
	b.WriteString("  update   [--config path]\n")
	b.WriteString("  version\n\n")
	b.WriteString("Quickstart:\n")
	b.WriteString("  fusion                        # launch interactive TUI (live, zero synthetic data)\n")
	b.WriteString("  fusion --demo                 # launch interactive TUI in explicit demo mode\n")
	b.WriteString("  fusion doctor --local --demo\n")
	b.WriteString("  fusion search --demo \"Go TUI frameworks\"\n")
	return b.String()
}

func formatDegradedBanner(statuses []model.ProviderStatus, degraded []string, warnings []string) string {
	var lines []string
	for _, w := range warnings {
		lines = append(lines, "WARN: "+sanitize(w))
	}
	if len(degraded) > 0 {
		lines = append(lines, "DEGRADED PROVIDERS: "+sanitize(strings.Join(degraded, "; ")))
	}
	for _, st := range statuses {
		if st.State == model.ProviderOK || st.State == model.ProviderDisabled {
			continue
		}
		if len(degraded) > 0 && st.State.IsDegraded() {
			// Include per-adapter details only if degradedReason adds context beyond summary.
			reason := ""
			if st.DegradedReason != nil {
				reason = sanitize(*st.DegradedReason)
			}
			line := fmt.Sprintf("  [%s] %s (%s/%s, %s, circuit=%s)",
				st.State, st.Provider, st.AdapterSlug, st.AdapterBackend, st.AvailabilityClass, st.CircuitState)
			if reason != "" {
				line += " - " + reason
			}
			lines = append(lines, line)
		} else if !st.State.IsDegraded() {
			lines = append(lines, fmt.Sprintf("  [%s] %s (%s/%s)", st.State, st.Provider, st.AdapterSlug, st.AdapterBackend))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func formatDoctorText(rep DoctorReport) string {
	var b strings.Builder
	mode := "live"
	if rep.Demo {
		mode = "demo (zero network)"
	}
	fmt.Fprintf(&b, "fusion Doctor [%s] | DB: %s\n\n", mode, sanitize(rep.DBPath))
	fmt.Fprintf(&b, "%-14s %-14s %-20s %-12s %-28s %-8s %s\n",
		"PROVIDER", "ADAPTER", "BACKEND", "RESULT", "AVAILABILITY", "CIRCUIT", "DETAIL")
	b.WriteString(strings.Repeat("-", 120) + "\n")
	for _, c := range rep.Checks {
		detail := sanitize(c.Detail)
		if c.VersionMismatch && c.VersionWarning != "" {
			detail += " | VERSION: " + sanitize(c.VersionWarning)
		}
		if c.Alert {
			detail += fmt.Sprintf(" | ALERT: %d consecutive failures", c.ConsecutiveFails)
		}
		fmt.Fprintf(&b, "%-14s %-14s %-20s %-12s %-28s %-8s %s\n",
			c.Provider,
			c.AdapterSlug,
			c.Backend,
			c.Result,
			c.StatusLabel,
			c.CircuitState,
			detail,
		)
	}

	b.WriteString("\nOptional Python Helpers:\n")
	for _, h := range rep.Helpers {
		state := "missing (optional)"
		if h.Installed {
			state = "installed (" + sanitize(h.Path) + ")"
		}
		fmt.Fprintf(&b, "  - %-10s (%s): %s — %s\n", h.Name, h.Adapter, state, sanitize(h.Note))
	}

	if len(rep.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, w := range rep.Warnings {
			fmt.Fprintf(&b, "  - %s\n", sanitize(w))
		}
	}
	return b.String()
}

func formatSearchText(res research.ResearchResult, policy *security.Policy) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Search ID: %s\n", res.Snapshot.SearchID.String())
	fmt.Fprintf(&b, "Query: %s\n", sanitize(res.Plan.Request.Query))
	fmt.Fprintf(&b, "Mode: %s | Geo: %s | TimeRange: %s | Est. Cost: %s (%s)\n",
		res.Plan.Request.Mode,
		sanitize(res.Plan.Request.Geo),
		res.Plan.Request.TimeRange,
		res.Plan.EstimatedCost.String(),
		res.Plan.CostState,
	)
	fmt.Fprintf(&b, "Snapshot: %s | Sources: %d | Elapsed: %dms\n\n",
		res.Snapshot.SnapshotHash,
		len(res.SourcesByID),
		res.ElapsedMS,
	)

	for _, id := range browseIDs(res.SourcesByID) {
		src := res.SourcesByID[id]
		if src.IsGoogleAIAnswer() && policy.AllowedForSource(src, security.ScopeDisplay) {
			fmt.Fprintf(&b, "Google AI Mode [%s]\n%s\n\n", id, sanitize(src.BodyExcerpt))
			break
		}
	}
	if res.Report != nil {
		r := res.Report
		fmt.Fprintf(&b, "Short Answer:\n  %s%s\n\n", sanitize(r.ShortAnswer.Text), formatInlineCitations(r.ShortAnswer.CitationIDs))

		b.WriteString("Findings:\n")
		if len(r.Findings) == 0 {
			b.WriteString("  - None.\n")
		} else {
			for _, f := range r.Findings {
				fmt.Fprintf(&b, "  - %s%s\n", sanitize(f.Text), formatInlineCitations(f.CitationIDs))
			}
		}
		b.WriteString("\n")

		b.WriteString("Disagreements:\n")
		if len(r.Disagreements) == 0 {
			b.WriteString("  - No disagreement observed in the retrieved sample.\n")
		} else {
			for _, d := range r.Disagreements {
				fmt.Fprintf(&b, "  - %s%s\n", sanitize(d.Text), formatInlineCitations(d.CitationIDs))
			}
		}
		b.WriteString("\n")

		if r.TrendContext.Status != model.TrendContextNotRequested {
			fmt.Fprintf(&b, "Trend Context (%s):\n  %s%s\n\n",
				r.TrendContext.Status,
				sanitize(r.TrendContext.Text),
				formatInlineCitations(r.TrendContext.CitationIDs),
			)
		}
		b.WriteString("Limitations:\n")
		if len(r.Limitations) == 0 {
			b.WriteString("  - None reported.\n")
		} else {
			for _, lim := range r.Limitations {
				fmt.Fprintf(&b, "  - %s\n", sanitize(lim))
			}
		}
		b.WriteString("\n")

		fmt.Fprintf(&b, "Conclusion (coverage=%s, insufficient=%t):\n  %s%s\n\n",
			r.Coverage,
			r.InsufficientEvidence,
			sanitize(r.Conclusion.Text),
			formatInlineCitations(r.Conclusion.CitationIDs),
		)
	} else {
		b.WriteString("Report: none (AI disabled or synthesis unavailable; showing permitted sources below)\n\n")
	}

	b.WriteString("Sources:\n")
	shown := 0
	for _, id := range browseIDs(res.SourcesByID) {
		src, ok := res.SourcesByID[id]
		if !ok || !policy.AllowedForSource(src, security.ScopeDisplay) {
			continue
		}
		shown++
		title := "(untitled)"
		if src.Title != nil && strings.TrimSpace(*src.Title) != "" {
			title = sanitize(*src.Title)
		}
		if title == "(untitled)" && src.BodyExcerpt != "" {
			title = sanitize(src.BodyExcerpt)
		}
		provider := string(src.Provider)
		if src.Upstream != nil && (src.Provider == model.ProviderReddit || src.Provider == model.ProviderX) {
			provider += " via " + sanitize(*src.Upstream)
		}
		if src.Provider == model.ProviderGoogle && src.Upstream != nil {
			provider = "web via " + sanitize(*src.Upstream)
		}
		fmt.Fprintf(&b, "  [%s] (%s | %s | %s) %s\n",
			src.ID, provider, src.EvidenceKind, src.AvailabilityClass, title)
		if src.CanonicalURL != "" {
			fmt.Fprintf(&b, "        %s (%s)\n", sanitize(src.CanonicalURL), src.LinkKind)
		}
	}
	if shown == 0 {
		b.WriteString("  No display-permitted sources.\n")
	}
	return b.String()
}

func formatInlineCitations(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return " [" + strings.Join(ids, ", ") + "]"
}

func formatTrendsText(items []model.TrendingNowItem, geo string, fetchedAt time.Time, stale bool, fromCache bool, demo bool) string {
	var b strings.Builder
	freshLabel := "fresh"
	if stale {
		freshLabel = "STALE"
	} else if fromCache {
		freshLabel = "cached"
	}
	fmt.Fprintf(&b, "Trending Now (geo=%s, %s, fetched=%s)\n",
		sanitize(geo),
		freshLabel,
		fetchedAt.UTC().Format(time.RFC3339),
	)
	if !demo {
		b.WriteString("Data source: Google Trends\n")
	}
	if len(items) == 0 {
		b.WriteString("No trending items returned.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "%-4s %-34s %-12s %s\n", "#", "KEYWORD", "VOLUME", "GROWTH")
	b.WriteString(strings.Repeat("-", 70) + "\n")
	for i, item := range items {
		vol := "-"
		if item.ReportedVolume != nil && *item.ReportedVolume != "" {
			vol = sanitize(*item.ReportedVolume)
		}
		growth := "-"
		if item.GrowthPct != nil {
			growth = fmt.Sprintf("%.0f%%", *item.GrowthPct)
		}
		fmt.Fprintf(&b, "%-4d %-34s %-12s %s\n", i+1, sanitize(item.Keyword), vol, growth)
	}
	b.WriteString("\nNote: Trending Now is discovery-only; selecting a keyword never auto-runs a search.\n")
	return b.String()
}

func formatHistoryText(records []model.SearchRecord) string {
	if len(records) == 0 {
		return "No saved searches found.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-36s %-20s %-10s %-6s %s\n", "SEARCH ID", "CREATED (UTC)", "STATUS", "MODE", "QUERY")
	b.WriteString(strings.Repeat("-", 105) + "\n")
	for _, rec := range records {
		meta := decodeSearchMetadata(rec.FiltersJSON)
		mode := string(meta.Mode)
		if mode == "" {
			mode = "-"
		}
		fmt.Fprintf(&b, "%-36s %-20s %-10s %-6s %s\n",
			rec.ID.String(),
			rec.CreatedAt.UTC().Format("2006-01-02 15:04:05"),
			sanitize(rec.Status),
			mode,
			sanitize(rec.Query),
		)
	}
	return b.String()
}

func formatHealthText(rep HealthReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "fusion Health | DB: %s | Alert threshold: %d consecutive failures\n\n",
		sanitize(rep.DBPath), rep.FailureThreshold)

	if len(rep.Alerts) > 0 {
		b.WriteString("ALERTS:\n")
		for _, a := range rep.Alerts {
			fmt.Fprintf(&b, "  ! %s\n", sanitize(a))
		}
		b.WriteString("\n")
	}

	b.WriteString("Adapter Health:\n")
	if len(rep.AdapterHealth) == 0 {
		b.WriteString("  (no adapter health records yet; run `fusion doctor --local`)\n")
	} else {
		fmt.Fprintf(&b, "  %-14s %-20s %-10s %-6s %-20s %s\n",
			"ADAPTER", "BACKEND", "CIRCUIT", "FAILS", "COOLDOWN UNTIL", "LAST ERROR")
		for _, h := range rep.AdapterHealth {
			cooldown := "-"
			if h.CooldownUntil != nil {
				cooldown = h.CooldownUntil.UTC().Format(time.RFC3339)
			}
			lastErr := "-"
			if h.LastErrorCode != nil && *h.LastErrorCode != "" {
				lastErr = sanitize(*h.LastErrorCode)
			}
			fmt.Fprintf(&b, "  %-14s %-20s %-10s %-6d %-20s %s\n",
				h.AdapterSlug, h.Backend, h.CircuitState, h.ConsecutiveFailures, cooldown, lastErr)
		}
	}

	b.WriteString("\nPinned Manifest:\n")
	if len(rep.Manifest) == 0 {
		b.WriteString("  (no manifest entries yet)\n")
	} else {
		for _, m := range rep.Manifest {
			fmt.Fprintf(&b, "  - %-14s v%-18s [%s] %s\n",
				m.AdapterSlug, m.Version, m.AvailabilityClass, sanitize(m.Notes))
		}
	}

	b.WriteString("\nRecent Smoke Tests:\n")
	if len(rep.RecentSmokeTests) == 0 {
		b.WriteString("  (no smoke tests recorded yet)\n")
	} else {
		for _, st := range rep.RecentSmokeTests {
			fmt.Fprintf(&b, "  - %s %-14s %-20s %-5s %s\n",
				st.StartedAt.UTC().Format(time.RFC3339),
				st.AdapterSlug,
				st.Backend,
				sanitize(st.Result),
				sanitize(st.Detail),
			)
		}
	}
	return b.String()
}
