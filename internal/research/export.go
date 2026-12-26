package research

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

// ExportPayload is the permission-gated JSON export structure (PRD P-13, TRD §8).
type ExportPayload struct {
	Attribution        []string               `json:"attribution,omitempty"`
	SearchID           string                 `json:"search_id"`
	SnapshotHash       string                 `json:"snapshot_hash"`
	GeneratedAt        time.Time              `json:"generated_at"`
	Coverage           string                 `json:"coverage"`
	DegradedProviders  []string               `json:"degraded_providers"`
	LocalModelNotice   string                 `json:"local_model_notice,omitempty"`
	OmittedSourceCount int                    `json:"omitted_source_count"`
	ProviderStatuses   []model.ProviderStatus `json:"provider_statuses"`
	Report             *model.Report          `json:"report,omitempty"`
	Sources            []ExportSourceRef      `json:"sources"`
}

// ExportSourceRef holds attributed, permission-checked reference metadata for export.
type ExportSourceRef struct {
	Upstream          *string                 `json:"upstream,omitempty"`
	ID                string                  `json:"id"`
	Provider          model.Provider          `json:"provider"`
	AdapterSlug       string                  `json:"adapter_slug"`
	AdapterBackend    string                  `json:"adapter_backend"`
	AdapterVersion    *string                 `json:"adapter_version,omitempty"`
	AvailabilityClass model.AvailabilityClass `json:"availability_class"`
	EvidenceKind      model.EvidenceKind      `json:"evidence_kind"`
	EvidenceLabel     model.EvidenceLabel     `json:"evidence_label"`
	Title             *string                 `json:"title,omitempty"`
	URL               string                  `json:"url"`
	LinkKind          model.LinkKind          `json:"link_kind"`
	PublishedAt       *time.Time              `json:"published_at,omitempty"`
	RetrievedAt       time.Time               `json:"retrieved_at"`
	ParentSourceID    *string                 `json:"parent_source_id,omitempty"`
	RootSourceID      *string                 `json:"root_source_id,omitempty"`
	Excerpt           string                  `json:"excerpt"`
}

// ExportMarkdown renders a permission-gated Markdown report and source reference list.
// Any source denied for security.ScopeExport is omitted from both citations and references.
func ExportMarkdown(
	snapshot model.EvidenceSnapshot,
	report *model.Report,
	sourcesByID map[string]model.Source,
	policy *security.Policy,
) (string, error) {
	payload := buildExportPayload(snapshot, report, sourcesByID, policy)

	var b strings.Builder
	b.WriteString("# fusion Research Report\n\n")
	fmt.Fprintf(&b, "- **Search ID:** `%s`\n", payload.SearchID)
	fmt.Fprintf(&b, "- **Snapshot Hash:** `%s`\n", payload.SnapshotHash)
	fmt.Fprintf(&b, "- **Generated At:** %s\n", payload.GeneratedAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Coverage:** %s\n", payload.Coverage)
	for _, note := range payload.Attribution {
		fmt.Fprintf(&b, "- %s\n", note)
	}
	if payload.OmittedSourceCount > 0 {
		fmt.Fprintf(&b, "- **Omitted Sources (export denied):** %d\n", payload.OmittedSourceCount)
	}
	if len(payload.DegradedProviders) > 0 {
		fmt.Fprintf(&b, "- **Degraded / Unsupported Providers:** %s\n", strings.Join(payload.DegradedProviders, "; "))
	} else {
		b.WriteString("- **Degraded / Unsupported Providers:** none\n")
	}
	if payload.LocalModelNotice != "" {
		fmt.Fprintf(&b, "- **Synthesis Notice:** %s\n", payload.LocalModelNotice)
	}
	b.WriteString("\n")

	if payload.Report != nil {
		r := payload.Report
		b.WriteString("## Short Answer\n\n")
		fmt.Fprintf(&b, "%s%s\n\n", security.SanitizeTerminal(r.ShortAnswer.Text), formatCitationsMD(r.ShortAnswer.CitationIDs))

		b.WriteString("## Key Findings\n\n")
		if len(r.Findings) == 0 {
			b.WriteString("- None.\n\n")
		} else {
			for _, f := range r.Findings {
				fmt.Fprintf(&b, "- %s%s\n", security.SanitizeTerminal(f.Text), formatCitationsMD(f.CitationIDs))
			}
			b.WriteString("\n")
		}

		b.WriteString("## Disagreements\n\n")
		if len(r.Disagreements) == 0 {
			b.WriteString("- No disagreement observed in the retrieved sample.\n\n")
		} else {
			for _, d := range r.Disagreements {
				fmt.Fprintf(&b, "- %s%s\n", security.SanitizeTerminal(d.Text), formatCitationsMD(d.CitationIDs))
			}
			b.WriteString("\n")
		}

		if r.TrendContext.Status != model.TrendContextNotRequested {
			b.WriteString("## Trend Context\n\n")
			fmt.Fprintf(&b, "**Status:** `%s`\n\n", r.TrendContext.Status)
			fmt.Fprintf(&b, "%s%s\n\n", security.SanitizeTerminal(r.TrendContext.Text), formatCitationsMD(r.TrendContext.CitationIDs))
		}
		b.WriteString("## Limitations\n\n")
		if len(r.Limitations) == 0 {
			b.WriteString("- None reported.\n\n")
		} else {
			for _, lim := range r.Limitations {
				fmt.Fprintf(&b, "- %s\n", security.SanitizeTerminal(lim))
			}
			b.WriteString("\n")
		}

		b.WriteString("## Conclusion\n\n")
		fmt.Fprintf(&b, "%s%s\n\n", security.SanitizeTerminal(r.Conclusion.Text), formatCitationsMD(r.Conclusion.CitationIDs))
	} else {
		b.WriteString("## Report\n\nNo validated synthesis report is attached to this export.\n\n")
	}

	b.WriteString("## Provider Status\n\n")
	if len(payload.ProviderStatuses) == 0 {
		b.WriteString("- None recorded.\n\n")
	} else {
		for _, st := range payload.ProviderStatuses {
			line := fmt.Sprintf("- **%s** (`%s` / `%s`, `%s`): `%s` — %d results",
				st.Provider, st.AdapterSlug, st.AdapterBackend, st.AvailabilityClass, st.State, st.ResultCount)
			if st.DegradedReason != nil && *st.DegradedReason != "" {
				line += fmt.Sprintf(" (%s)", security.SanitizeTerminal(*st.DegradedReason))
			}
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}

	b.WriteString("## Sources\n\n")
	if len(payload.Sources) == 0 {
		b.WriteString("No export-permitted sources.\n")
	} else {
		for _, s := range payload.Sources {
			title := "(untitled)"
			if s.Title != nil && *s.Title != "" {
				title = *s.Title
			}
			ver := ""
			if s.AdapterVersion != nil && *s.AdapterVersion != "" {
				ver = " v" + *s.AdapterVersion
			}
			linkNote := ""
			if s.Upstream != nil {
				linkNote = " via " + security.SanitizeTerminal(*s.Upstream)
			}
			if s.LinkKind == model.LinkConstructedTrendsExplore {
				linkNote = " [constructed Trends Explore link]"
			}
			threadNote := ""
			if s.ParentSourceID != nil && *s.ParentSourceID != "" {
				threadNote += fmt.Sprintf(" ↳ parent `%s`", *s.ParentSourceID)
			}
			if s.RootSourceID != nil && *s.RootSourceID != "" {
				threadNote += fmt.Sprintf(" (root `%s`)", *s.RootSourceID)
			}
			fmt.Fprintf(&b, "- **`[%s]`** %s — %s (`%s`/`%s`%s, `%s`, `%s`)%s%s\n",
				s.ID,
				title,
				s.URL,
				s.AdapterSlug,
				s.AdapterBackend,
				ver,
				s.AvailabilityClass,
				s.EvidenceLabel,
				linkNote,
				threadNote,
			)
		}
	}

	return b.String(), nil
}

// ExportJSON renders a permission-gated indented JSON export payload.
// Any source denied for security.ScopeExport is omitted from both citations and references.
func ExportJSON(
	snapshot model.EvidenceSnapshot,
	report *model.Report,
	sourcesByID map[string]model.Source,
	policy *security.Policy,
) ([]byte, error) {
	payload := buildExportPayload(snapshot, report, sourcesByID, policy)
	return json.MarshalIndent(payload, "", "  ")
}

func buildExportPayload(
	snapshot model.EvidenceSnapshot,
	report *model.Report,
	sourcesByID map[string]model.Source,
	policy *security.Policy,
) ExportPayload {
	// Collect ordered unique sources (snapshot order first, then any extra retrieved sources in sourcesByID).
	orderedIDs := make([]string, 0, len(sourcesByID))
	seen := make(map[string]bool, len(sourcesByID))
	for _, id := range snapshot.SourceIDs {
		if _, ok := sourcesByID[id]; ok && !seen[id] {
			seen[id] = true
			orderedIDs = append(orderedIDs, id)
		}
	}
	var extras []string
	for id := range sourcesByID {
		if !seen[id] {
			extras = append(extras, id)
		}
	}
	sort.Strings(extras)
	orderedIDs = append(orderedIDs, extras...)

	permittedIDs := make(map[string]bool, len(orderedIDs))
	refs := make([]ExportSourceRef, 0, len(orderedIDs))
	omitted := 0

	for _, id := range orderedIDs {
		src := sourcesByID[id]
		if !policy.AllowedForSource(src, security.ScopeExport) {
			omitted++
			continue
		}
		permittedIDs[id] = true
		var titlePtr *string
		if src.Title != nil {
			t := security.SanitizeTerminal(*src.Title)
			titlePtr = &t
		}
		refs = append(refs, ExportSourceRef{
			Upstream:          copyStrPtr(src.Upstream),
			ID:                src.ID,
			Provider:          src.Provider,
			AdapterSlug:       src.AdapterSlug,
			AdapterBackend:    src.AdapterBackend,
			AdapterVersion:    copyStrPtr(src.AdapterVersion),
			AvailabilityClass: src.AvailabilityClass,
			EvidenceKind:      src.EvidenceKind,
			EvidenceLabel:     src.EvidenceLabel,
			Title:             titlePtr,
			URL:               src.CanonicalURL,
			LinkKind:          src.LinkKind,
			PublishedAt:       src.PublishedAt,
			RetrievedAt:       src.RetrievedAt,
			ParentSourceID:    copyStrPtr(src.ParentSourceID),
			RootSourceID:      copyStrPtr(src.RootSourceID),
			Excerpt:           security.SanitizeTerminal(src.BodyExcerpt),
		})
	}

	var filteredReport *model.Report
	coverage := "unknown"
	localNotice := ""
	if report != nil {
		fr := filterReportCitations(*report, permittedIDs)
		filteredReport = &fr
		coverage = string(fr.Coverage)
		for _, lim := range fr.Limitations {
			low := strings.ToLower(lim)
			if strings.Contains(low, "local model") || strings.Contains(low, "synthesized locally") {
				localNotice = security.SanitizeTerminal(lim)
				break
			}
		}
	}

	degraded := make([]string, len(snapshot.DegradedProviders))
	copy(degraded, snapshot.DegradedProviders)

	statuses := make([]model.ProviderStatus, len(snapshot.ProviderStatuses))
	copy(statuses, snapshot.ProviderStatuses)

	var attribution []string
	var mwmbl, trends bool
	for _, ref := range refs {
		if !mwmbl && ref.Upstream != nil && strings.EqualFold(*ref.Upstream, "mwmbl") {
			attribution = append(attribution, "Search metadata via Mwmbl (https://mwmbl.org), CC BY-NC-SA 4.0 (https://creativecommons.org/licenses/by-nc-sa/4.0/). Snippets may be shortened. Linked content retains its own rights.")
			mwmbl = true
		}
		if !trends && ref.Provider == model.ProviderTopicTrends && !sourcesByID[ref.ID].IsDemo {
			attribution = append(attribution, "Relative search interest from Google Trends (https://trends.google.com).")
			trends = true
		}
	}
	return ExportPayload{
		Attribution:        attribution,
		SearchID:           snapshot.SearchID.String(),
		SnapshotHash:       snapshot.SnapshotHash,
		GeneratedAt:        snapshot.GeneratedAt,
		Coverage:           coverage,
		DegradedProviders:  degraded,
		LocalModelNotice:   localNotice,
		OmittedSourceCount: omitted,
		ProviderStatuses:   statuses,
		Report:             filteredReport,
		Sources:            refs,
	}
}

func filterReportCitations(r model.Report, permitted map[string]bool) model.Report {
	filterStmt := func(s model.CitedStatement) model.CitedStatement {
		outIDs := make([]string, 0, len(s.CitationIDs))
		for _, id := range s.CitationIDs {
			if permitted[id] {
				outIDs = append(outIDs, id)
			}
		}
		text := security.SanitizeTerminal(s.Text)
		if len(s.CitationIDs) > 0 && len(outIDs) == 0 {
			text = "[omitted: cited source not permitted for export]"
		}
		return model.CitedStatement{
			Text:        text,
			CitationIDs: outIDs,
		}
	}

	out := r
	out.ShortAnswer = filterStmt(r.ShortAnswer)
	out.Findings = make([]model.CitedStatement, len(r.Findings))
	for i, f := range r.Findings {
		out.Findings[i] = filterStmt(f)
	}
	out.Disagreements = make([]model.CitedStatement, len(r.Disagreements))
	for i, d := range r.Disagreements {
		out.Disagreements[i] = filterStmt(d)
	}
	tcIDs := make([]string, 0, len(r.TrendContext.CitationIDs))
	for _, id := range r.TrendContext.CitationIDs {
		if permitted[id] {
			tcIDs = append(tcIDs, id)
		}
	}
	tcText := security.SanitizeTerminal(r.TrendContext.Text)
	if len(r.TrendContext.CitationIDs) > 0 && len(tcIDs) == 0 {
		tcText = "[omitted: cited source not permitted for export]"
	}
	out.TrendContext = model.TrendContext{
		Text:        tcText,
		CitationIDs: tcIDs,
		Status:      r.TrendContext.Status,
	}
	out.Limitations = make([]string, len(r.Limitations))
	for i, l := range r.Limitations {
		out.Limitations[i] = security.SanitizeTerminal(l)
	}
	out.Conclusion = filterStmt(r.Conclusion)
	return out
}

func formatCitationsMD(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return " [" + strings.Join(ids, ", ") + "]"
}
