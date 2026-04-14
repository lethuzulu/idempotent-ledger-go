package types

import (
	"fmt"

	"github.com/google/uuid"
)

// AccountID is a newtype over UUID, matching Rust's AccountId.
type AccountID uuid.UUID

func (a AccountID) String() string { return uuid.UUID(a).String() }

// TransferID is a newtype over UUID, matching Rust's TransferId.
type TransferID uuid.UUID

func (t TransferID) String() string { return uuid.UUID(t).String() }

// NewTransferID generates a fresh random transfer ID.
func NewTransferID() TransferID { return TransferID(uuid.New()) }

// IdempotencyKey is a validated non-empty string of at most 255 characters,
// matching the Rust IdempotencyKey newtype.
type IdempotencyKey struct {
	value string
}

func NewIdempotencyKey(s string) (IdempotencyKey, error) {
	if len(s) == 0 || len(s) > 255 {
		return IdempotencyKey{}, fmt.Errorf("idempotency key must be 1 to 255 characters")
	}
	return IdempotencyKey{value: s}, nil
}

func (k IdempotencyKey) String() string { return k.value }

// Money is an integer number of cents/pence. Always positive.
type Money struct {
	cents int64
}

func FromCents(cents int64) (Money, error) {
	if cents <= 0 {
		return Money{}, fmt.Errorf("amount must be a positive number of cents")
	}
	return Money{cents: cents}, nil
}

func (m Money) Cents() int64 { return m.cents }

// TransferRequest is the decoded JSON body for POST /transfers.
type TransferRequest struct {
	IdempotencyKey IdempotencyKey
	FromAccount    AccountID
	ToAccount      AccountID
	Amount         Money
	TransferID     TransferID
}

// TransferResult is returned by the service and serialised as the HTTP response.
type TransferResult struct {
	TransferID  TransferID `json:"transfer_id"`
	FromAccount AccountID  `json:"from_account"`
	ToAccount   AccountID  `json:"to_account"`
	Amount      int64      `json:"amount"`
}
