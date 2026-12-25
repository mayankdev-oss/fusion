package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
)

const (
	// CacheKindTrendingNow stores Trending Now RSS dashboard snapshots (60m TTL).
	CacheKindTrendingNow = "trending_now"
	// CacheKindKeywordTrends stores query-specific Trends Explore reports (60m TTL).
	CacheKindKeywordTrends = "keyword_trends"

	// DefaultTrendingNowTTL is the recommended Trending Now cache TTL (TRD §8).
	DefaultTrendingNowTTL = 60 * time.Minute
	// DefaultKeywordTrendsTTL is the recommended keyword Trends cache TTL (TRD §8).
	DefaultKeywordTrendsTTL = 60 * time.Minute
)

// NormalizeTrendingNowKey builds a deterministic cache key for Trending Now RSS results.
func NormalizeTrendingNowKey(geo, locale string, hours int) string {
	g := strings.ToUpper(strings.TrimSpace(geo))
	l := strings.ToLower(strings.TrimSpace(locale))
	return fmt.Sprintf("geo=%s|locale=%s|hours=%d", g, l, hours)
}

// NormalizeKeywordCacheKey builds a deterministic cache key for keyword Trends Explore reports
// keyed by normalized term, geo, time window, and search type (TRD §8).
func NormalizeKeywordCacheKey(term, geo, window, searchType string) string {
	t := normalizeWhitespaceLower(term)
	g := strings.ToUpper(strings.TrimSpace(geo))
	w := strings.ToLower(strings.TrimSpace(window))
	st := strings.ToLower(strings.TrimSpace(searchType))
	return fmt.Sprintf("term=%s|geo=%s|window=%s|type=%s", t, g, w, st)
}

func normalizeWhitespaceLower(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// PutTrendCache stores a payload in trend_cache if scope.Cache permits caching.
// A non-positive ttl defaults to DefaultTrendCacheTTL (60m); negative ttl returns ErrInvalidTTL.
func (d *DB) PutTrendCache(
	cacheKind, normalizedKey, geo, locale, timeWindow string,
	payload []byte,
	scope model.PermissionScope,
	ttl time.Duration,
	now time.Time,
) error {
	if !scope.Cache {
		return ErrPermissionDenied
	}
	if ttl < 0 {
		return ErrInvalidTTL
	}
	if ttl == 0 {
		ttl = DefaultTrendCacheTTL
	}
	if strings.TrimSpace(cacheKind) == "" {
		return errors.New("storage: cache_kind must not be empty")
	}
	if strings.TrimSpace(normalizedKey) == "" {
		return errors.New("storage: normalized_key must not be empty")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	g := strings.ToUpper(strings.TrimSpace(geo))
	l := strings.ToLower(strings.TrimSpace(locale))
	w := strings.ToLower(strings.TrimSpace(timeWindow))

	_, err := d.sql.Exec(
		`INSERT INTO trend_cache (cache_kind, normalized_key, geo, locale, time_window, payload, fetched_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(cache_kind, normalized_key, geo, locale, time_window) DO UPDATE SET
			payload = excluded.payload,
			fetched_at = excluded.fetched_at,
			expires_at = excluded.expires_at`,
		cacheKind,
		normalizedKey,
		g,
		l,
		w,
		payload,
		formatTime(now),
		formatTime(now.UTC().Add(ttl)),
	)
	if err != nil {
		return fmt.Errorf("storage: put trend_cache (%s, %s): %w", cacheKind, normalizedKey, err)
	}
	return nil
}

// GetTrendCache looks up a trend_cache row and returns its payload, fetchedAt timestamp,
// and whether the entry is stale relative to now.
// When the row is expired:
//   - if allowStale is false, ErrExpired is returned (never silently presenting stale data as fresh).
//   - if allowStale is true, the payload and fetchedAt are returned with isStale = true.
func (d *DB) GetTrendCache(
	cacheKind, normalizedKey, geo, locale, timeWindow string,
	now time.Time,
	allowStale bool,
) (payload []byte, fetchedAt time.Time, isStale bool, err error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	g := strings.ToUpper(strings.TrimSpace(geo))
	l := strings.ToLower(strings.TrimSpace(locale))
	w := strings.ToLower(strings.TrimSpace(timeWindow))

	var fetchedStr, expiresStr string
	scanErr := d.sql.QueryRow(
		`SELECT payload, fetched_at, expires_at
		 FROM trend_cache
		 WHERE cache_kind = ? AND normalized_key = ? AND geo = ? AND locale = ? AND time_window = ?`,
		cacheKind, normalizedKey, g, l, w,
	).Scan(&payload, &fetchedStr, &expiresStr)
	if errors.Is(scanErr, sql.ErrNoRows) {
		return nil, time.Time{}, false, ErrNotFound
	}
	if scanErr != nil {
		return nil, time.Time{}, false, fmt.Errorf("storage: get trend_cache (%s, %s): %w", cacheKind, normalizedKey, scanErr)
	}

	fetchedAt, err = parseTime(fetchedStr)
	if err != nil {
		return nil, time.Time{}, false, fmt.Errorf("storage: parse trend_cache fetched_at %q: %w", fetchedStr, err)
	}
	expiresAt, err := parseTime(expiresStr)
	if err != nil {
		return nil, time.Time{}, false, fmt.Errorf("storage: parse trend_cache expires_at %q: %w", expiresStr, err)
	}

	isStale = !now.UTC().Before(expiresAt)
	if isStale && !allowStale {
		return nil, time.Time{}, true, ErrExpired
	}
	return payload, fetchedAt, isStale, nil
}

// PutTrendingNow caches Trending Now RSS items with a 60-minute TTL if scope.Cache allows it.
func (d *DB) PutTrendingNow(
	geo, locale string,
	hours int,
	items []model.TrendingNowItem,
	scope model.PermissionScope,
	now time.Time,
) error {
	payload, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("storage: marshal trending now items: %w", err)
	}
	window := fmt.Sprintf("%dh", hours)
	key := NormalizeTrendingNowKey(geo, locale, hours)
	return d.PutTrendCache(CacheKindTrendingNow, key, geo, locale, window, payload, scope, DefaultTrendingNowTTL, now)
}

// GetTrendingNow reads cached Trending Now items with explicit fetchedAt and isStale flags.
func (d *DB) GetTrendingNow(
	geo, locale string,
	hours int,
	now time.Time,
	allowStale bool,
) ([]model.TrendingNowItem, time.Time, bool, error) {
	window := fmt.Sprintf("%dh", hours)
	key := NormalizeTrendingNowKey(geo, locale, hours)
	payload, fetchedAt, isStale, err := d.GetTrendCache(CacheKindTrendingNow, key, geo, locale, window, now, allowStale)
	if err != nil {
		return nil, time.Time{}, isStale, err
	}
	var items []model.TrendingNowItem
	if err := json.Unmarshal(payload, &items); err != nil {
		return nil, time.Time{}, isStale, fmt.Errorf("storage: unmarshal trending now items: %w", err)
	}
	return items, fetchedAt, isStale, nil
}

// PutKeywordTrend caches a keyword Trends Explore report with a 60-minute TTL if scope.Cache allows it.
func (d *DB) PutKeywordTrend(
	term, geo, locale, window, searchType string,
	report model.TopicTrendReport,
	scope model.PermissionScope,
	now time.Time,
) error {
	payload, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("storage: marshal keyword trend report: %w", err)
	}
	key := NormalizeKeywordCacheKey(term, geo, window, searchType)
	return d.PutTrendCache(CacheKindKeywordTrends, key, geo, locale, window, payload, scope, DefaultKeywordTrendsTTL, now)
}

// GetKeywordTrend reads a cached keyword Trends Explore report with explicit fetchedAt and isStale flags.
func (d *DB) GetKeywordTrend(
	term, geo, locale, window, searchType string,
	now time.Time,
	allowStale bool,
) (model.TopicTrendReport, time.Time, bool, error) {
	key := NormalizeKeywordCacheKey(term, geo, window, searchType)
	payload, fetchedAt, isStale, err := d.GetTrendCache(CacheKindKeywordTrends, key, geo, locale, window, now, allowStale)
	if err != nil {
		return model.TopicTrendReport{}, time.Time{}, isStale, err
	}
	var report model.TopicTrendReport
	if err := json.Unmarshal(payload, &report); err != nil {
		return model.TopicTrendReport{}, time.Time{}, isStale, fmt.Errorf("storage: unmarshal keyword trend report: %w", err)
	}
	return report, fetchedAt, isStale, nil
}
