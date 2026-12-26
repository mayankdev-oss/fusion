package research

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	// DefaultInputTokenBudget enforces the TRD §6/§9.2 8,000 input token cap.
	DefaultInputTokenBudget = 8000
	// DefaultMaxCompletionTokens enforces the TRD §6/§9.2 1,500 completion token cap.
	DefaultMaxCompletionTokens = 1500
	// reservedPromptOverheadTokens conservatively reserves space for the system prompt,
	// JSON schema instructions, degraded-provider listing, and query framing.
	reservedPromptOverheadTokens = 1200
	// defaultTrendSamplePoints limits deterministic trend timeline sampling.
	defaultTrendSamplePoints = 12
)

// TokenEstimate conservatively estimates LLM token count for text.
// Uses max((bytes+3)/4, (runes+2)/3) so ASCII is ~chars/4 and dense/non-ASCII
// text is estimated safely upward.
func TokenEstimate(s string) int {
	if s == "" {
		return 0
	}
	byBytes := (len(s) + 3) / 4
	runes := utf8.RuneCountInString(s)
	byRunes := (runes + 2) / 3
	if byRunes > byBytes {
		return byRunes
	}
	return byBytes
}

// EstimateSourceTokens conservatively estimates the serialized token footprint of one source.
func EstimateSourceTokens(src model.Source) int {
	var b strings.Builder
	b.WriteString(src.ID)
	b.WriteString(string(src.Provider))
	b.WriteString(src.AdapterSlug)
	b.WriteString(src.AdapterBackend)
	b.WriteString(string(src.AvailabilityClass))
	b.WriteString(string(src.EvidenceKind))
	b.WriteString(string(src.EvidenceLabel))
	b.WriteString(src.CanonicalURL)
	if src.Title != nil {
		b.WriteString(*src.Title)
	}
	b.WriteString(src.BodyExcerpt)
	if src.Community != nil {
		b.WriteString(*src.Community)
	}
	if src.ParentSourceID != nil {
		b.WriteString(*src.ParentSourceID)
	}
	if src.RootSourceID != nil {
		b.WriteString(*src.RootSourceID)
	}
	if src.PublishedAt != nil {
		b.WriteString(src.PublishedAt.UTC().Format(time.RFC3339))
	}
	// Include fixed structural formatting overhead per evidence record (~28 tokens).
	return TokenEstimate(b.String()) + 28
}

// FormatTrendSummary deterministically summarizes a TopicTrendReport with dated
// sampled values, explicit relative_0_100 normalization, and "unknown" for nil values
// (never converting missing/low-volume points to 0).
func FormatTrendSummary(trend *model.TopicTrendReport, maxPoints int) string {
	if trend == nil {
		return "trend data unavailable"
	}
	if maxPoints <= 0 {
		maxPoints = defaultTrendSamplePoints
	}

	norm := trend.Normalization
	if strings.TrimSpace(norm) == "" {
		norm = "relative_0_100"
	}

	var b strings.Builder
	start := trend.RangeStart.UTC().Format("2006-01-02")
	if trend.RangeStart.IsZero() {
		start = "unknown"
	}
	fmt.Fprintf(&b, "Topic Trend keyword=%q geo=%q window=%s..%s normalization=%s status=%s",
		security.SanitizeTerminal(trend.Keyword),
		security.SanitizeTerminal(trend.Geo),
		start,
		trend.RangeEnd.UTC().Format("2006-01-02"),
		norm,
		trend.DataStatus,
	)

	if len(trend.Timeline) == 0 {
		b.WriteString(" timeline=[none]")
	} else {
		sampled := sampleTrendTimeline(trend.Timeline, maxPoints)
		parts := make([]string, 0, len(sampled))
		for _, pt := range sampled {
			val := "unknown"
			if pt.Interest != nil {
				val = fmt.Sprintf("%d", *pt.Interest)
			}
			label := pt.Timestamp.UTC().Format("2006-01-02") + ":" + val
			if pt.Partial != nil && *pt.Partial {
				label += "(partial)"
			}
			parts = append(parts, label)
		}
		fmt.Fprintf(&b, " samples(%d/%d)=[%s]", len(sampled), len(trend.Timeline), strings.Join(parts, ", "))
	}

	if len(trend.RelatedTop) > 0 {
		n := len(trend.RelatedTop)
		if n > 5 {
			n = 5
		}
		top := make([]string, 0, n)
		for i := 0; i < n; i++ {
			q := security.SanitizeTerminal(trend.RelatedTop[i].Query)
			if trend.RelatedTop[i].Value != nil {
				top = append(top, fmt.Sprintf("%s(%d)", q, *trend.RelatedTop[i].Value))
			} else {
				top = append(top, q)
			}
		}
		fmt.Fprintf(&b, " related_top=[%s]", strings.Join(top, ", "))
	}

	if len(trend.RelatedRising) > 0 {
		n := len(trend.RelatedRising)
		if n > 5 {
			n = 5
		}
		rising := make([]string, 0, n)
		for i := 0; i < n; i++ {
			q := security.SanitizeTerminal(trend.RelatedRising[i].Query)
			if trend.RelatedRising[i].Label != "" {
				rising = append(rising, fmt.Sprintf("%s(%s)", q, security.SanitizeTerminal(trend.RelatedRising[i].Label)))
			} else if trend.RelatedRising[i].Value != nil {
				rising = append(rising, fmt.Sprintf("%s(+%d)", q, *trend.RelatedRising[i].Value))
			} else {
				rising = append(rising, q)
			}
		}
		fmt.Fprintf(&b, " related_rising=[%s]", strings.Join(rising, ", "))
	}

	return b.String()
}

func sampleTrendTimeline(points []model.TopicTrendPoint, maxPoints int) []model.TopicTrendPoint {
	if len(points) <= maxPoints {
		out := make([]model.TopicTrendPoint, len(points))
		copy(out, points)
		return out
	}

	// Sort chronologically without mutating input.
	sorted := make([]model.TopicTrendPoint, len(points))
	copy(sorted, points)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Timestamp.Before(sorted[j].Timestamp)
	})

	selected := map[int]bool{
		0:               true,
		len(sorted) - 1: true,
	}

	// Always preserve the peak non-nil observation deterministically.
	peakIdx := -1
	peakVal := -1
	for i, pt := range sorted {
		if pt.Interest != nil && *pt.Interest > peakVal {
			peakVal = *pt.Interest
			peakIdx = i
		}
	}
	if peakIdx >= 0 {
		selected[peakIdx] = true
	}

	// Fill remaining budget evenly across indices.
	if maxPoints > len(selected) {
		step := float64(len(sorted)-1) / float64(maxPoints-1)
		for k := 1; k < maxPoints-1 && len(selected) < maxPoints; k++ {
			idx := int(step*float64(k) + 0.5)
			if idx >= 0 && idx < len(sorted) {
				selected[idx] = true
			}
		}
	}

	indices := make([]int, 0, len(selected))
	for idx := range selected {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	out := make([]model.TopicTrendPoint, 0, len(indices))
	for _, idx := range indices {
		out = append(out, sorted[idx])
	}
	return out
}

// BuildSnapshot normalizes, deduplicates, ranks, links threads, assigns stable
// deterministic IDs (R1../C1../X1../W1../T1..), selects diverse evidence up to
// MaxEvidenceGroups within the conservative input token budget, enumerates
// degraded providers (BR-11), and computes a deterministic SHA-256 SnapshotHash.
func BuildSnapshot(
	req model.SearchRequest,
	sources []model.Source,
	trend *model.TopicTrendReport,
	statuses []model.ProviderStatus,
	now time.Time,
) (model.EvidenceSnapshot, map[string]model.Source, error) {
	snapshot, byID, _, _, _, err := buildSnapshotInternal(req, sources, trend, statuses, now)
	return snapshot, byID, err
}

func buildSnapshotInternal(
	req model.SearchRequest,
	sources []model.Source,
	trend *model.TopicTrendReport,
	statuses []model.ProviderStatus,
	now time.Time,
) (model.EvidenceSnapshot, map[string]model.Source, []model.SourceEdge, NormalizeStats, *model.TopicTrendReport, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	limits := req.Limits
	if limits.MaxEvidenceGroups <= 0 {
		defaults := model.DefaultModeLimits(req.Mode)
		limits.MaxEvidenceGroups = defaults.MaxEvidenceGroups
	}
	if limits.InputTokenBudget <= 0 {
		limits.InputTokenBudget = DefaultInputTokenBudget
	}

	// Separate any trend_report sources provided inline so T1 is never duplicated.
	var nonTrendRaw []model.Source
	var trendInline []model.Source
	for _, s := range sources {
		if s.EvidenceKind == model.EvidenceKindTrendReport {
			trendInline = append(trendInline, s)
		} else {
			nonTrendRaw = append(nonTrendRaw, s)
		}
	}

	normalized, normStats := NormalizeAndDedupe(nonTrendRaw)
	ranked := RankWithinProviders(req.Query, normalized, now)

	// Assign deterministic stable IDs within each prefix bucket.
	var rList, cList, xList, wList []model.Source
	for _, s := range ranked {
		switch s.EvidenceKind {
		case model.EvidenceKindRedditPost:
			rList = append(rList, s)
		case model.EvidenceKindRedditComment:
			cList = append(cList, s)
		case model.EvidenceKindXPost, model.EvidenceKindXReply:
			xList = append(xList, s)
		case model.EvidenceKindSERPSnippet:
			switch s.Provider {
			case model.ProviderReddit:
				rList = append(rList, s)
			case model.ProviderX:
				xList = append(xList, s)
			default:
				wList = append(wList, s)
			}
		default:
			wList = append(wList, s)
		}
	}

	sortBucket := func(list []model.Source) {
		sort.SliceStable(list, func(i, j int) bool {
			return sourceCompare(list[i], list[j])
		})
	}
	sortBucket(rList)
	sortBucket(cList)
	sortBucket(xList)
	sortBucket(wList)

	allAssigned := make([]model.Source, 0, len(ranked)+1)
	assignPrefix := func(prefix string, list []model.Source) {
		for i, s := range list {
			cp := cloneSource(s)
			cp.ID = fmt.Sprintf("%s%d", prefix, i+1)
			allAssigned = append(allAssigned, cp)
		}
	}
	assignPrefix("R", rList)
	assignPrefix("C", cList)
	assignPrefix("X", xList)
	assignPrefix("W", wList)

	// Attach deterministic T1 trend source if trend report or inline trend source is available.
	var trendCopy *model.TopicTrendReport
	var topicTrendSourceID *string
	if trend != nil {
		tc := *trend
		tc.SourceID = "T1"
		if tc.Normalization == "" {
			tc.Normalization = "relative_0_100"
		}
		trendCopy = &tc

		// An adapter failure is status information, not a citable observation.
		if tc.DataStatus == model.TrendDataFailed || (tc.DataStatus == model.TrendDataInsufficient && len(trendInline) == 0) {
			tc.SourceID = ""
		} else {
			trendSrc := buildTrendSource(tc, trendInline, req, now)
			if validatedURL, err := security.ValidateHTTPURL(trendSrc.CanonicalURL); err == nil {
				trendSrc.CanonicalURL = validatedURL
				allAssigned = append(allAssigned, trendSrc)
				id := trendSrc.ID
				topicTrendSourceID = &id
			}
		}
	} else if len(trendInline) > 0 {
		normTrend, _ := NormalizeAndDedupe(trendInline[:1])
		if len(normTrend) > 0 {
			ts := cloneSource(normTrend[0])
			ts.ID = "T1"
			allAssigned = append(allAssigned, ts)
			id := ts.ID
			topicTrendSourceID = &id
		}
	}

	// Resolve parent/root links against stable IDs and build edges for storage.
	linked, edges, missingParents := ResolveThreads(req.SearchID, allAssigned)
	normStats.MissingParents = missingParents

	sourcesByID := make(map[string]model.Source, len(linked))
	for _, s := range linked {
		sourcesByID[s.ID] = s
	}

	// Display-only links must not displace usable evidence from the input budget.
	// Keep their stable IDs and the full list for interactive browsing.
	eligible := make([]model.Source, 0, len(linked))
	for _, src := range linked {
		scope := src.PermissionScope
		if !src.IsDemo && scope.Display && !scope.InferenceLocal && !scope.InferenceGroq {
			continue
		}
		eligible = append(eligible, src)
	}
	selected := SelectDiverseEvidence(eligible, trendCopy, limits.MaxEvidenceGroups)

	// Enforce conservative <= InputTokenBudget (default 8000) including prompt overhead.
	evidenceBudget := limits.InputTokenBudget - reservedPromptOverheadTokens
	if evidenceBudget < 400 {
		evidenceBudget = limits.InputTokenBudget
	}
	selected = trimToTokenBudget(selected, evidenceBudget, topicTrendSourceID)

	// Keep sourcesByID consistent with any trimmed/updated excerpts? Wait: sourcesByID
	// retains full normalized records for browsing/export, while SourcesForModel holds
	// the exact trimmed evidence set sent to the model.
	sourceIDs := make([]string, 0, len(selected))
	for _, s := range selected {
		sourceIDs = append(sourceIDs, s.ID)
	}
	sort.Strings(sourceIDs)

	// Collect honest degraded providers (BR-11).
	degraded := collectDegradedProviders(statuses)

	// Canonical retrieval filters map.
	filters := map[string]any{
		"mode":         string(req.Mode),
		"geo":          req.Geo,
		"locale":       req.Locale,
		"time_range":   string(req.TimeRange),
		"query":        req.Query,
		"max_groups":   limits.MaxEvidenceGroups,
		"token_budget": limits.InputTokenBudget,
	}
	if req.TrendKeyword != nil && *req.TrendKeyword != "" {
		filters["trend_keyword"] = *req.TrendKeyword
	}

	statusCopies := make([]model.ProviderStatus, len(statuses))
	copy(statusCopies, statuses)
	sort.SliceStable(statusCopies, func(i, j int) bool {
		if statusCopies[i].Provider != statusCopies[j].Provider {
			return providerOrder(statusCopies[i].Provider) < providerOrder(statusCopies[j].Provider)
		}
		if statusCopies[i].Stage != statusCopies[j].Stage {
			return statusCopies[i].Stage < statusCopies[j].Stage
		}
		return statusCopies[i].AdapterSlug < statusCopies[j].AdapterSlug
	})

	snapshot := model.EvidenceSnapshot{
		SearchID:           req.SearchID,
		SourceIDs:          sourceIDs,
		SourcesForModel:    selected,
		ProviderStatuses:   statusCopies,
		DegradedProviders:  degraded,
		TopicTrendSourceID: topicTrendSourceID,
		RetrievalFilters:   filters,
		GeneratedAt:        now,
	}
	if snapshot.DegradedProviders == nil {
		snapshot.DegradedProviders = []string{}
	}
	if snapshot.SourceIDs == nil {
		snapshot.SourceIDs = []string{}
	}
	if snapshot.SourcesForModel == nil {
		snapshot.SourcesForModel = []model.Source{}
	}

	hash, err := computeSnapshotHash(snapshot)
	if err != nil {
		return model.EvidenceSnapshot{}, nil, nil, normStats, trendCopy, err
	}
	snapshot.SnapshotHash = hash

	return snapshot, sourcesByID, edges, normStats, trendCopy, nil
}

func buildTrendSource(tc model.TopicTrendReport, inline []model.Source, req model.SearchRequest, now time.Time) model.Source {
	title := fmt.Sprintf("Google Trends: %s (%s)", security.SanitizeTerminal(tc.Keyword), security.SanitizeTerminal(tc.Geo))
	summary := FormatTrendSummary(&tc, defaultTrendSamplePoints)
	urlStr := tc.ReportURL
	linkKind := tc.LinkKind
	if strings.TrimSpace(urlStr) == "" {
		urlStr = fmt.Sprintf("https://trends.google.com/trends/explore?q=%s&geo=%s",
			url.QueryEscape(tc.Keyword), url.QueryEscape(tc.Geo))
		linkKind = model.LinkConstructedTrendsExplore
	}
	if linkKind == "" {
		linkKind = model.LinkConstructedTrendsExplore
	}

	retrieved := tc.RetrievedAt
	if retrieved.IsZero() {
		retrieved = now
	}
	avail := model.AvailabilityBestEffort
	adapterSlug := "trends_local"
	adapterBackend := "trendspyg:explore"
	var version *string
	isDemo := false
	perm := security.DefaultLivePermissionScope()
	if len(inline) > 0 {
		ref := inline[0]
		if ref.AdapterSlug != "" {
			adapterSlug = ref.AdapterSlug
		}
		if ref.AdapterBackend != "" {
			adapterBackend = ref.AdapterBackend
		}
		if ref.AvailabilityClass.Valid() {
			avail = ref.AvailabilityClass
		}
		version = copyStrPtr(ref.AdapterVersion)
		isDemo = ref.IsDemo
		perm = ref.PermissionScope
	}
	rankOne := 1
	score := 1.0
	return model.Source{
		ID:                "T1",
		Provider:          model.ProviderTopicTrends,
		AdapterSlug:       adapterSlug,
		AdapterBackend:    adapterBackend,
		AdapterVersion:    version,
		AvailabilityClass: avail,
		CanonicalURL:      urlStr,
		LinkKind:          linkKind,
		Title:             &title,
		BodyExcerpt:       summary,
		RetrievedAt:       retrieved,
		EvidenceKind:      model.EvidenceKindTrendReport,
		Engagement:        map[string]int{},
		ProviderRank:      &rankOne,
		Rank:              &score,
		EvidenceLabel:     model.EvidenceNormalizedTrend,
		PermissionScope:   perm,
		IsDemo:            isDemo,
	}
}

func trimToTokenBudget(selected []model.Source, budget int, trendID *string) []model.Source {
	if len(selected) == 0 || budget <= 0 {
		return selected
	}

	totalTokens := func(list []model.Source) int {
		sum := 0
		for _, s := range list {
			sum += EstimateSourceTokens(s)
		}
		return sum
	}

	if totalTokens(selected) <= budget {
		return selected
	}

	// Build a working copy.
	working := make([]model.Source, len(selected))
	copy(working, selected)

	// Step 1: Drop lowest-priority non-trend, non-parent sources from the tail first.
	for len(working) > 1 && totalTokens(working) > budget {
		// Identify IDs currently referenced as ParentSourceID by any retained reply.
		essentialParents := make(map[string]bool)
		for _, s := range working {
			if s.ParentSourceID != nil && *s.ParentSourceID != "" {
				essentialParents[*s.ParentSourceID] = true
			}
		}

		dropIdx := -1
		// Prefer dropping the lowest-ranked non-essential source.
		lowestRank := 2.0
		for i := len(working) - 1; i >= 0; i-- {
			s := working[i]
			if trendID != nil && s.ID == *trendID {
				continue
			}
			if essentialParents[s.ID] {
				continue
			}
			r := 0.0
			if s.Rank != nil {
				r = *s.Rank
			}
			if dropIdx == -1 || r < lowestRank {
				dropIdx = i
				lowestRank = r
			}
		}
		if dropIdx == -1 {
			// All remaining items are essential parents or trend; drop last non-trend item.
			for i := len(working) - 1; i >= 0; i-- {
				if trendID != nil && working[i].ID == *trendID {
					continue
				}
				dropIdx = i
				break
			}
		}
		if dropIdx == -1 {
			break
		}
		working = append(working[:dropIdx], working[dropIdx+1:]...)
	}

	// Step 2: If still over budget (e.g. a single huge excerpt), truncate excerpts deterministically.
	if totalTokens(working) > budget {
		const marker = " [truncated]"
		for i := range working {
			if totalTokens(working) <= budget {
				break
			}
			// Do not strip attribution; shrink body excerpt down to a bounded minimum.
			runes := []rune(working[i].BodyExcerpt)
			if len(runes) > 120 {
				working[i].BodyExcerpt = strings.TrimSpace(string(runes[:120])) + marker
			}
		}
	}

	return working
}

func collectDegradedProviders(statuses []model.ProviderStatus) []string {
	seen := make(map[string]bool)
	var out []string
	for _, st := range statuses {
		if !st.State.IsDegraded() {
			continue
		}
		reason := ""
		if st.DegradedReason != nil && strings.TrimSpace(*st.DegradedReason) != "" {
			reason = security.SanitizeTerminal(strings.TrimSpace(*st.DegradedReason))
		} else if st.ErrorCode != nil && strings.TrimSpace(*st.ErrorCode) != "" {
			reason = security.SanitizeTerminal(strings.TrimSpace(*st.ErrorCode))
		}
		entry := fmt.Sprintf("%s: %s", st.Provider, st.State)
		if reason != "" {
			entry += fmt.Sprintf(" (%s)", reason)
		}
		if !seen[entry] {
			seen[entry] = true
			out = append(out, entry)
		}
	}
	sort.Strings(out)
	return out
}

func computeSnapshotHash(snap model.EvidenceSnapshot) (string, error) {
	// Hash deterministic canonical fields (exclude GeneratedAt wall clock so identical
	// inputs produce identical SHA-256 snapshot hashes).
	type canonicalSource struct {
		ID             string         `json:"id"`
		Provider       model.Provider `json:"provider"`
		AdapterSlug    string         `json:"adapter_slug"`
		AdapterBackend string         `json:"adapter_backend"`
		Availability   string         `json:"availability_class"`
		CanonicalURL   string         `json:"canonical_url"`
		Title          *string        `json:"title"`
		BodyExcerpt    string         `json:"body_excerpt"`
		EvidenceKind   string         `json:"evidence_kind"`
		EvidenceLabel  string         `json:"evidence_label"`
		ParentSourceID *string        `json:"parent_source_id"`
		RootSourceID   *string        `json:"root_source_id"`
		LinkKind       model.LinkKind `json:"link_kind"`
		Community      *string        `json:"community"`
		Engagement     map[string]int `json:"engagement"`
		Rank           *float64       `json:"rank"`
	}

	cs := make([]canonicalSource, 0, len(snap.SourcesForModel))
	for _, s := range snap.SourcesForModel {
		cs = append(cs, canonicalSource{
			ID:             s.ID,
			Provider:       s.Provider,
			AdapterSlug:    s.AdapterSlug,
			AdapterBackend: s.AdapterBackend,
			Availability:   string(s.AvailabilityClass),
			CanonicalURL:   s.CanonicalURL,
			Title:          s.Title,
			BodyExcerpt:    s.BodyExcerpt,
			EvidenceKind:   string(s.EvidenceKind),
			EvidenceLabel:  string(s.EvidenceLabel),
			ParentSourceID: s.ParentSourceID,
			RootSourceID:   s.RootSourceID,
			LinkKind:       s.LinkKind,
			Community:      s.Community,
			Engagement:     s.Engagement,
			Rank:           s.Rank,
		})
	}

	// Deterministic sorted filter keys.
	filterKeys := make([]string, 0, len(snap.RetrievalFilters))
	for k := range snap.RetrievalFilters {
		filterKeys = append(filterKeys, k)
	}
	sort.Strings(filterKeys)
	sortedFilters := make([]string, 0, len(filterKeys))
	for _, k := range filterKeys {
		b, _ := json.Marshal(snap.RetrievalFilters[k])
		sortedFilters = append(sortedFilters, k+"="+string(b))
	}

	payload := struct {
		SearchID           string            `json:"search_id"`
		SourceIDs          []string          `json:"source_ids"`
		Sources            []canonicalSource `json:"sources"`
		DegradedProviders  []string          `json:"degraded_providers"`
		TopicTrendSourceID *string           `json:"topic_trend_source_id"`
		Filters            []string          `json:"filters"`
	}{
		SearchID:           snap.SearchID.String(),
		SourceIDs:          snap.SourceIDs,
		Sources:            cs,
		DegradedProviders:  snap.DegradedProviders,
		TopicTrendSourceID: snap.TopicTrendSourceID,
		Filters:            sortedFilters,
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal canonical snapshot for hashing: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
