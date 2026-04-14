package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	ledgererrors "github.com/lethuzulu/idempotent-ledger-go/internal/errors"
	"github.com/lethuzulu/idempotent-ledger-go/internal/types"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Tx is a type alias so callers don't import pgx directly.
type Tx pgx.Tx

// BeginTx starts a new transaction.
func (d *Db) BeginTx(ctx context.Context) (pgx.Tx, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return nil, ledgererrors.Database(err)
	}
	return tx, nil
}

// --- Account queries ---------------------------------------------------------

// GetBalance returns the current balance of an account.
func (d *Db) GetBalance(ctx context.Context, accountID uuid.UUID) (int64, error) {
	var balance int64
	err := d.pool.QueryRow(ctx,
		"SELECT balance FROM accounts WHERE id = $1",
		accountID,
	).Scan(&balance)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ledgererrors.AccountNotFound(accountID)
	}
	if err != nil {
		return 0, ledgererrors.Database(err)
	}
	return balance, nil
}

// LockAccounts acquires SELECT FOR UPDATE row locks on both accounts inside tx.
// Accounts are always locked in ascending UUID order to prevent deadlocks when
// two concurrent transfers touch the same pair in opposite directions.
func LockAccounts(ctx context.Context, tx pgx.Tx, a, b uuid.UUID) error {
	first, second := a, b
	if a.String() > b.String() {
		first, second = b, a
	}

	rows, err := tx.Query(ctx,
		"SELECT id FROM accounts WHERE id = ANY($1) ORDER BY id FOR UPDATE",
		[]uuid.UUID{first, second},
	)
	if err != nil {
		return ledgererrors.Database(err)
	}
	rows.Close()
	return nil
}

// ApplyEntry updates the account balance and inserts a ledger entry, all within tx.
// A negative amount is a debit; positive is a credit.
// If the CHECK constraint fires (balance < 0), InsufficientFunds is returned.
func ApplyEntry(ctx context.Context, tx pgx.Tx, accountID, transferID uuid.UUID, amount int64) error {
	_, err := tx.Exec(ctx,
		"UPDATE accounts SET balance = balance + $1 WHERE id = $2",
		amount, accountID,
	)
	if err != nil {
		// PostgreSQL error code 23514 = check_violation (balance_non_negative)
		if isCheckViolation(err) {
			return ledgererrors.InsufficientFunds(accountID)
		}
		return ledgererrors.Database(err)
	}

	_, err = tx.Exec(ctx,
		"INSERT INTO ledger_entries (account_id, amount, transfer_id) VALUES ($1, $2, $3)",
		accountID, amount, transferID,
	)
	if err != nil {
		return ledgererrors.Database(err)
	}
	return nil
}

// GetTransfer reconstructs a TransferResult from the two ledger_entries rows
// written by a previous Transfer call.
func (d *Db) GetTransfer(ctx context.Context, transferID uuid.UUID) (types.TransferResult, error) {
	rows, err := d.pool.Query(ctx,
		"SELECT account_id, amount FROM ledger_entries WHERE transfer_id = $1 ORDER BY amount ASC",
		transferID,
	)
	if err != nil {
		return types.TransferResult{}, ledgererrors.Database(err)
	}
	defer rows.Close()

	type row struct {
		accountID uuid.UUID
		amount    int64
	}
	var collected []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.accountID, &r.amount); err != nil {
			return types.TransferResult{}, ledgererrors.Database(err)
		}
		collected = append(collected, r)
	}
	if err := rows.Err(); err != nil {
		return types.TransferResult{}, ledgererrors.Database(err)
	}

	// Expect exactly two rows: debit (negative) and credit (positive)
	if len(collected) != 2 {
		return types.TransferResult{}, ledgererrors.TransferNotFound(transferID)
	}

	debit, credit := collected[0], collected[1]
	amount, err := types.FromCents(credit.amount)
	if err != nil {
		return types.TransferResult{}, fmt.Errorf("invalid amount in ledger: %w", err)
	}

	return types.TransferResult{
		TransferID:  types.TransferID(transferID),
		FromAccount: types.AccountID(debit.accountID),
		ToAccount:   types.AccountID(credit.accountID),
		Amount:      amount.Cents(),
	}, nil
}

// --- Idempotency key queries --------------------------------------------------

// CacheResult stores a TransferResult against an idempotency key inside tx.
// ON CONFLICT DO NOTHING means concurrent duplicates are silently ignored.
func CacheResult(ctx context.Context, tx pgx.Tx, key types.IdempotencyKey, result types.TransferResult) error {
	b, err := json.Marshal(result)
	if err != nil {
		return ledgererrors.Serialization(err)
	}
	_, err = tx.Exec(ctx,
		"INSERT INTO idempotency_keys (key, response) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING",
		key.String(), b,
	)
	if err != nil {
		return ledgererrors.Database(err)
	}
	return nil
}

// GetCachedResult looks up a previously stored TransferResult for key, inside tx.
// Returns nil, nil when the key has not been seen before.
func GetCachedResult(ctx context.Context, tx pgx.Tx, key types.IdempotencyKey) (*types.TransferResult, error) {
	var raw []byte
	err := tx.QueryRow(ctx,
		"SELECT response FROM idempotency_keys WHERE key = $1",
		key.String(),
	).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, ledgererrors.Database(err)
	}

	var result types.TransferResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, ledgererrors.Serialization(err)
	}
	return &result, nil
}

// --- helpers -----------------------------------------------------------------

// isCheckViolation returns true for PostgreSQL error code 23514.
func isCheckViolation(err error) bool {
	// pgx wraps pg errors — check the SQLState field.
	type pgErr interface{ SQLState() string }
	var pe pgErr
	if errors.As(err, &pe) {
		return pe.SQLState() == "23514"
	}
	return false
}
