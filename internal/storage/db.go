// Package storage provides pure-Go SQLite persistence, permission-aware caching,
// exact MicroUSD budget accounting, and adapter health/circuit-breaker state
// for fusion.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/mayankdev-oss/fusion/internal/model"
)

const (
	// DefaultSourceTTL is the default retention TTL for cached source rows (TRD §8).
	DefaultSourceTTL = 30 * time.Minute
	// DefaultReportTTL is the default retention TTL for cached synthesized reports.
	DefaultReportTTL = 30 * time.Minute
	// DefaultTrendCacheTTL is the default retention TTL for Trending Now and keyword Trends (TRD §8).
	DefaultTrendCacheTTL = 60 * time.Minute

	// timeLayout is fixed-width UTC ISO 8601 so lexicographical SQLite ordering matches chronological order.
	timeLayout = "2006-01-02T15:04:05.000000000Z"

	schemaVersion = 1
)

var (
	// ErrNotFound indicates the requested record does not exist.
	ErrNotFound = errors.New("storage: record not found")
	// ErrExpired indicates a matching record exists but its TTL has expired.
	ErrExpired = errors.New("storage: record expired")
	// ErrPermissionDenied indicates the provided permission scope forbids caching/persistence.
	ErrPermissionDenied = errors.New("storage: permission scope forbids caching")
	// ErrBudgetExceeded indicates a billable reservation would exceed the daily soft limit.
	ErrBudgetExceeded = errors.New("storage: daily soft budget limit exceeded")
	// ErrInvalidBudgetAmount indicates a negative or invalid budget amount.
	ErrInvalidBudgetAmount = errors.New("storage: invalid budget amount")
	// ErrInvalidTTL indicates a negative TTL duration.
	ErrInvalidTTL = errors.New("storage: TTL must not be negative")
)

// PurgeResult summarizes rows deleted by PurgeExpired.
type PurgeResult struct {
	SourcesDeleted    int64
	ReportsDeleted    int64
	TrendCacheDeleted int64
}

// DB wraps a single-writer pure-Go SQLite connection with fusion v0.3 schema migrations.
type DB struct {
	sql      *sql.DB
	path     string
	isMemory bool
}

// Open opens or creates the SQLite database at path, applies WAL/busy_timeout/foreign_keys
// PRAGMAs, and runs transactional schema migrations for all 9 TRD §8 tables.
// Pass ":memory:" for an isolated in-memory database suitable for tests.
func Open(path string) (*DB, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("storage: database path must not be empty")
	}

	isMemory := trimmed == ":memory:" || strings.HasPrefix(trimmed, "file::memory:")
	if !isMemory {
		dir := filepath.Dir(trimmed)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, fmt.Errorf("storage: create parent dir %q: %w", dir, err)
			}
		}
	}

	sqlDB, err := sql.Open("sqlite", trimmed)
	if err != nil {
		return nil, fmt.Errorf("storage: open sqlite %q: %w", trimmed, err)
	}

	// Single connection serializes writes cleanly and keeps :memory: databases alive.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	d := &DB{
		sql:      sqlDB,
		path:     trimmed,
		isMemory: isMemory,
	}

	if err := d.configurePragmas(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	if err := d.migrate(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return d, nil
}

// Close closes the underlying SQLite connection.
func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

// Path returns the configured database path.
func (d *DB) Path() string {
	return d.path
}

func (d *DB) configurePragmas(ctx context.Context) error {
	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	}
	if !d.isMemory {
		pragmas = append(pragmas,
			"PRAGMA journal_mode = WAL;",
			"PRAGMA synchronous = NORMAL;",
		)
	}
	for _, stmt := range pragmas {
		if _, err := d.sql.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("storage: execute %q: %w", stmt, err)
		}
	}
	return nil
}

func (d *DB) migrate(ctx context.Context) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin migration tx: %w", err)
	}
	defer rollbackQuietly(tx)

	var current int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version;").Scan(&current); err != nil {
		return fmt.Errorf("storage: read schema version: %w", err)
	}

	if current < schemaVersion {
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS searches (
				id TEXT PRIMARY KEY,
				query TEXT NOT NULL,
				filters_json TEXT NOT NULL,
				created_at TEXT NOT NULL,
				status TEXT NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS sources (
				search_id TEXT NOT NULL,
				source_id TEXT NOT NULL,
				canonical_url TEXT NOT NULL,
				metadata_json TEXT NOT NULL,
				excerpt TEXT,
				expires_at TEXT NOT NULL,
				scope_json TEXT NOT NULL,
				PRIMARY KEY (search_id, source_id),
				FOREIGN KEY (search_id) REFERENCES searches(id) ON DELETE CASCADE
			);`,
			`CREATE TABLE IF NOT EXISTS reports (
				search_id TEXT NOT NULL,
				snapshot_hash TEXT NOT NULL,
				report_json TEXT NOT NULL,
				created_at TEXT NOT NULL,
				expires_at TEXT NOT NULL,
				scope_json TEXT NOT NULL,
				PRIMARY KEY (search_id, snapshot_hash),
				FOREIGN KEY (search_id) REFERENCES searches(id) ON DELETE CASCADE
			);`,
			`CREATE TABLE IF NOT EXISTS trend_cache (
				cache_kind TEXT NOT NULL,
				normalized_key TEXT NOT NULL,
				geo TEXT NOT NULL,
				locale TEXT NOT NULL,
				time_window TEXT NOT NULL,
				payload BLOB NOT NULL,
				fetched_at TEXT NOT NULL,
				expires_at TEXT NOT NULL,
				PRIMARY KEY (cache_kind, normalized_key, geo, locale, time_window)
			);`,
			`CREATE TABLE IF NOT EXISTS source_edges (
				search_id TEXT NOT NULL,
				child_source_id TEXT NOT NULL,
				parent_source_id TEXT,
				root_source_id TEXT,
				relation TEXT NOT NULL,
				PRIMARY KEY (search_id, child_source_id, relation),
				FOREIGN KEY (search_id) REFERENCES searches(id) ON DELETE CASCADE
			);`,
			`CREATE TABLE IF NOT EXISTS spend_ledger (
				reservation_id TEXT PRIMARY KEY,
				day TEXT NOT NULL,
				provider TEXT NOT NULL,
				estimate_micro_usd INTEGER NOT NULL,
				actual_micro_usd INTEGER,
				status TEXT NOT NULL,
				created_at TEXT NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS adapter_health (
				adapter_slug TEXT NOT NULL,
				backend TEXT NOT NULL,
				last_success_at TEXT,
				last_failure_at TEXT,
				consecutive_failures INTEGER NOT NULL DEFAULT 0,
				circuit_state TEXT NOT NULL DEFAULT 'closed',
				cooldown_until TEXT,
				last_error_code TEXT,
				PRIMARY KEY (adapter_slug, backend)
			);`,
			`CREATE TABLE IF NOT EXISTS adapter_manifest (
				adapter_slug TEXT PRIMARY KEY,
				version TEXT NOT NULL,
				availability_class TEXT NOT NULL,
				permissions_json TEXT NOT NULL,
				smoke_test_at TEXT,
				notes TEXT NOT NULL DEFAULT ''
			);`,
			`CREATE TABLE IF NOT EXISTS smoke_test_runs (
				id TEXT PRIMARY KEY,
				adapter_slug TEXT NOT NULL,
				backend TEXT NOT NULL,
				started_at TEXT NOT NULL,
				result TEXT NOT NULL,
				detail TEXT NOT NULL DEFAULT ''
			);`,
			`CREATE INDEX IF NOT EXISTS idx_searches_created_at ON searches(created_at DESC);`,
			`CREATE INDEX IF NOT EXISTS idx_sources_expires_at ON sources(expires_at);`,
			`CREATE INDEX IF NOT EXISTS idx_reports_expires_at ON reports(expires_at);`,
			`CREATE INDEX IF NOT EXISTS idx_trend_cache_expires_at ON trend_cache(expires_at);`,
			`CREATE INDEX IF NOT EXISTS idx_spend_ledger_day_provider ON spend_ledger(day, provider);`,
			`CREATE INDEX IF NOT EXISTS idx_smoke_test_runs_slug_started ON smoke_test_runs(adapter_slug, started_at DESC);`,
			fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion),
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("storage: migration statement failed: %w", err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit migration tx: %w", err)
	}
	return nil
}

// SaveSearch inserts or updates a search record in searches.
func (d *DB) SaveSearch(rec model.SearchRecord) error {
	if rec.ID == uuid.Nil {
		return errors.New("storage: search ID must not be nil")
	}
	filters := rec.FiltersJSON
	if strings.TrimSpace(filters) == "" {
		filters = "{}"
	}
	created := rec.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	status := strings.TrimSpace(rec.Status)
	if status == "" {
		status = "pending"
	}

	_, err := d.sql.Exec(
		`INSERT INTO searches (id, query, filters_json, created_at, status)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
			query = excluded.query,
			filters_json = excluded.filters_json,
			created_at = excluded.created_at,
			status = excluded.status`,
		rec.ID.String(),
		rec.Query,
		filters,
		formatTime(created),
		status,
	)
	if err != nil {
		return fmt.Errorf("storage: save search %s: %w", rec.ID, err)
	}
	return nil
}

// GetSearch retrieves a single search record by ID.
func (d *DB) GetSearch(id uuid.UUID) (model.SearchRecord, error) {
	var rec model.SearchRecord
	var idStr, createdStr string
	err := d.sql.QueryRow(
		`SELECT id, query, filters_json, created_at, status FROM searches WHERE id = ?`,
		id.String(),
	).Scan(&idStr, &rec.Query, &rec.FiltersJSON, &createdStr, &rec.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return model.SearchRecord{}, ErrNotFound
	}
	if err != nil {
		return model.SearchRecord{}, fmt.Errorf("storage: get search %s: %w", id, err)
	}
	parsedID, err := uuid.Parse(idStr)
	if err != nil {
		return model.SearchRecord{}, fmt.Errorf("storage: parse search id %q: %w", idStr, err)
	}
	parsedTime, err := parseTime(createdStr)
	if err != nil {
		return model.SearchRecord{}, fmt.Errorf("storage: parse search created_at %q: %w", createdStr, err)
	}
	rec.ID = parsedID
	rec.CreatedAt = parsedTime
	return rec, nil
}

// ListSearches returns the most recent search records ordered newest first.
// A non-positive limit defaults to 50.
func (d *DB) ListSearches(limit int) ([]model.SearchRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.sql.Query(
		`SELECT id, query, filters_json, created_at, status
		 FROM searches
		 ORDER BY created_at DESC, id DESC
		 LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list searches: %w", err)
	}
	defer rows.Close()

	var out []model.SearchRecord
	for rows.Next() {
		var rec model.SearchRecord
		var idStr, createdStr string
		if err := rows.Scan(&idStr, &rec.Query, &rec.FiltersJSON, &createdStr, &rec.Status); err != nil {
			return nil, fmt.Errorf("storage: scan search row: %w", err)
		}
		parsedID, err := uuid.Parse(idStr)
		if err != nil {
			return nil, fmt.Errorf("storage: parse search id %q: %w", idStr, err)
		}
		parsedTime, err := parseTime(createdStr)
		if err != nil {
			return nil, fmt.Errorf("storage: parse search created_at %q: %w", createdStr, err)
		}
		rec.ID = parsedID
		rec.CreatedAt = parsedTime
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate searches: %w", err)
	}
	return out, nil
}

// SaveSources transactionally persists cache-authorized sources with TTL expiry.
// Sources whose PermissionScope.Cache is false (and IsDemo is false) are skipped so
// restricted content is never persisted (TRD §8). Returns the count of saved rows.
func (d *DB) SaveSources(searchID uuid.UUID, sources []model.Source, ttl time.Duration, now time.Time) (int, error) {
	if ttl < 0 {
		return 0, ErrInvalidTTL
	}
	if ttl == 0 {
		ttl = DefaultSourceTTL
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	expiresAt := formatTime(now.UTC().Add(ttl))

	tx, err := d.sql.BeginTx(context.Background(), nil)
	if err != nil {
		return 0, fmt.Errorf("storage: begin save sources tx: %w", err)
	}
	defer rollbackQuietly(tx)

	stmt, err := tx.Prepare(
		`INSERT INTO sources (search_id, source_id, canonical_url, metadata_json, excerpt, expires_at, scope_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(search_id, source_id) DO UPDATE SET
			canonical_url = excluded.canonical_url,
			metadata_json = excluded.metadata_json,
			excerpt = excluded.excerpt,
			expires_at = excluded.expires_at,
			scope_json = excluded.scope_json`,
	)
	if err != nil {
		return 0, fmt.Errorf("storage: prepare save sources: %w", err)
	}
	defer stmt.Close()

	saved := 0
	for _, src := range sources {
		if !src.IsDemo && !src.PermissionScope.Cache {
			continue
		}
		metaCopy := src
		metaCopy.BodyExcerpt = ""
		metaJSON, err := json.Marshal(metaCopy)
		if err != nil {
			return 0, fmt.Errorf("storage: marshal source %q metadata: %w", src.ID, err)
		}
		scopeJSON, err := json.Marshal(src.PermissionScope)
		if err != nil {
			return 0, fmt.Errorf("storage: marshal source %q scope: %w", src.ID, err)
		}
		var excerpt sql.NullString
		if src.BodyExcerpt != "" {
			excerpt = sql.NullString{String: src.BodyExcerpt, Valid: true}
		}
		if _, err := stmt.Exec(
			searchID.String(),
			src.ID,
			src.CanonicalURL,
			string(metaJSON),
			excerpt,
			expiresAt,
			string(scopeJSON),
		); err != nil {
			return 0, fmt.Errorf("storage: save source %q: %w", src.ID, err)
		}
		saved++
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("storage: commit save sources tx: %w", err)
	}
	return saved, nil
}

// GetSources returns all non-expired sources persisted for searchID at time now.
func (d *DB) GetSources(searchID uuid.UUID, now time.Time) ([]model.Source, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rows, err := d.sql.Query(
		`SELECT metadata_json, excerpt, scope_json
		 FROM sources
		 WHERE search_id = ? AND expires_at > ?
		 ORDER BY source_id ASC`,
		searchID.String(),
		formatTime(now),
	)
	if err != nil {
		return nil, fmt.Errorf("storage: get sources for %s: %w", searchID, err)
	}
	defer rows.Close()

	var out []model.Source
	for rows.Next() {
		var metaJSON, scopeJSON string
		var excerpt sql.NullString
		if err := rows.Scan(&metaJSON, &excerpt, &scopeJSON); err != nil {
			return nil, fmt.Errorf("storage: scan source row: %w", err)
		}
		var src model.Source
		if err := json.Unmarshal([]byte(metaJSON), &src); err != nil {
			return nil, fmt.Errorf("storage: unmarshal source metadata: %w", err)
		}
		var scope model.PermissionScope
		if err := json.Unmarshal([]byte(scopeJSON), &scope); err != nil {
			return nil, fmt.Errorf("storage: unmarshal source scope: %w", err)
		}
		src.PermissionScope = scope
		if excerpt.Valid {
			src.BodyExcerpt = excerpt.String
		}
		out = append(out, src)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate sources: %w", err)
	}
	return out, nil
}

// SaveSourceEdges transactionally persists parent/root relationship edges for searchID.
func (d *DB) SaveSourceEdges(searchID uuid.UUID, edges []model.SourceEdge) error {
	if len(edges) == 0 {
		return nil
	}
	tx, err := d.sql.BeginTx(context.Background(), nil)
	if err != nil {
		return fmt.Errorf("storage: begin save source edges tx: %w", err)
	}
	defer rollbackQuietly(tx)

	stmt, err := tx.Prepare(
		`INSERT INTO source_edges (search_id, child_source_id, parent_source_id, root_source_id, relation)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(search_id, child_source_id, relation) DO UPDATE SET
			parent_source_id = excluded.parent_source_id,
			root_source_id = excluded.root_source_id`,
	)
	if err != nil {
		return fmt.Errorf("storage: prepare save source edges: %w", err)
	}
	defer stmt.Close()

	for _, e := range edges {
		var parentID, rootID sql.NullString
		if e.ParentSourceID != nil && *e.ParentSourceID != "" {
			parentID = sql.NullString{String: *e.ParentSourceID, Valid: true}
		}
		if e.RootSourceID != nil && *e.RootSourceID != "" {
			rootID = sql.NullString{String: *e.RootSourceID, Valid: true}
		}
		if _, err := stmt.Exec(searchID.String(), e.ChildSourceID, parentID, rootID, e.Relation); err != nil {
			return fmt.Errorf("storage: save source edge %q: %w", e.ChildSourceID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit save source edges tx: %w", err)
	}
	return nil
}

// GetSourceEdges retrieves persisted parent/root relationship edges for searchID.
func (d *DB) GetSourceEdges(searchID uuid.UUID) ([]model.SourceEdge, error) {
	rows, err := d.sql.Query(
		`SELECT child_source_id, parent_source_id, root_source_id, relation
		 FROM source_edges
		 WHERE search_id = ?
		 ORDER BY child_source_id ASC, relation ASC`,
		searchID.String(),
	)
	if err != nil {
		return nil, fmt.Errorf("storage: get source edges for %s: %w", searchID, err)
	}
	defer rows.Close()

	var out []model.SourceEdge
	for rows.Next() {
		var e model.SourceEdge
		var parentID, rootID sql.NullString
		if err := rows.Scan(&e.ChildSourceID, &parentID, &rootID, &e.Relation); err != nil {
			return nil, fmt.Errorf("storage: scan source edge: %w", err)
		}
		e.SearchID = searchID
		if parentID.Valid {
			v := parentID.String
			e.ParentSourceID = &v
		}
		if rootID.Valid {
			v := rootID.String
			e.RootSourceID = &v
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate source edges: %w", err)
	}
	return out, nil
}

// SaveReport persists a synthesized report if derived-output retention is permitted by scope.Cache.
// Returns ErrPermissionDenied when scope.Cache is false.
func (d *DB) SaveReport(searchID uuid.UUID, snapshotHash string, report model.Report, scope model.PermissionScope, ttl time.Duration, now time.Time) error {
	if !scope.Cache {
		return ErrPermissionDenied
	}
	if ttl < 0 {
		return ErrInvalidTTL
	}
	if ttl == 0 {
		ttl = DefaultReportTTL
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.TrimSpace(snapshotHash) == "" {
		return errors.New("storage: snapshot hash must not be empty")
	}

	reportJSON, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("storage: marshal report: %w", err)
	}
	scopeJSON, err := json.Marshal(scope)
	if err != nil {
		return fmt.Errorf("storage: marshal report scope: %w", err)
	}

	_, err = d.sql.Exec(
		`INSERT INTO reports (search_id, snapshot_hash, report_json, created_at, expires_at, scope_json)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(search_id, snapshot_hash) DO UPDATE SET
			report_json = excluded.report_json,
			created_at = excluded.created_at,
			expires_at = excluded.expires_at,
			scope_json = excluded.scope_json`,
		searchID.String(),
		snapshotHash,
		string(reportJSON),
		formatTime(now),
		formatTime(now.UTC().Add(ttl)),
		string(scopeJSON),
	)
	if err != nil {
		return fmt.Errorf("storage: save report for %s: %w", searchID, err)
	}
	return nil
}

// GetReport returns the most recent report and snapshot hash for searchID.
// If the latest report exists but has expired at time now, ErrExpired is returned.
func (d *DB) GetReport(searchID uuid.UUID, now time.Time) (model.Report, string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var snapshotHash, reportJSON, expiresStr string
	err := d.sql.QueryRow(
		`SELECT snapshot_hash, report_json, expires_at
		 FROM reports
		 WHERE search_id = ?
		 ORDER BY created_at DESC, snapshot_hash DESC
		 LIMIT 1`,
		searchID.String(),
	).Scan(&snapshotHash, &reportJSON, &expiresStr)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Report{}, "", ErrNotFound
	}
	if err != nil {
		return model.Report{}, "", fmt.Errorf("storage: get report for %s: %w", searchID, err)
	}
	expiresAt, err := parseTime(expiresStr)
	if err != nil {
		return model.Report{}, "", fmt.Errorf("storage: parse report expires_at %q: %w", expiresStr, err)
	}
	if !now.UTC().Before(expiresAt) {
		return model.Report{}, "", ErrExpired
	}
	var report model.Report
	if err := json.Unmarshal([]byte(reportJSON), &report); err != nil {
		return model.Report{}, "", fmt.Errorf("storage: unmarshal report: %w", err)
	}
	return report, snapshotHash, nil
}

// PurgeExpired deletes all rows with expires_at <= now from sources, reports, and trend_cache.
func (d *DB) PurgeExpired(now time.Time) (PurgeResult, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cutoff := formatTime(now)

	tx, err := d.sql.BeginTx(context.Background(), nil)
	if err != nil {
		return PurgeResult{}, fmt.Errorf("storage: begin purge tx: %w", err)
	}
	defer rollbackQuietly(tx)

	var res PurgeResult
	if r, err := tx.Exec(`DELETE FROM sources WHERE expires_at <= ?`, cutoff); err != nil {
		return PurgeResult{}, fmt.Errorf("storage: purge expired sources: %w", err)
	} else {
		res.SourcesDeleted, _ = r.RowsAffected()
	}
	if r, err := tx.Exec(`DELETE FROM reports WHERE expires_at <= ?`, cutoff); err != nil {
		return PurgeResult{}, fmt.Errorf("storage: purge expired reports: %w", err)
	} else {
		res.ReportsDeleted, _ = r.RowsAffected()
	}
	if r, err := tx.Exec(`DELETE FROM trend_cache WHERE expires_at <= ?`, cutoff); err != nil {
		return PurgeResult{}, fmt.Errorf("storage: purge expired trend_cache: %w", err)
	} else {
		res.TrendCacheDeleted, _ = r.RowsAffected()
	}

	if err := tx.Commit(); err != nil {
		return PurgeResult{}, fmt.Errorf("storage: commit purge tx: %w", err)
	}
	return res, nil
}

// ClearHistory deletes all search history rows (source_edges, reports, sources, searches).
// Adapter health, manifests, smoke tests, spend ledger, and trend cache are preserved.
func (d *DB) ClearHistory() error {
	tx, err := d.sql.BeginTx(context.Background(), nil)
	if err != nil {
		return fmt.Errorf("storage: begin clear history tx: %w", err)
	}
	defer rollbackQuietly(tx)

	for _, table := range []string{"source_edges", "reports", "sources", "searches"} {
		if _, err := tx.Exec("DELETE FROM " + table); err != nil {
			return fmt.Errorf("storage: clear %s: %w", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit clear history tx: %w", err)
	}
	return nil
}

// ClearCache deletes all rows from trend_cache.
func (d *DB) ClearCache() error {
	if _, err := d.sql.Exec(`DELETE FROM trend_cache`); err != nil {
		return fmt.Errorf("storage: clear trend_cache: %w", err)
	}
	return nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

func parseTime(s string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, s)
}

func rollbackQuietly(tx *sql.Tx) {
	_ = tx.Rollback()
}
