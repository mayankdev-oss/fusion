package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
)

// isBillableProvider reports whether provider incurs optional cloud spend subject
// to the daily soft budget limit (TRD §9.3).
func isBillableProvider(provider string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), string(model.InferenceGroq))
}

// Reserve transactionally reserves estimated spend in spend_ledger.
// For billable cloud usage (groq), it strictly enforces dailySoftLimit and blocks
// unknown/over-budget reservations. Use ReserveWithApproval only after explicit user confirmation.
func (d *DB) Reserve(
	ctx context.Context,
	day, provider string,
	estimate model.MicroUSD,
	dailySoftLimit model.MicroUSD,
) (string, error) {
	return d.ReserveWithApproval(ctx, day, provider, estimate, dailySoftLimit, false)
}

// ReserveWithApproval transactionally reserves estimated spend in spend_ledger.
// When approved is false, billable cloud reservations that would exceed dailySoftLimit
// (or leave an unknown prior budget state) fail with ErrBudgetExceeded.
func (d *DB) ReserveWithApproval(
	ctx context.Context,
	day, provider string,
	estimate model.MicroUSD,
	dailySoftLimit model.MicroUSD,
	approved bool,
) (string, error) {
	day = strings.TrimSpace(day)
	provider = strings.TrimSpace(provider)
	if day == "" {
		return "", errors.New("storage: budget day must not be empty")
	}
	if provider == "" {
		return "", errors.New("storage: budget provider must not be empty")
	}
	if estimate.IsNegative() {
		return "", fmt.Errorf("%w: estimate %s must not be negative", ErrInvalidBudgetAmount, estimate)
	}
	if dailySoftLimit.IsNegative() {
		return "", fmt.Errorf("%w: daily soft limit %s must not be negative", ErrInvalidBudgetAmount, dailySoftLimit)
	}

	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("storage: begin budget reserve tx: %w", err)
	}
	defer rollbackQuietly(tx)

	status := string(model.CostEstimated)
	if isBillableProvider(provider) {
		current, err := queryDailyTotal(ctx, tx, day)
		if err != nil {
			return "", err
		}
		if !approved && (current > dailySoftLimit || estimate > dailySoftLimit-current) {
			return "", fmt.Errorf("%w: day %s committed %s + estimate %s exceeds soft limit %s",
				ErrBudgetExceeded, day, current, estimate, dailySoftLimit)
		}
	} else if estimate.IsZero() {
		status = string(model.CostZeroLocal)
	}

	reservationID := uuid.NewString()
	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO spend_ledger (reservation_id, day, provider, estimate_micro_usd, actual_micro_usd, status, created_at)
		 VALUES (?, ?, ?, ?, NULL, ?, ?)`,
		reservationID,
		day,
		provider,
		int64(estimate),
		status,
		formatTime(time.Now().UTC()),
	)
	if err != nil {
		return "", fmt.Errorf("storage: insert spend reservation: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("storage: commit budget reserve tx: %w", err)
	}
	return reservationID, nil
}

// Reconcile updates an existing reservation with an optional actual receipt amount and status.
// When actual is nil, actual_micro_usd stays NULL and status is recorded as "unknown" for
// billable providers — never guessing zero for Groq (TRD §9.3).
func (d *DB) Reconcile(reservationID string, actual *model.MicroUSD, status string) error {
	reservationID = strings.TrimSpace(reservationID)
	if reservationID == "" {
		return errors.New("storage: reservation ID must not be empty")
	}
	if actual != nil && actual.IsNegative() {
		return fmt.Errorf("%w: actual %s must not be negative", ErrInvalidBudgetAmount, *actual)
	}

	tx, err := d.sql.BeginTx(context.Background(), nil)
	if err != nil {
		return fmt.Errorf("storage: begin reconcile tx: %w", err)
	}
	defer rollbackQuietly(tx)

	var provider string
	err = tx.QueryRow(`SELECT provider FROM spend_ledger WHERE reservation_id = ?`, reservationID).Scan(&provider)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: lookup reservation %q: %w", reservationID, err)
	}

	resolvedStatus := strings.TrimSpace(status)
	var actualVal sql.NullInt64
	if actual != nil {
		actualVal = sql.NullInt64{Int64: int64(*actual), Valid: true}
		if resolvedStatus == "" {
			resolvedStatus = string(model.CostReconciled)
		}
	} else {
		// Never guess $0.00 for an un-reconciled cloud receipt.
		if resolvedStatus == "" ||
			(isBillableProvider(provider) &&
				(resolvedStatus == string(model.CostReconciled) || resolvedStatus == string(model.CostZeroLocal))) {
			resolvedStatus = string(model.CostUnknown)
		}
	}

	if _, err := tx.Exec(
		`UPDATE spend_ledger SET actual_micro_usd = ?, status = ? WHERE reservation_id = ?`,
		actualVal,
		resolvedStatus,
		reservationID,
	); err != nil {
		return fmt.Errorf("storage: reconcile reservation %q: %w", reservationID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit reconcile tx: %w", err)
	}
	return nil
}

// RecordLocalZero records a zero-cost local inference entry (estimate=0, actual=0, status=reconciled).
func (d *DB) RecordLocalZero(day, provider string) error {
	day = strings.TrimSpace(day)
	provider = strings.TrimSpace(provider)
	if day == "" {
		return errors.New("storage: budget day must not be empty")
	}
	if provider == "" {
		return errors.New("storage: budget provider must not be empty")
	}
	_, err := d.sql.Exec(
		`INSERT INTO spend_ledger (reservation_id, day, provider, estimate_micro_usd, actual_micro_usd, status, created_at)
		 VALUES (?, ?, ?, 0, 0, ?, ?)`,
		uuid.NewString(),
		day,
		provider,
		string(model.CostReconciled),
		formatTime(time.Now().UTC()),
	)
	if err != nil {
		return fmt.Errorf("storage: record local zero spend: %w", err)
	}
	return nil
}

// DailyTotal returns the exact committed MicroUSD total for day.
// Reconciled entries contribute actual_micro_usd; pending/unknown entries conservatively
// contribute estimate_micro_usd (so an unknown Groq receipt is never treated as $0.00).
// Failed/cancelled entries contribute actual_micro_usd if recorded, otherwise 0.
func (d *DB) DailyTotal(day string) (model.MicroUSD, error) {
	return queryDailyTotal(context.Background(), d.sql, strings.TrimSpace(day))
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func queryDailyTotal(ctx context.Context, q queryRower, day string) (model.MicroUSD, error) {
	var total int64
	err := q.QueryRowContext(
		ctx,
		`SELECT COALESCE(SUM(
			CASE
				WHEN status IN ('failed', 'cancelled') THEN COALESCE(actual_micro_usd, 0)
				ELSE COALESCE(actual_micro_usd, estimate_micro_usd)
			END
		), 0)
		FROM spend_ledger
		WHERE day = ?`,
		day,
	).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("storage: compute daily total for %q: %w", day, err)
	}
	return model.MicroUSD(total), nil
}

// ListLedger returns spend ledger entries for day ordered chronologically.
// If day is empty, all ledger entries are returned.
func (d *DB) ListLedger(day string) ([]model.SpendLedgerEntry, error) {
	day = strings.TrimSpace(day)
	var rows *sql.Rows
	var err error
	if day == "" {
		rows, err = d.sql.Query(
			`SELECT reservation_id, day, provider, estimate_micro_usd, actual_micro_usd, status
			 FROM spend_ledger
			 ORDER BY created_at ASC, reservation_id ASC`,
		)
	} else {
		rows, err = d.sql.Query(
			`SELECT reservation_id, day, provider, estimate_micro_usd, actual_micro_usd, status
			 FROM spend_ledger
			 WHERE day = ?
			 ORDER BY created_at ASC, reservation_id ASC`,
			day,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: list spend ledger: %w", err)
	}
	defer rows.Close()

	var out []model.SpendLedgerEntry
	for rows.Next() {
		var entry model.SpendLedgerEntry
		var est int64
		var act sql.NullInt64
		var status string
		if err := rows.Scan(&entry.ReservationID, &entry.Day, &entry.Provider, &est, &act, &status); err != nil {
			return nil, fmt.Errorf("storage: scan spend ledger row: %w", err)
		}
		entry.Estimate = model.MicroUSD(est)
		if act.Valid {
			v := model.MicroUSD(act.Int64)
			entry.Actual = &v
		}
		entry.Status = model.CostState(status)
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate spend ledger: %w", err)
	}
	return out, nil
}
