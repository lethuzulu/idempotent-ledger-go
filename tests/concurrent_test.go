package tests

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/lethuzulu/idempotent-ledger-go/internal/db"
	ledgererrors "github.com/lethuzulu/idempotent-ledger-go/internal/errors"
	"github.com/lethuzulu/idempotent-ledger-go/internal/ledger"
	"github.com/lethuzulu/idempotent-ledger-go/internal/types"
)

// setup creates a fresh LedgerService with two test accounts.
// All tables are truncated before each test so runs are fully isolated.
func setup(t *testing.T) (*ledger.LedgerService, types.AccountID, types.AccountID) {
	t.Helper()

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("DATABASE_URL must be set to run integration tests")
	}

	ctx := context.Background()

	if err := db.Migrate(databaseURL); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	database, err := db.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(database.Close)

	pool := database.Pool()

	// Wipe all data so each test starts clean
	_, err = pool.Exec(ctx,
		"TRUNCATE TABLE idempotency_keys, ledger_entries, accounts RESTART IDENTITY CASCADE")
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}

	// Create Alice with 10 000 cents and Bob with 0
	var aliceID, bobID uuid.UUID
	err = pool.QueryRow(ctx,
		"INSERT INTO accounts (owner, balance) VALUES ('alice', 10000) RETURNING id").
		Scan(&aliceID)
	if err != nil {
		t.Fatalf("insert alice: %v", err)
	}
	err = pool.QueryRow(ctx,
		"INSERT INTO accounts (owner, balance) VALUES ('bob', 0) RETURNING id").
		Scan(&bobID)
	if err != nil {
		t.Fatalf("insert bob: %v", err)
	}

	svc := ledger.New(database)
	return svc, types.AccountID(aliceID), types.AccountID(bobID)
}

// --- helpers -----------------------------------------------------------------

func mustKey(t *testing.T, s string) types.IdempotencyKey {
	t.Helper()
	k, err := types.NewIdempotencyKey(s)
	if err != nil {
		t.Fatalf("NewIdempotencyKey(%q): %v", s, err)
	}
	return k
}

func mustMoney(t *testing.T, cents int64) types.Money {
	t.Helper()
	m, err := types.FromCents(cents)
	if err != nil {
		t.Fatalf("FromCents(%d): %v", cents, err)
	}
	return m
}

// --- tests -------------------------------------------------------------------

// Test 1: 10 concurrent goroutines submit the same idempotency key.
// Exactly one transfer should be applied; all return the same transfer_id.
func TestSameKeyConcurrentProducesOneTransfer(t *testing.T) {
	svc, alice, bob := setup(t)
	ctx := context.Background()

	key := mustKey(t, fmt.Sprintf("test-%s", uuid.New()))
	amount := mustMoney(t, 1000)

	type result struct {
		res types.TransferResult
		err error
	}

	results := make([]result, 10)
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := types.TransferRequest{
				IdempotencyKey: key,
				FromAccount:    alice,
				ToAccount:      bob,
				Amount:         amount,
				TransferID:     types.NewTransferID(),
			}
			res, err := svc.Transfer(ctx, req)
			results[i] = result{res, err}
		}(i)
	}
	wg.Wait()

	// All 10 calls must succeed
	for i, r := range results {
		if r.err != nil {
			t.Errorf("goroutine %d: unexpected error: %v", i, r.err)
		}
	}

	// All results must reference the same transfer_id
	ids := make(map[types.TransferID]struct{})
	for _, r := range results {
		if r.err == nil {
			ids[r.res.TransferID] = struct{}{}
		}
	}
	if len(ids) != 1 {
		t.Errorf("expected exactly 1 unique transfer_id, got %d", len(ids))
	}

	// Alice should have lost exactly 1000 cents — not 10 000
	balance, err := svc.GetBalance(ctx, alice)
	if err != nil {
		t.Fatalf("GetBalance: %v", err)
	}
	if balance != 9000 {
		t.Errorf("alice balance = %d, want 9000", balance)
	}
}

// Test 2: a transfer for more than the account balance is rejected with
// InsufficientFunds; the balance must be unchanged.
func TestTransferExceedingBalanceIsRejected(t *testing.T) {
	svc, alice, _ := setup(t)
	ctx := context.Background()

	_, err := svc.Transfer(ctx, types.TransferRequest{
		IdempotencyKey: mustKey(t, fmt.Sprintf("test-%s", uuid.New())),
		FromAccount:    alice,
		ToAccount:      types.AccountID(uuid.New()), // target doesn't matter
		Amount:         mustMoney(t, 99_999),        // more than 10 000
		TransferID:     types.NewTransferID(),
	})

	if !ledgererrors.IsInsufficientFunds(err) {
		t.Fatalf("expected InsufficientFunds, got %v", err)
	}

	balance, err := svc.GetBalance(ctx, alice)
	if err != nil {
		t.Fatalf("GetBalance: %v", err)
	}
	if balance != 10_000 {
		t.Errorf("alice balance = %d, want 10000 (unchanged)", balance)
	}
}

// Test 3: 5 sequential transfers of 1000 cents each.
// Total moved = 5000. Alice ends at 5000, Bob at 5000.
// The sum of all balances must be conserved.
func TestSequentialTransfersMaintainBalanceInvariant(t *testing.T) {
	svc, alice, bob := setup(t)
	ctx := context.Background()

	for i := range 5 {
		_, err := svc.Transfer(ctx, types.TransferRequest{
			IdempotencyKey: mustKey(t, fmt.Sprintf("seq-%d", i)),
			FromAccount:    alice,
			ToAccount:      bob,
			Amount:         mustMoney(t, 1000),
			TransferID:     types.NewTransferID(),
		})
		if err != nil {
			t.Fatalf("transfer %d: %v", i, err)
		}
	}

	aliceBal, err := svc.GetBalance(ctx, alice)
	if err != nil {
		t.Fatalf("GetBalance alice: %v", err)
	}
	bobBal, err := svc.GetBalance(ctx, bob)
	if err != nil {
		t.Fatalf("GetBalance bob: %v", err)
	}

	if aliceBal != 5_000 {
		t.Errorf("alice = %d, want 5000", aliceBal)
	}
	if bobBal != 5_000 {
		t.Errorf("bob = %d, want 5000", bobBal)
	}
	// The system is closed: total balance must never change
	if aliceBal+bobBal != 10_000 {
		t.Errorf("total balance = %d, want 10000", aliceBal+bobBal)
	}
}

// Ensure unused imports don't cause build failures in the test file
var _ pgx.Tx
