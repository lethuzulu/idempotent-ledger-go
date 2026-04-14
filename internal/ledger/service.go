package ledger

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
	"github.com/lethuzulu/idempotent-ledger-go/internal/db"
	"github.com/lethuzulu/idempotent-ledger-go/internal/types"
)

// LedgerService sits between the HTTP handlers and the Db layer.
// It owns the transaction boundary and enforces all idempotency logic.
type LedgerService struct {
	db *db.Db
}

func New(database *db.Db) *LedgerService {
	return &LedgerService{db: database}
}

// Transfer executes a money transfer, applying idempotency and deadlock-safe
// lock ordering. The logic mirrors ledger.rs exactly:
//
//  1. BEGIN
//  2. SELECT FOR UPDATE on both accounts in ascending UUID order
//  3. Check idempotency key INSIDE the transaction, AFTER locks are held
//  4. If cached: COMMIT, return cached result
//  5. Debit sender, credit receiver, insert idempotency key
//  6. COMMIT
func (s *LedgerService) Transfer(ctx context.Context, req types.TransferRequest) (types.TransferResult, error) {
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return types.TransferResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck — rollback is a no-op after commit

	// Step 2: lock in consistent order
	if err := db.LockAccounts(ctx, tx, uuid.UUID(req.FromAccount), uuid.UUID(req.ToAccount)); err != nil {
		return types.TransferResult{}, err
	}

	// Step 3: check idempotency key AFTER locks, inside the transaction
	cached, err := db.GetCachedResult(ctx, tx, req.IdempotencyKey)
	if err != nil {
		return types.TransferResult{}, err
	}
	if cached != nil {
		slog.InfoContext(ctx, "replaying cached transfer result",
			"idempotency_key", req.IdempotencyKey.String())
		if err := tx.Commit(ctx); err != nil {
			return types.TransferResult{}, err
		}
		return *cached, nil
	}

	// Step 5a: debit sender (negative amount)
	if err := db.ApplyEntry(ctx, tx, uuid.UUID(req.FromAccount), uuid.UUID(req.TransferID), -req.Amount.Cents()); err != nil {
		return types.TransferResult{}, err
	}

	// Step 5b: credit receiver (positive amount)
	if err := db.ApplyEntry(ctx, tx, uuid.UUID(req.ToAccount), uuid.UUID(req.TransferID), req.Amount.Cents()); err != nil {
		return types.TransferResult{}, err
	}

	result := types.TransferResult{
		TransferID:  req.TransferID,
		FromAccount: req.FromAccount,
		ToAccount:   req.ToAccount,
		Amount:      req.Amount.Cents(),
	}

	// Step 5c: cache idempotency key atomically with the ledger entries
	if err := db.CacheResult(ctx, tx, req.IdempotencyKey, result); err != nil {
		return types.TransferResult{}, err
	}

	// Step 6: commit
	if err := tx.Commit(ctx); err != nil {
		return types.TransferResult{}, err
	}

	return result, nil
}

// GetBalance returns the current balance of an account in cents.
func (s *LedgerService) GetBalance(ctx context.Context, accountID types.AccountID) (int64, error) {
	return s.db.GetBalance(ctx, uuid.UUID(accountID))
}

// GetTransfer reconstructs a TransferResult from the ledger entries.
func (s *LedgerService) GetTransfer(ctx context.Context, transferID types.TransferID) (types.TransferResult, error) {
	return s.db.GetTransfer(ctx, uuid.UUID(transferID))
}
