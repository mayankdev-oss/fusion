package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestBudgetExactMicroUSDReserveReconcileAndSoftLimit(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	day := "2026-12-25"
	softLimit, err := model.ParseMicroUSD("0.50") // 500_000 MicroUSD
	if err != nil {
		t.Fatalf("ParseMicroUSD: %v", err)
	}

	// Reserve three exact fractional amounts summing to $0.30 (float64-hostile 0.10 + 0.10 + 0.10).
	tenCents, _ := model.ParseMicroUSD("0.10")
	var ids []string
	for i := 0; i < 3; i++ {
		id, err := db.Reserve(ctx, day, "groq", tenCents, softLimit)
		if err != nil {
			t.Fatalf("Reserve #%d failed: %v", i+1, err)
		}
		ids = append(ids, id)
	}

	total, err := db.DailyTotal(day)
	if err != nil {
		t.Fatalf("DailyTotal: %v", err)
	}
	if total != 300_000 {
		t.Fatalf("expected exact 300000 MicroUSD ($0.30), got %d (%s)", total, total)
	}

	// Reconcile first reservation with exact sub-cent receipt ($0.081234).
	actual1, _ := model.ParseMicroUSD("0.081234")
	if err := db.Reconcile(ids[0], &actual1, string(model.CostReconciled)); err != nil {
		t.Fatalf("Reconcile #1: %v", err)
	}

	// Reconcile second reservation with nil actual -> must record "unknown" and NEVER guess zero!
	if err := db.Reconcile(ids[1], nil, string(model.CostReconciled)); err != nil {
		t.Fatalf("Reconcile #2 unknown: %v", err)
	}

	// Local inference records exact zero without counting against Groq cap.
	if err := db.RecordLocalZero(day, "llama_cpp"); err != nil {
		t.Fatalf("RecordLocalZero: %v", err)
	}

	// Expected committed total: 81_234 (actual) + 100_000 (unknown estimate kept) + 100_000 (pending estimate) + 0 (local) = 281_234.
	total, err = db.DailyTotal(day)
	if err != nil {
		t.Fatalf("DailyTotal after reconcile: %v", err)
	}
	if total != 281_234 {
		t.Fatalf("expected exact 281234 MicroUSD, got %d (%s)", total, total)
	}

	// Reservation that would exceed $0.50 soft limit is blocked.
	over, _ := model.ParseMicroUSD("0.22")
	if _, err := db.Reserve(ctx, day, "groq", over, softLimit); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v", err)
	}

	// Exact boundary reservation ($0.218766 -> total $0.500000) succeeds.
	exactRemaining := model.MicroUSD(218_766)
	if _, err := db.Reserve(ctx, day, "groq", exactRemaining, softLimit); err != nil {
		t.Fatalf("expected exact boundary reserve to succeed, got %v", err)
	}

	// Even 1 micro-USD past $0.50 is blocked unless explicitly approved.
	if _, err := db.Reserve(ctx, day, "groq", 1, softLimit); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected 1 micro-USD over limit to fail, got %v", err)
	}
	if _, err := db.ReserveWithApproval(ctx, day, "groq", 1, softLimit, true); err != nil {
		t.Fatalf("expected approved over-limit reserve to succeed, got %v", err)
	}

	// Verify ledger rows and unknown status semantics.
	entries, err := db.ListLedger(day)
	if err != nil {
		t.Fatalf("ListLedger: %v", err)
	}
	if len(entries) != 6 {
		t.Fatalf("expected 6 ledger entries, got %d", len(entries))
	}
	var foundUnknown, foundLocalZero bool
	for _, e := range entries {
		if e.ReservationID == ids[1] {
			if e.Status != model.CostUnknown || e.Actual != nil {
				t.Fatalf("expected nil actual and unknown status for Groq reservation, got %+v", e)
			}
			foundUnknown = true
		}
		if e.Provider == "llama_cpp" {
			if e.Estimate != 0 || e.Actual == nil || *e.Actual != 0 || e.Status != model.CostReconciled {
				t.Fatalf("unexpected local zero entry: %+v", e)
			}
			foundLocalZero = true
		}
	}
	if !foundUnknown || !foundLocalZero {
		t.Fatalf("missing expected entries: foundUnknown=%v foundLocalZero=%v", foundUnknown, foundLocalZero)
	}
}

func TestBudgetReconcileNotFoundAndNegativeValidation(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	if _, err := db.Reserve(ctx, "2026-12-25", "groq", -1, 100); !errors.Is(err, ErrInvalidBudgetAmount) {
		t.Fatalf("expected ErrInvalidBudgetAmount for negative estimate, got %v", err)
	}
	zero := model.ZeroUSD
	if err := db.Reconcile("missing-id", &zero, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing reservation, got %v", err)
	}
}
