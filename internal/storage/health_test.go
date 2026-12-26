package storage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestCircuitBreakerOpenOn403CooldownHalfOpenCloseAndRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "health.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	cb := NewCircuitBreaker(db, 30*time.Minute, 3)
	t0 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	// Initially allowed / closed.
	allowed, state, _ := cb.Allow("reddit_local", "reddrix:adaptive", t0)
	if !allowed || state != model.CircuitClosed {
		t.Fatalf("expected initial closed/allowed, got allowed=%v state=%s", allowed, state)
	}

	// Immediate open on 403 block.
	h, err := cb.RecordFailure("reddit_local", "reddrix:adaptive", "403", true, t0)
	if err != nil {
		t.Fatalf("RecordFailure 403: %v", err)
	}
	if h.CircuitState != model.CircuitOpen || h.ConsecutiveFailures != 1 || h.CooldownUntil == nil {
		t.Fatalf("expected open circuit after 403, got %+v", h)
	}
	if cb.NeedsAlert(h) {
		t.Fatalf("did not expect alert after only 1 failure")
	}

	// Restart DB to verify circuit state survives restart.
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	db, err = Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()
	cb = NewCircuitBreaker(db, 30*time.Minute, 3)

	// While cooldown active, provider is skipped with reason.
	allowed, state, reason := cb.Allow("reddit_local", "reddrix:adaptive", t0.Add(15*time.Minute))
	if allowed || state != model.CircuitOpen || !strings.Contains(reason, "403") {
		t.Fatalf("expected open/skipped with 403 reason, got allowed=%v state=%s reason=%q", allowed, state, reason)
	}

	// Unrelated provider remains unaffected.
	if ok, st, _ := cb.Allow("searxng", "http", t0.Add(15*time.Minute)); !ok || st != model.CircuitClosed {
		t.Fatalf("expected searxng unaffected, got ok=%v state=%s", ok, st)
	}

	// After 30m cooldown expires, transitions open -> half_open and allows probe.
	allowed, state, _ = cb.Allow("reddit_local", "reddrix:adaptive", t0.Add(30*time.Minute))
	if !allowed || state != model.CircuitHalfOpen {
		t.Fatalf("expected half_open probe allowed, got allowed=%v state=%s", allowed, state)
	}

	// Probe failure re-opens circuit with a fresh cooldown.
	h, err = cb.RecordFailure("reddit_local", "reddrix:adaptive", "429", false, t0.Add(31*time.Minute))
	if err != nil {
		t.Fatalf("RecordFailure in half_open: %v", err)
	}
	if h.CircuitState != model.CircuitOpen || h.ConsecutiveFailures != 2 {
		t.Fatalf("expected re-opened circuit with 2 consecutive failures, got %+v", h)
	}

	// Wait another cooldown, transition half_open, then succeed -> closed & reset.
	allowed, state, _ = cb.Allow("reddit_local", "reddrix:adaptive", t0.Add(61*time.Minute))
	if !allowed || state != model.CircuitHalfOpen {
		t.Fatalf("expected second half_open probe, got allowed=%v state=%s", allowed, state)
	}
	if err := cb.RecordSuccess("reddit_local", "reddrix:adaptive", t0.Add(62*time.Minute)); err != nil {
		t.Fatalf("RecordSuccess: %v", err)
	}

	got, err := cb.GetHealth("reddit_local", "reddrix:adaptive")
	if err != nil {
		t.Fatalf("GetHealth: %v", err)
	}
	if got.CircuitState != model.CircuitClosed || got.ConsecutiveFailures != 0 || got.CooldownUntil != nil || got.LastSuccessAt == nil || got.LastErrorCode != nil {
		t.Fatalf("expected closed & reset health (with cleared last_error_code) after success, got %+v", got)
	}
}

func TestConsecutiveFailureAlertThresholdAndSmokeTests(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	cb := NewCircuitBreaker(db, 30*time.Minute, 3)
	now := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)

	// Non-immediate failures 1 and 2 stay closed and below alert threshold.
	for i := 1; i <= 2; i++ {
		h, err := cb.RecordFailure("trends_local", "trendspyg:explore", "timeout", false, now.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatalf("RecordFailure #%d: %v", i, err)
		}
		if h.CircuitState != model.CircuitClosed || cb.NeedsAlert(h) || db.NeedsAlert(h) {
			t.Fatalf("failure #%d should stay closed with no alert: %+v", i, h)
		}
	}

	// Failure 3 hits threshold -> alerts AND opens circuit.
	h3, err := cb.RecordFailure("trends_local", "trendspyg:explore", "timeout", false, now.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("RecordFailure #3: %v", err)
	}
	if !cb.NeedsAlert(h3) || !db.NeedsAlert(h3) {
		t.Fatalf("expected alert at 3 consecutive failures, got %+v", h3)
	}
	if h3.CircuitState != model.CircuitOpen {
		t.Fatalf("expected circuit open at 3 consecutive failures, got %+v", h3)
	}

	// Smoke test run persistence and ordering.
	for i := 0; i < 3; i++ {
		if err := db.RecordSmokeTest(model.SmokeTestRun{
			AdapterSlug: "trends_local",
			Backend:     "trendspyg:explore",
			StartedAt:   now.Add(time.Duration(i) * time.Minute),
			Result:      "fail",
			Detail:      "rate limited",
		}); err != nil {
			t.Fatalf("RecordSmokeTest #%d: %v", i, err)
		}
	}
	if err := db.RecordSmokeTest(model.SmokeTestRun{
		AdapterSlug: "searxng",
		Backend:     "http",
		StartedAt:   now,
		Result:      "ok",
	}); err != nil {
		t.Fatalf("RecordSmokeTest searxng: %v", err)
	}

	runs, err := db.ListSmokeTests("trends_local", 10)
	if err != nil {
		t.Fatalf("ListSmokeTests: %v", err)
	}
	if len(runs) != 3 {
		t.Fatalf("expected 3 trends_local smoke runs, got %d", len(runs))
	}
	if !runs[0].StartedAt.After(runs[1].StartedAt) {
		t.Fatalf("expected newest-first ordering, got %v then %v", runs[0].StartedAt, runs[1].StartedAt)
	}

	allHealth, err := cb.ListHealth()
	if err != nil || len(allHealth) != 1 {
		t.Fatalf("expected 1 health row, got %d (err=%v)", len(allHealth), err)
	}
}

func TestManifestUpsertAndVersionMismatchWarning(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	testedAt := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	entry := model.AdapterManifestEntry{
		AdapterSlug:       "reddit_local",
		Version:           "0.5.0",
		AvailabilityClass: model.AvailabilityBestEffort,
		Permissions: model.PermissionScope{
			Collect:        true,
			Display:        true,
			Cache:          false,
			InferenceLocal: true,
			Export:         true,
		},
		SmokeTestAt: &testedAt,
		Notes:       "verified adaptive stealth",
	}
	if err := db.UpsertManifest(entry); err != nil {
		t.Fatalf("UpsertManifest: %v", err)
	}

	// Update notes via upsert.
	entry.Notes = "updated note"
	if err := db.UpsertManifest(entry); err != nil {
		t.Fatalf("UpsertManifest update: %v", err)
	}

	entries, err := db.ListManifest()
	if err != nil || len(entries) != 1 {
		t.Fatalf("ListManifest: len=%d err=%v", len(entries), err)
	}
	if entries[0].Notes != "updated note" || entries[0].Version != "0.5.0" || entries[0].SmokeTestAt == nil {
		t.Fatalf("unexpected manifest entry: %+v", entries[0])
	}

	// Exact match (with or without leading 'v') has no mismatch.
	if mismatch, msg := db.CheckVersionMismatch("reddit_local", "v0.5.0"); mismatch {
		t.Fatalf("expected no mismatch for v0.5.0, got %q", msg)
	}
	// Older version warns explicitly.
	if mismatch, msg := db.CheckVersionMismatch("reddit_local", "0.4.2"); !mismatch || !strings.Contains(msg, "older") {
		t.Fatalf("expected older-version warning for 0.4.2, got mismatch=%v msg=%q", mismatch, msg)
	}
	// Different newer version warns explicitly.
	if mismatch, msg := db.CheckVersionMismatch("reddit_local", "0.10.0"); !mismatch || !strings.Contains(msg, "differs") {
		t.Fatalf("expected version-diff warning for 0.10.0, got mismatch=%v msg=%q", mismatch, msg)
	}
	// Unknown adapter slug returns false, "".
	if mismatch, _ := db.CheckVersionMismatch("unknown_slug", "1.0.0"); mismatch {
		t.Fatalf("expected no mismatch for unpinned slug")
	}
	// Blank installed version warns.
	if mismatch, msg := db.CheckVersionMismatch("reddit_local", ""); !mismatch || !strings.Contains(msg, "unknown") {
		t.Fatalf("expected unknown-version warning, got mismatch=%v msg=%q", mismatch, msg)
	}
}
