package research

import (
	"strings"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

// NormalizeStats summarizes what sanitization and deduplication dropped or aliased.
type NormalizeStats struct {
	TotalInput        int                 `json:"total_input"`
	DroppedInvalidURL int                 `json:"dropped_invalid_url"`
	DeduplicatedID    int                 `json:"deduplicated_id"`
	DeduplicatedURL   int                 `json:"deduplicated_url"`
	MissingParents    int                 `json:"missing_parents"`
	Aliases           map[string][]string `json:"aliases,omitempty"`
}

// SkippedCount returns total dropped + deduplicated items.
func (s NormalizeStats) SkippedCount() int {
	return s.DroppedInvalidURL + s.DeduplicatedID + s.DeduplicatedURL
}

// NormalizeAndDedupe sanitizes all untrusted text fields, validates HTTP(S) URLs,
// strips tracking parameters for deduplication keys, and deduplicates exact
// provider item IDs and mirrored canonical URLs while preserving distinct
// comments/replies and genuine dissent.
func NormalizeAndDedupe(sources []model.Source) ([]model.Source, NormalizeStats) {
	stats := NormalizeStats{
		TotalInput: len(sources),
		Aliases:    make(map[string][]string),
	}
	if len(sources) == 0 {
		return nil, stats
	}

	out := make([]model.Source, 0, len(sources))
	idIndex := make(map[string]int, len(sources))
	urlIndex := make(map[string]int, len(sources))

	for _, raw := range sources {
		src := cloneSource(raw)

		// Sanitize untrusted fields against ANSI/OSC/DCS/bidi escapes.
		src.BodyExcerpt = strings.TrimSpace(security.SanitizeTerminal(src.BodyExcerpt))
		if src.Title != nil {
			t := strings.TrimSpace(security.SanitizeTerminal(*src.Title))
			src.Title = &t
		}
		if src.Community != nil {
			c := strings.TrimSpace(security.SanitizeTerminal(*src.Community))
			src.Community = &c
		}
		if src.Upstream != nil {
			u := strings.TrimSpace(security.SanitizeTerminal(*src.Upstream))
			src.Upstream = &u
		}
		if src.AdapterSlug != "" {
			src.AdapterSlug = security.SanitizeTerminal(src.AdapterSlug)
		}
		if src.AdapterBackend != "" {
			src.AdapterBackend = security.SanitizeTerminal(src.AdapterBackend)
		}

		// Validate canonical HTTP(S) URL strictly.
		validatedURL, err := security.ValidateHTTPURL(src.CanonicalURL)
		if err != nil {
			stats.DroppedInvalidURL++
			continue
		}
		src.CanonicalURL = validatedURL

		dedupeURL, err := security.StripTrackingParams(validatedURL)
		if err != nil {
			dedupeURL = validatedURL
		}

		// 1. Deduplicate exact provider item IDs when present.
		hasItemID := src.ProviderItemID != nil && strings.TrimSpace(*src.ProviderItemID) != ""
		if hasItemID {
			itemIDKey := string(src.Provider) + "\x00id\x00" + strings.TrimSpace(*src.ProviderItemID)
			if existingIdx, exists := idIndex[itemIDKey]; exists {
				stats.DeduplicatedID++
				kept := mergeSourceMetadata(out[existingIdx], src)
				out[existingIdx] = kept
				recordAlias(stats.Aliases, aliasKey(kept), aliasKey(src))
				continue
			}

			// Comments/replies with distinct provider_item_id MUST be preserved
			// even if they share a parent/thread canonical URL.
			if isDiscussionReply(src.EvidenceKind) {
				idx := len(out)
				out = append(out, src)
				idIndex[itemIDKey] = idx
				continue
			}

			// For top-level posts/snippets/trends, also check canonical URL mirror key.
			urlKey := string(src.Provider) + "\x00kind\x00" + string(src.EvidenceKind) + "\x00url\x00" + dedupeURL
			if existingIdx, exists := urlIndex[urlKey]; exists {
				stats.DeduplicatedURL++
				kept := mergeSourceMetadata(out[existingIdx], src)
				out[existingIdx] = kept
				idIndex[itemIDKey] = existingIdx
				recordAlias(stats.Aliases, aliasKey(kept), aliasKey(src))
				continue
			}

			idx := len(out)
			out = append(out, src)
			idIndex[itemIDKey] = idx
			urlIndex[urlKey] = idx
			continue
		}

		// 2. Without provider_item_id: deduplicate by canonicalized URL within provider+kind.
		// For comments/replies without item IDs, include body digest key so distinct replies
		// sharing a thread URL are preserved rather than silently collapsed.
		urlKey := string(src.Provider) + "\x00kind\x00" + string(src.EvidenceKind) + "\x00url\x00" + dedupeURL
		if isDiscussionReply(src.EvidenceKind) {
			urlKey += "\x00body\x00" + strings.ToLower(src.BodyExcerpt)
		}
		if existingIdx, exists := urlIndex[urlKey]; exists {
			stats.DeduplicatedURL++
			kept := mergeSourceMetadata(out[existingIdx], src)
			out[existingIdx] = kept
			recordAlias(stats.Aliases, aliasKey(kept), aliasKey(src))
			continue
		}

		idx := len(out)
		out = append(out, src)
		urlIndex[urlKey] = idx
	}

	if len(stats.Aliases) == 0 {
		stats.Aliases = nil
	}
	return out, stats
}

func isDiscussionReply(kind model.EvidenceKind) bool {
	return kind == model.EvidenceKindRedditComment || kind == model.EvidenceKindXReply
}

func aliasKey(src model.Source) string {
	if src.ID != "" {
		return src.ID
	}
	if src.ProviderItemID != nil && *src.ProviderItemID != "" {
		return string(src.Provider) + ":" + *src.ProviderItemID
	}
	return src.CanonicalURL
}

func recordAlias(aliases map[string][]string, kept, dup string) {
	if kept == "" || dup == "" || kept == dup {
		return
	}
	for _, existing := range aliases[kept] {
		if existing == dup {
			return
		}
	}
	aliases[kept] = append(aliases[kept], dup)
}

// mergeSourceMetadata enriches existing with non-empty fields from candidate without
// discarding original provenance.
func mergeSourceMetadata(existing, candidate model.Source) model.Source {
	out := existing
	if out.Title == nil || *out.Title == "" {
		if candidate.Title != nil && *candidate.Title != "" {
			t := *candidate.Title
			out.Title = &t
		}
	}
	if len(candidate.BodyExcerpt) > len(out.BodyExcerpt) {
		out.BodyExcerpt = candidate.BodyExcerpt
	}
	if out.PublishedAt == nil && candidate.PublishedAt != nil {
		ts := *candidate.PublishedAt
		out.PublishedAt = &ts
	}
	if out.ParentProviderID == nil && candidate.ParentProviderID != nil {
		p := *candidate.ParentProviderID
		out.ParentProviderID = &p
	}
	if out.RootProviderID == nil && candidate.RootProviderID != nil {
		r := *candidate.RootProviderID
		out.RootProviderID = &r
	}
	if out.ReplyDepth == nil && candidate.ReplyDepth != nil {
		d := *candidate.ReplyDepth
		out.ReplyDepth = &d
	}
	if out.Community == nil && candidate.Community != nil {
		c := *candidate.Community
		out.Community = &c
	}
	if out.Upstream == nil && candidate.Upstream != nil {
		u := *candidate.Upstream
		out.Upstream = &u
	}
	if candidate.ProviderRank != nil && (out.ProviderRank == nil || *candidate.ProviderRank < *out.ProviderRank) {
		pr := *candidate.ProviderRank
		out.ProviderRank = &pr
	}
	if len(candidate.Engagement) > 0 {
		if out.Engagement == nil {
			out.Engagement = make(map[string]int, len(candidate.Engagement))
		}
		for k, v := range candidate.Engagement {
			if prev, ok := out.Engagement[k]; !ok || v > prev {
				out.Engagement[k] = v
			}
		}
	}
	return out
}

func cloneSource(src model.Source) model.Source {
	cp := src
	if src.AdapterVersion != nil {
		v := *src.AdapterVersion
		cp.AdapterVersion = &v
	}
	if src.ProviderItemID != nil {
		v := *src.ProviderItemID
		cp.ProviderItemID = &v
	}
	if src.Upstream != nil {
		v := *src.Upstream
		cp.Upstream = &v
	}
	if src.Title != nil {
		v := *src.Title
		cp.Title = &v
	}
	if src.PublishedAt != nil {
		v := *src.PublishedAt
		cp.PublishedAt = &v
	}
	if src.ParentProviderID != nil {
		v := *src.ParentProviderID
		cp.ParentProviderID = &v
	}
	if src.RootProviderID != nil {
		v := *src.RootProviderID
		cp.RootProviderID = &v
	}
	if src.ParentSourceID != nil {
		v := *src.ParentSourceID
		cp.ParentSourceID = &v
	}
	if src.RootSourceID != nil {
		v := *src.RootSourceID
		cp.RootSourceID = &v
	}
	if src.ReplyDepth != nil {
		v := *src.ReplyDepth
		cp.ReplyDepth = &v
	}
	if src.Community != nil {
		v := *src.Community
		cp.Community = &v
	}
	if src.ProviderRank != nil {
		v := *src.ProviderRank
		cp.ProviderRank = &v
	}
	if src.Rank != nil {
		v := *src.Rank
		cp.Rank = &v
	}
	if src.Engagement != nil {
		cp.Engagement = make(map[string]int, len(src.Engagement))
		for k, v := range src.Engagement {
			cp.Engagement[k] = v
		}
	}
	return cp
}
