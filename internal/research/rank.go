package research

import (
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/mayankdev-oss/fusion/internal/model"
)

const (
	// TRD §6 ranking component weights. Missing components are omitted and renormalized.
	WeightLexical      = 0.60
	WeightRecency      = 0.20
	WeightProviderRank = 0.15
	WeightEngagement   = 0.05

	// Default caps for diverse evidence selection per thread/community on the first pass.
	defaultMaxPerThread    = 2
	defaultMaxPerCommunity = 3
)

// ScoreComponents captures each component and the total weight used after renormalization.
type ScoreComponents struct {
	HasLexical      bool
	Lexical         float64
	HasRecency      bool
	Recency         float64
	HasProviderRank bool
	ProviderRank    float64
	HasEngagement   bool
	Engagement      float64
	TotalWeight     float64
}

// TokenizeQuery extracts lowercased unique meaningful tokens for lexical scoring.
func TokenizeQuery(query string) []string {
	var b strings.Builder
	for _, r := range strings.ToLower(query) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '+' {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	raw := strings.Fields(b.String())
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		if seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

// ScoreSource computes the exact TRD §6 score within a provider:
//
//	0.60 lexical + 0.20 recency + 0.15 provider_rank + 0.05 capped_engagement
//
// Any missing component is omitted and the remaining weights are renormalized to sum to 1.0.
func ScoreSource(queryTokens []string, src model.Source, maxProviderRank int, now time.Time) (float64, ScoreComponents) {
	var c ScoreComponents
	var weighted float64

	if len(queryTokens) > 0 {
		var text strings.Builder
		if src.Title != nil {
			text.WriteString(*src.Title)
			text.WriteByte(' ')
		}
		text.WriteString(src.BodyExcerpt)
		docTokens := makeTokenSet(text.String())

		hits := 0
		for _, qt := range queryTokens {
			if docTokens[qt] {
				hits++
			}
		}
		c.HasLexical = true
		c.Lexical = float64(hits) / float64(len(queryTokens))
		weighted += WeightLexical * c.Lexical
		c.TotalWeight += WeightLexical
	}

	if src.PublishedAt != nil && !src.PublishedAt.IsZero() {
		ageDays := now.Sub(*src.PublishedAt).Hours() / 24.0
		if ageDays < 0 {
			ageDays = 0
		}
		rec := 1.0 / (1.0 + ageDays/30.0)
		c.HasRecency = true
		c.Recency = clamp01(rec)
		weighted += WeightRecency * c.Recency
		c.TotalWeight += WeightRecency
	}

	if src.ProviderRank != nil && *src.ProviderRank > 0 {
		maxR := maxProviderRank
		if maxR < *src.ProviderRank {
			maxR = *src.ProviderRank
		}
		pr := 1.0
		if maxR > 1 {
			pr = float64(maxR-*src.ProviderRank+1) / float64(maxR)
		}
		c.HasProviderRank = true
		c.ProviderRank = clamp01(pr)
		weighted += WeightProviderRank * c.ProviderRank
		c.TotalWeight += WeightProviderRank
	}

	if len(src.Engagement) > 0 {
		var total int64
		hasPositiveOrZero := false
		for _, v := range src.Engagement {
			hasPositiveOrZero = true
			if v > 0 {
				total += int64(v)
			}
		}
		if hasPositiveOrZero {
			eng := math.Log1p(float64(total)) / math.Log1p(500.0)
			c.HasEngagement = true
			c.Engagement = clamp01(eng)
			weighted += WeightEngagement * c.Engagement
			c.TotalWeight += WeightEngagement
		}
	}

	if c.TotalWeight == 0 {
		return 0, c
	}
	return clamp01(weighted / c.TotalWeight), c
}

// RankWithinProviders computes and assigns Rank on every source using the TRD §6
// formula within each provider group, returning a deterministically sorted slice.
func RankWithinProviders(query string, sources []model.Source, now time.Time) []model.Source {
	if len(sources) == 0 {
		return nil
	}
	tokens := TokenizeQuery(query)
	out := make([]model.Source, len(sources))
	maxRankByProvider := make(map[model.Provider]int)

	for i, src := range sources {
		cp := cloneSource(src)
		out[i] = cp
		if cp.ProviderRank != nil && *cp.ProviderRank > maxRankByProvider[cp.Provider] {
			maxRankByProvider[cp.Provider] = *cp.ProviderRank
		}
	}

	for i := range out {
		score, _ := ScoreSource(tokens, out[i], maxRankByProvider[out[i].Provider], now)
		s := round6(score)
		out[i].Rank = &s
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return providerOrder(out[i].Provider) < providerOrder(out[j].Provider)
		}
		return sourceCompare(out[i], out[j])
	})

	return out
}

// SelectDiverseEvidence chooses up to maxGroups diverse items across platforms:
//   - reserves 1 slot for a non-failed TopicTrendReport source if present;
//   - interleaves providers round-robin in rank order;
//   - caps per-thread and per-community dominance on the first pass;
//   - pulls in parent context for selected replies when available and within budget.
func SelectDiverseEvidence(sources []model.Source, trend *model.TopicTrendReport, maxGroups int) []model.Source {
	if maxGroups <= 0 || len(sources) == 0 {
		return nil
	}

	byID := make(map[string]model.Source, len(sources))
	for _, s := range sources {
		if s.ID != "" {
			byID[s.ID] = s
		}
	}

	selected := make([]model.Source, 0, maxGroups)
	selectedIDs := make(map[string]bool, maxGroups)
	selectedIdx := make(map[int]bool, maxGroups)
	threadCounts := make(map[string]int)
	communityCounts := make(map[string]int)

	addSource := func(idx int, s model.Source) {
		if selectedIdx[idx] || (s.ID != "" && selectedIDs[s.ID]) {
			return
		}
		selected = append(selected, s)
		selectedIdx[idx] = true
		if s.ID != "" {
			selectedIDs[s.ID] = true
		}
		if tk := threadGroupKey(s); tk != "" {
			threadCounts[tk]++
		}
		if ck := communityGroupKey(s); ck != "" {
			communityCounts[ck]++
		}
	}

	// Reserve room for relevant non-failed Topic Trend report first.
	trendReserved := trend != nil && trend.DataStatus != model.TrendDataFailed
	if trendReserved {
		for i, s := range sources {
			if s.EvidenceKind == model.EvidenceKindTrendReport {
				addSource(i, s)
				break
			}
		}
	}

	// Group non-trend candidates by provider preserving rank order.
	type indexedSource struct {
		idx int
		src model.Source
	}
	buckets := make(map[model.Provider][]indexedSource)
	var providerList []model.Provider
	for _, p := range []model.Provider{model.ProviderGoogle, model.ProviderReddit, model.ProviderX, model.ProviderTopicTrends} {
		providerList = append(providerList, p)
	}
	for i, s := range sources {
		if selectedIdx[i] || s.EvidenceKind == model.EvidenceKindTrendReport {
			continue
		}
		buckets[s.Provider] = append(buckets[s.Provider], indexedSource{idx: i, src: s})
	}
	for _, p := range providerList {
		b := buckets[p]
		sort.SliceStable(b, func(i, j int) bool {
			return sourceCompare(b[i].src, b[j].src)
		})
		buckets[p] = b
	}

	// Helper to ensure parent context is included when a reply is selected.
	tryAddWithParent := func(item indexedSource) bool {
		if len(selected) >= maxGroups {
			return false
		}
		if item.src.ParentSourceID != nil && *item.src.ParentSourceID != "" && !selectedIDs[*item.src.ParentSourceID] {
			if parent, ok := byID[*item.src.ParentSourceID]; ok {
				if len(selected)+2 <= maxGroups {
					for pIdx, cand := range sources {
						if cand.ID == parent.ID {
							addSource(pIdx, cand)
							break
						}
					}
				}
			}
		}
		if len(selected) >= maxGroups {
			return false
		}
		addSource(item.idx, item.src)
		return true
	}

	// Pass 1: round-robin across providers respecting thread and community caps.
	runPass := func(enforceCaps bool) {
		cursors := make(map[model.Provider]int, len(providerList))
		for len(selected) < maxGroups {
			progressed := false
			for _, p := range providerList {
				if len(selected) >= maxGroups {
					break
				}
				b := buckets[p]
				cur := cursors[p]
				for cur < len(b) {
					cand := b[cur]
					cur++
					if selectedIdx[cand.idx] || (cand.src.ID != "" && selectedIDs[cand.src.ID]) {
						continue
					}
					if enforceCaps {
						if tk := threadGroupKey(cand.src); tk != "" && threadCounts[tk] >= defaultMaxPerThread {
							continue
						}
						if ck := communityGroupKey(cand.src); ck != "" && communityCounts[ck] >= defaultMaxPerCommunity {
							continue
						}
					}
					if tryAddWithParent(cand) {
						progressed = true
						break
					}
				}
				cursors[p] = cur
			}
			if !progressed {
				break
			}
		}
	}

	runPass(true)
	if len(selected) < maxGroups {
		runPass(false)
	}

	return selected
}

func makeTokenSet(text string) map[string]bool {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '+' {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	fields := strings.Fields(b.String())
	set := make(map[string]bool, len(fields))
	for _, f := range fields {
		set[f] = true
	}
	return set
}

func sourceCompare(a, b model.Source) bool {
	ra, rb := 0.0, 0.0
	if a.Rank != nil {
		ra = *a.Rank
	}
	if b.Rank != nil {
		rb = *b.Rank
	}
	if ra != rb {
		return ra > rb
	}
	pa, pb := 1<<30, 1<<30
	if a.ProviderRank != nil && *a.ProviderRank > 0 {
		pa = *a.ProviderRank
	}
	if b.ProviderRank != nil && *b.ProviderRank > 0 {
		pb = *b.ProviderRank
	}
	if pa != pb {
		return pa < pb
	}
	if a.CanonicalURL != b.CanonicalURL {
		return a.CanonicalURL < b.CanonicalURL
	}
	ia, ib := "", ""
	if a.ProviderItemID != nil {
		ia = *a.ProviderItemID
	}
	if b.ProviderItemID != nil {
		ib = *b.ProviderItemID
	}
	if ia != ib {
		return ia < ib
	}
	ta, tb := "", ""
	if a.Title != nil {
		ta = *a.Title
	}
	if b.Title != nil {
		tb = *b.Title
	}
	if ta != tb {
		return ta < tb
	}
	return a.ID < b.ID
}

func providerOrder(p model.Provider) int {
	switch p {
	case model.ProviderReddit:
		return 0
	case model.ProviderX:
		return 1
	case model.ProviderGoogle:
		return 2
	case model.ProviderTopicTrends:
		return 3
	default:
		return 9
	}
}

func threadGroupKey(s model.Source) string {
	if s.RootSourceID != nil && *s.RootSourceID != "" {
		return string(s.Provider) + ":root:" + *s.RootSourceID
	}
	if s.RootProviderID != nil && *s.RootProviderID != "" {
		return string(s.Provider) + ":proot:" + *s.RootProviderID
	}
	if s.ParentSourceID != nil && *s.ParentSourceID != "" {
		return string(s.Provider) + ":parent:" + *s.ParentSourceID
	}
	return ""
}

func communityGroupKey(s model.Source) string {
	if s.Community == nil || strings.TrimSpace(*s.Community) == "" {
		return ""
	}
	return string(s.Provider) + ":comm:" + strings.ToLower(strings.TrimSpace(*s.Community))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func round6(v float64) float64 {
	return math.Round(v*1_000_000) / 1_000_000
}
