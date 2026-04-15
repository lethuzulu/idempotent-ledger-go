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

func (s *LedgerService) Transfer(ctx context.Context, req types.TransferRequest) (types.TransferResult, error) {
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return types.TransferResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck — rollback is a no-op after commit

	if err := db.LockAccounts(ctx, tx, uuid.UUID(req.FromAccount), uuid.UUID(req.ToAccount)); err != nil {
		return types.TransferResult{}, err
	}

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

	if err := db.ApplyEntry(ctx, tx, uuid.UUID(req.FromAccount), uuid.UUID(req.TransferID), -req.Amount.Cents()); err != nil {
		return types.TransferResult{}, err
	}

	if err := db.ApplyEntry(ctx, tx, uuid.UUID(req.ToAccount), uuid.UUID(req.TransferID), req.Amount.Cents()); err != nil {
		return types.TransferResult{}, err
	}

	result := types.TransferResult{
		TransferID:  req.TransferID,
		FromAccount: req.FromAccount,
		ToAccount:   req.ToAccount,
		Amount:      req.Amount.Cents(),
	}

	if err := db.CacheResult(ctx, tx, req.IdempotencyKey, result); err != nil {
		return types.TransferResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return types.TransferResult{}, err
	}

	return result, nil
}

func (s *LedgerService) GetBalance(ctx context.Context, accountID types.AccountID) (int64, error) {
	return s.db.GetBalance(ctx, uuid.UUID(accountID))
}

func (s *LedgerService) GetTransfer(ctx context.Context, transferID types.TransferID) (types.TransferResult, error) {
	return s.db.GetTransfer(ctx, uuid.UUID(transferID))
}
