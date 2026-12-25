package research

import (
	"strings"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
)

const (
	// ContextUnavailableMarker marks a reply whose parent post/comment is missing
	// or deleted. Missing parent content is never reconstructed (PRD P-03, TRD §4.1).
	ContextUnavailableMarker = "[context unavailable]"

	RelationReplyTo       = "reply_to"
	RelationMissingParent = "missing_parent"
	RelationThreadRoot    = "thread_root"
)

// ResolveThreads links discussion replies/comments to their parent and root
// Source.ID values (e.g. R1/C1/X1), marks missing/deleted parents explicitly as
// "context unavailable" without reconstructing them, and builds []model.SourceEdge
// records for storage.
func ResolveThreads(searchID uuid.UUID, sources []model.Source) ([]model.Source, []model.SourceEdge, int) {
	if len(sources) == 0 {
		return nil, nil, 0
	}

	out := make([]model.Source, len(sources))
	byProviderItem := make(map[string]string, len(sources))
	bySourceID := make(map[string]bool, len(sources))

	for i, src := range sources {
		cp := cloneSource(src)
		out[i] = cp
		if cp.ID != "" {
			bySourceID[cp.ID] = true
		}
		if cp.ProviderItemID != nil && strings.TrimSpace(*cp.ProviderItemID) != "" {
			key := providerItemKey(cp.Provider, strings.TrimSpace(*cp.ProviderItemID))
			byProviderItem[key] = cp.ID
		}
	}

	var edges []model.SourceEdge
	missingParents := 0

	for i := range out {
		src := &out[i]

		hasParentRef := src.ParentProviderID != nil && strings.TrimSpace(*src.ParentProviderID) != ""
		hasRootRef := src.RootProviderID != nil && strings.TrimSpace(*src.RootProviderID) != ""

		// Link parent if referenced.
		if hasParentRef {
			parentPID := strings.TrimSpace(*src.ParentProviderID)
			if parentSID, ok := byProviderItem[providerItemKey(src.Provider, parentPID)]; ok && parentSID != "" {
				p := parentSID
				src.ParentSourceID = &p
			} else {
				src.ParentSourceID = nil
				missingParents++
				markContextUnavailable(src)
			}
		} else if src.ParentSourceID != nil && !bySourceID[*src.ParentSourceID] {
			src.ParentSourceID = nil
			missingParents++
			markContextUnavailable(src)
		}

		// Link root if referenced.
		if hasRootRef {
			rootPID := strings.TrimSpace(*src.RootProviderID)
			if rootSID, ok := byProviderItem[providerItemKey(src.Provider, rootPID)]; ok && rootSID != "" {
				r := rootSID
				src.RootSourceID = &r
			} else {
				src.RootSourceID = nil
			}
		} else if src.RootSourceID != nil && !bySourceID[*src.RootSourceID] {
			src.RootSourceID = nil
		}

		// Emit SourceEdge only for discussion replies/items with parent or root context.
		if !isDiscussionReply(src.EvidenceKind) && !hasParentRef && !hasRootRef && src.ParentSourceID == nil && src.RootSourceID == nil {
			continue
		}

		edge := model.SourceEdge{
			SearchID:       searchID,
			ChildSourceID:  src.ID,
			ParentSourceID: copyStrPtr(src.ParentSourceID),
			RootSourceID:   copyStrPtr(src.RootSourceID),
		}

		switch {
		case edge.ParentSourceID != nil:
			edge.Relation = RelationReplyTo
		case hasParentRef:
			edge.Relation = RelationMissingParent
		case edge.RootSourceID != nil:
			edge.Relation = RelationThreadRoot
		default:
			// Unlinked reply with no parent or root ref is still marked with missing_parent
			// so consumers know its thread context is absent.
			edge.Relation = RelationMissingParent
			missingParents++
			markContextUnavailable(src)
		}

		edges = append(edges, edge)
	}

	return out, edges, missingParents
}

func providerItemKey(provider model.Provider, itemID string) string {
	return string(provider) + "\x00" + itemID
}

func markContextUnavailable(src *model.Source) {
	lower := strings.ToLower(src.BodyExcerpt)
	if strings.Contains(lower, "context unavailable") {
		return
	}
	if strings.TrimSpace(src.BodyExcerpt) == "" {
		src.BodyExcerpt = ContextUnavailableMarker
		return
	}
	src.BodyExcerpt = ContextUnavailableMarker + " " + src.BodyExcerpt
}

func copyStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
