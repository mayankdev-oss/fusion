package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
)

const (
	// DefaultCircuitCooldown is the default open-circuit cooldown duration (BR-4, TRD §10).
	DefaultCircuitCooldown = 30 * time.Minute
	// DefaultFailureThreshold is the consecutive failure count triggering alerts and circuit open (BR-3, TRD §10).
	DefaultFailureThreshold = 3
)

// CircuitBreaker persists per-adapter/backend circuit-breaker state and failure counts in SQLite (BR-3, BR-4).
type CircuitBreaker struct {
	db               *DB
	cooldown         time.Duration
	failureThreshold int
}

// NewCircuitBreaker constructs a CircuitBreaker backed by db.
// Non-positive cooldown defaults to 30 minutes; non-positive failureThreshold defaults to 3.
func NewCircuitBreaker(db *DB, cooldown time.Duration, failureThreshold int) *CircuitBreaker {
	if cooldown <= 0 {
		cooldown = DefaultCircuitCooldown
	}
	if failureThreshold <= 0 {
		failureThreshold = DefaultFailureThreshold
	}
	return &CircuitBreaker{
		db:               db,
		cooldown:         cooldown,
		failureThreshold: failureThreshold,
	}
}

// Cooldown returns the configured open-circuit cooldown duration.
func (cb *CircuitBreaker) Cooldown() time.Duration {
	return cb.cooldown
}

// FailureThreshold returns the configured consecutive-failure alert/open threshold.
func (cb *CircuitBreaker) FailureThreshold() int {
	return cb.failureThreshold
}

// Allow checks whether (slug, backend) is permitted to run at time now.
// When an open circuit's cooldown_until has expired, it atomically transitions the state
// from open to half_open and allows a probe request.
func (cb *CircuitBreaker) Allow(slug, backend string, now time.Time) (allowed bool, state model.CircuitState, reason string) {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	tx, err := cb.db.sql.BeginTx(context.Background(), nil)
	if err != nil {
		return false, model.CircuitOpen, fmt.Sprintf("health lookup failed: %v", err)
	}
	defer rollbackQuietly(tx)

	h, err := scanHealthTx(tx, slug, backend)
	if errors.Is(err, ErrNotFound) {
		return true, model.CircuitClosed, ""
	}
	if err != nil {
		return false, model.CircuitOpen, fmt.Sprintf("health lookup failed: %v", err)
	}

	switch h.CircuitState {
	case model.CircuitClosed, "":
		return true, model.CircuitClosed, ""
	case model.CircuitHalfOpen:
		return true, model.CircuitHalfOpen, "circuit half_open: probe allowed"
	case model.CircuitOpen:
		if h.CooldownUntil != nil && !now.UTC().Before(*h.CooldownUntil) {
			if _, err := tx.Exec(
				`UPDATE adapter_health SET circuit_state = ? WHERE adapter_slug = ? AND backend = ?`,
				string(model.CircuitHalfOpen), slug, backend,
			); err != nil {
				return false, model.CircuitOpen, fmt.Sprintf("failed to transition to half_open: %v", err)
			}
			if err := tx.Commit(); err != nil {
				return false, model.CircuitOpen, fmt.Sprintf("failed to commit half_open transition: %v", err)
			}
			return true, model.CircuitHalfOpen, "cooldown expired: transitioned to half_open"
		}
		errCode := "unknown"
		if h.LastErrorCode != nil && *h.LastErrorCode != "" {
			errCode = *h.LastErrorCode
		}
		if h.CooldownUntil != nil {
			return false, model.CircuitOpen, fmt.Sprintf("circuit open until %s (last error: %s)", h.CooldownUntil.UTC().Format(time.RFC3339), errCode)
		}
		return false, model.CircuitOpen, fmt.Sprintf("circuit open (last error: %s)", errCode)
	default:
		return true, model.CircuitClosed, ""
	}
}

// RecordSuccess resets consecutive_failures to 0, closes the circuit, clears cooldown_until
// and last_error_code, and updates last_success_at for (slug, backend).
func (cb *CircuitBreaker) RecordSuccess(slug, backend string, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := formatTime(now)
	_, err := cb.db.sql.Exec(
		`INSERT INTO adapter_health (adapter_slug, backend, last_success_at, consecutive_failures, circuit_state, cooldown_until, last_error_code)
		 VALUES (?, ?, ?, 0, ?, NULL, NULL)
		 ON CONFLICT(adapter_slug, backend) DO UPDATE SET
			last_success_at = excluded.last_success_at,
			consecutive_failures = 0,
			circuit_state = excluded.circuit_state,
			cooldown_until = NULL,
			last_error_code = NULL`,
		slug, backend, ts, string(model.CircuitClosed),
	)
	if err != nil {
		return fmt.Errorf("storage: record health success (%s/%s): %w", slug, backend, err)
	}
	return nil
}

// RecordFailure increments consecutive_failures and updates last_failure_at / last_error_code.
// When openImmediately is true (e.g. 403/429/block/init failure), when the circuit was half_open,
// or when consecutive_failures reaches failureThreshold, the circuit opens with cooldown_until = now + cooldown.
func (cb *CircuitBreaker) RecordFailure(
	slug, backend, errCode string,
	openImmediately bool,
	now time.Time,
) (model.AdapterHealth, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()

	tx, err := cb.db.sql.BeginTx(context.Background(), nil)
	if err != nil {
		return model.AdapterHealth{}, fmt.Errorf("storage: begin record failure tx: %w", err)
	}
	defer rollbackQuietly(tx)

	current, err := scanHealthTx(tx, slug, backend)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return model.AdapterHealth{}, err
	}
	if errors.Is(err, ErrNotFound) {
		current = model.AdapterHealth{
			AdapterSlug:  slug,
			Backend:      backend,
			CircuitState: model.CircuitClosed,
		}
	}

	current.ConsecutiveFailures++
	current.LastFailureAt = &nowUTC
	if trimmed := strings.TrimSpace(errCode); trimmed != "" {
		current.LastErrorCode = &trimmed
	}

	if openImmediately || current.CircuitState == model.CircuitHalfOpen || current.ConsecutiveFailures >= cb.failureThreshold {
		cooldownUntil := nowUTC.Add(cb.cooldown)
		current.CircuitState = model.CircuitOpen
		current.CooldownUntil = &cooldownUntil
	} else if current.CircuitState == "" {
		current.CircuitState = model.CircuitClosed
	}

	var lastSuccess, lastFailure, cooldown, lastErr sql.NullString
	if current.LastSuccessAt != nil {
		lastSuccess = sql.NullString{String: formatTime(*current.LastSuccessAt), Valid: true}
	}
	if current.LastFailureAt != nil {
		lastFailure = sql.NullString{String: formatTime(*current.LastFailureAt), Valid: true}
	}
	if current.CooldownUntil != nil {
		cooldown = sql.NullString{String: formatTime(*current.CooldownUntil), Valid: true}
	}
	if current.LastErrorCode != nil {
		lastErr = sql.NullString{String: *current.LastErrorCode, Valid: true}
	}

	if _, err := tx.Exec(
		`INSERT INTO adapter_health (
			adapter_slug, backend, last_success_at, last_failure_at,
			consecutive_failures, circuit_state, cooldown_until, last_error_code
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(adapter_slug, backend) DO UPDATE SET
			last_success_at = excluded.last_success_at,
			last_failure_at = excluded.last_failure_at,
			consecutive_failures = excluded.consecutive_failures,
			circuit_state = excluded.circuit_state,
			cooldown_until = excluded.cooldown_until,
			last_error_code = excluded.last_error_code`,
		current.AdapterSlug,
		current.Backend,
		lastSuccess,
		lastFailure,
		current.ConsecutiveFailures,
		string(current.CircuitState),
		cooldown,
		lastErr,
	); err != nil {
		return model.AdapterHealth{}, fmt.Errorf("storage: upsert adapter health (%s/%s): %w", slug, backend, err)
	}

	if err := tx.Commit(); err != nil {
		return model.AdapterHealth{}, fmt.Errorf("storage: commit record failure tx: %w", err)
	}
	return current, nil
}

// NeedsAlert reports whether consecutive failures have reached the configured alert threshold (BR-3).
func (cb *CircuitBreaker) NeedsAlert(h model.AdapterHealth) bool {
	return h.ConsecutiveFailures >= cb.failureThreshold
}

// GetHealth retrieves persisted health state for (slug, backend).
func (cb *CircuitBreaker) GetHealth(slug, backend string) (model.AdapterHealth, error) {
	return cb.db.GetHealth(slug, backend)
}

// ListHealth retrieves all persisted adapter health rows ordered by adapter_slug, backend.
func (cb *CircuitBreaker) ListHealth() ([]model.AdapterHealth, error) {
	return cb.db.ListHealth()
}

// GetHealth retrieves persisted health state for (slug, backend) from DB.
func (d *DB) GetHealth(slug, backend string) (model.AdapterHealth, error) {
	return scanHealth(d.sql, slug, backend)
}

// ListHealth retrieves all persisted adapter health rows ordered by adapter_slug, backend.
func (d *DB) ListHealth() ([]model.AdapterHealth, error) {
	rows, err := d.sql.Query(
		`SELECT adapter_slug, backend, last_success_at, last_failure_at,
		        consecutive_failures, circuit_state, cooldown_until, last_error_code
		 FROM adapter_health
		 ORDER BY adapter_slug ASC, backend ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list adapter health: %w", err)
	}
	defer rows.Close()

	var out []model.AdapterHealth
	for rows.Next() {
		h, err := scanHealthRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate adapter health: %w", err)
	}
	return out, nil
}

// NeedsAlert reports whether consecutive failures meet or exceed DefaultFailureThreshold (BR-3).
func (d *DB) NeedsAlert(h model.AdapterHealth) bool {
	return h.ConsecutiveFailures >= DefaultFailureThreshold
}

func scanHealthTx(tx *sql.Tx, slug, backend string) (model.AdapterHealth, error) {
	return scanHealth(tx, slug, backend)
}

func scanHealth(q queryRower, slug, backend string) (model.AdapterHealth, error) {
	row := q.QueryRowContext(
		context.Background(),
		`SELECT adapter_slug, backend, last_success_at, last_failure_at,
		        consecutive_failures, circuit_state, cooldown_until, last_error_code
		 FROM adapter_health
		 WHERE adapter_slug = ? AND backend = ?`,
		slug, backend,
	)
	h, err := scanHealthRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.AdapterHealth{}, ErrNotFound
	}
	return h, err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanHealthRow(s scanner) (model.AdapterHealth, error) {
	var h model.AdapterHealth
	var lastSuccess, lastFailure, cooldown, lastErr sql.NullString
	var stateStr string
	if err := s.Scan(
		&h.AdapterSlug,
		&h.Backend,
		&lastSuccess,
		&lastFailure,
		&h.ConsecutiveFailures,
		&stateStr,
		&cooldown,
		&lastErr,
	); err != nil {
		return model.AdapterHealth{}, err
	}
	h.CircuitState = model.CircuitState(stateStr)
	if lastSuccess.Valid {
		t, err := parseTime(lastSuccess.String)
		if err != nil {
			return model.AdapterHealth{}, fmt.Errorf("storage: parse last_success_at %q: %w", lastSuccess.String, err)
		}
		h.LastSuccessAt = &t
	}
	if lastFailure.Valid {
		t, err := parseTime(lastFailure.String)
		if err != nil {
			return model.AdapterHealth{}, fmt.Errorf("storage: parse last_failure_at %q: %w", lastFailure.String, err)
		}
		h.LastFailureAt = &t
	}
	if cooldown.Valid {
		t, err := parseTime(cooldown.String)
		if err != nil {
			return model.AdapterHealth{}, fmt.Errorf("storage: parse cooldown_until %q: %w", cooldown.String, err)
		}
		h.CooldownUntil = &t
	}
	if lastErr.Valid {
		v := lastErr.String
		h.LastErrorCode = &v
	}
	return h, nil
}

// RecordSmokeTest persists a single adapter smoke-test probe execution (BR-3).
func (d *DB) RecordSmokeTest(run model.SmokeTestRun) error {
	if strings.TrimSpace(run.ID) == "" {
		run.ID = uuid.NewString()
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}
	_, err := d.sql.Exec(
		`INSERT INTO smoke_test_runs (id, adapter_slug, backend, started_at, result, detail)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		run.ID,
		run.AdapterSlug,
		run.Backend,
		formatTime(run.StartedAt),
		run.Result,
		run.Detail,
	)
	if err != nil {
		return fmt.Errorf("storage: record smoke test %q: %w", run.ID, err)
	}
	return nil
}

// ListSmokeTests returns recent smoke-test runs ordered newest first.
// Pass slug == "" to include all adapters. A non-positive limit defaults to 50.
func (d *DB) ListSmokeTests(slug string, limit int) ([]model.SmokeTestRun, error) {
	if limit <= 0 {
		limit = 50
	}
	slug = strings.TrimSpace(slug)
	var rows *sql.Rows
	var err error
	if slug == "" {
		rows, err = d.sql.Query(
			`SELECT id, adapter_slug, backend, started_at, result, detail
			 FROM smoke_test_runs
			 ORDER BY started_at DESC, id DESC
			 LIMIT ?`,
			limit,
		)
	} else {
		rows, err = d.sql.Query(
			`SELECT id, adapter_slug, backend, started_at, result, detail
			 FROM smoke_test_runs
			 WHERE adapter_slug = ?
			 ORDER BY started_at DESC, id DESC
			 LIMIT ?`,
			slug, limit,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: list smoke tests: %w", err)
	}
	defer rows.Close()

	var out []model.SmokeTestRun
	for rows.Next() {
		var run model.SmokeTestRun
		var startedStr string
		if err := rows.Scan(&run.ID, &run.AdapterSlug, &run.Backend, &startedStr, &run.Result, &run.Detail); err != nil {
			return nil, fmt.Errorf("storage: scan smoke test row: %w", err)
		}
		t, err := parseTime(startedStr)
		if err != nil {
			return nil, fmt.Errorf("storage: parse smoke test started_at %q: %w", startedStr, err)
		}
		run.StartedAt = t
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate smoke tests: %w", err)
	}
	return out, nil
}

// UpsertManifest inserts or updates an adapter manifest entry (BR-12).
func (d *DB) UpsertManifest(entry model.AdapterManifestEntry) error {
	if strings.TrimSpace(entry.AdapterSlug) == "" {
		return errors.New("storage: adapter_slug must not be empty")
	}
	if !entry.AvailabilityClass.Valid() {
		return fmt.Errorf("storage: invalid availability_class %q", entry.AvailabilityClass)
	}
	permsJSON, err := json.Marshal(entry.Permissions)
	if err != nil {
		return fmt.Errorf("storage: marshal manifest permissions: %w", err)
	}
	var smokeAt sql.NullString
	if entry.SmokeTestAt != nil && !entry.SmokeTestAt.IsZero() {
		smokeAt = sql.NullString{String: formatTime(*entry.SmokeTestAt), Valid: true}
	}
	_, err = d.sql.Exec(
		`INSERT INTO adapter_manifest (adapter_slug, version, availability_class, permissions_json, smoke_test_at, notes)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(adapter_slug) DO UPDATE SET
			version = excluded.version,
			availability_class = excluded.availability_class,
			permissions_json = excluded.permissions_json,
			smoke_test_at = excluded.smoke_test_at,
			notes = excluded.notes`,
		entry.AdapterSlug,
		entry.Version,
		string(entry.AvailabilityClass),
		string(permsJSON),
		smokeAt,
		entry.Notes,
	)
	if err != nil {
		return fmt.Errorf("storage: upsert manifest %q: %w", entry.AdapterSlug, err)
	}
	return nil
}

// ListManifest returns all persisted adapter manifest entries ordered by adapter_slug.
func (d *DB) ListManifest() ([]model.AdapterManifestEntry, error) {
	rows, err := d.sql.Query(
		`SELECT adapter_slug, version, availability_class, permissions_json, smoke_test_at, notes
		 FROM adapter_manifest
		 ORDER BY adapter_slug ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list adapter manifest: %w", err)
	}
	defer rows.Close()

	var out []model.AdapterManifestEntry
	for rows.Next() {
		entry, err := scanManifestRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate adapter manifest: %w", err)
	}
	return out, nil
}

// GetManifest returns the persisted adapter manifest entry for slug.
func (d *DB) GetManifest(slug string) (model.AdapterManifestEntry, error) {
	row := d.sql.QueryRow(
		`SELECT adapter_slug, version, availability_class, permissions_json, smoke_test_at, notes
		 FROM adapter_manifest
		 WHERE adapter_slug = ?`,
		slug,
	)
	entry, err := scanManifestRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.AdapterManifestEntry{}, ErrNotFound
	}
	return entry, err
}

func scanManifestRow(s scanner) (model.AdapterManifestEntry, error) {
	var entry model.AdapterManifestEntry
	var availStr, permsJSON string
	var smokeAt sql.NullString
	if err := s.Scan(&entry.AdapterSlug, &entry.Version, &availStr, &permsJSON, &smokeAt, &entry.Notes); err != nil {
		return model.AdapterManifestEntry{}, err
	}
	entry.AvailabilityClass = model.AvailabilityClass(availStr)
	if err := json.Unmarshal([]byte(permsJSON), &entry.Permissions); err != nil {
		return model.AdapterManifestEntry{}, fmt.Errorf("storage: unmarshal manifest permissions: %w", err)
	}
	if smokeAt.Valid {
		t, err := parseTime(smokeAt.String)
		if err != nil {
			return model.AdapterManifestEntry{}, fmt.Errorf("storage: parse manifest smoke_test_at %q: %w", smokeAt.String, err)
		}
		entry.SmokeTestAt = &t
	}
	return entry, nil
}

// CheckVersionMismatch compares installedVersion against the pinned version in adapter_manifest (BR-12).
// Returns (false, "") when no manifest entry exists or when versions match.
func (d *DB) CheckVersionMismatch(slug, installedVersion string) (bool, string) {
	entry, err := d.GetManifest(slug)
	if err != nil {
		return false, ""
	}
	installed := normalizeVersion(installedVersion)
	tested := normalizeVersion(entry.Version)
	if installed == "" {
		return true, fmt.Sprintf("adapter %s installed version is unknown (manifest tested %s)", slug, entry.Version)
	}
	if installed == tested {
		return false, ""
	}
	if cmp, ok := compareSemver(installed, tested); ok && cmp < 0 {
		return true, fmt.Sprintf("adapter %s installed version %s is older than tested manifest version %s", slug, installedVersion, entry.Version)
	}
	return true, fmt.Sprintf("adapter %s installed version %s differs from tested manifest version %s", slug, installedVersion, entry.Version)
}

func normalizeVersion(v string) string {
	s := strings.TrimSpace(v)
	if len(s) > 1 && (s[0] == 'v' || s[0] == 'V') && s[1] >= '0' && s[1] <= '9' {
		s = s[1:]
	}
	return s
}

func compareSemver(a, b string) (int, bool) {
	pa, okA := parseNumericVersion(a)
	pb, okB := parseNumericVersion(b)
	if !okA || !okB {
		return 0, false
	}
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1, true
		}
		if va > vb {
			return 1, true
		}
	}
	return 0, true
}

func parseNumericVersion(v string) ([]int, bool) {
	parts := strings.Split(v, ".")
	if len(parts) == 0 {
		return nil, false
	}
	out := make([]int, len(parts))
	for i, p := range parts {
		if p == "" {
			return nil, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}
