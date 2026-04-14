package errors

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
)

// LedgerError is the typed error enum for the ledger service,
// mirroring Rust's LedgerError variants exactly.
type LedgerError struct {
	kind    ledgerErrorKind
	message string
}

type ledgerErrorKind int

const (
	kindInsufficientFunds ledgerErrorKind = iota
	kindDuplicateKey
	kindInvalidAmount
	kindInvalidIdempotencyKey
	kindAccountNotFound
	kindTransferNotFound
	kindDatabase
	kindSerialization
)

func (e *LedgerError) Error() string { return e.message }

// Constructors — one per Rust variant.

func InsufficientFunds(accountID uuid.UUID) *LedgerError {
	return &LedgerError{
		kind:    kindInsufficientFunds,
		message: fmt.Sprintf("insufficient funds in account %s", accountID),
	}
}

func DuplicateKey() *LedgerError {
	return &LedgerError{
		kind:    kindDuplicateKey,
		message: "duplicate idempotency key - request already processed",
	}
}

func InvalidAmount() *LedgerError {
	return &LedgerError{
		kind:    kindInvalidAmount,
		message: "invalid amount: must be a positive number of cents",
	}
}

func InvalidIdempotencyKey() *LedgerError {
	return &LedgerError{
		kind:    kindInvalidIdempotencyKey,
		message: "invalid idempotency key: must be 1 to 255 characters",
	}
}

func AccountNotFound(id uuid.UUID) *LedgerError {
	return &LedgerError{
		kind:    kindAccountNotFound,
		message: fmt.Sprintf("account not found: %s", id),
	}
}

func TransferNotFound(id uuid.UUID) *LedgerError {
	return &LedgerError{
		kind:    kindTransferNotFound,
		message: fmt.Sprintf("transfer not found: %s", id),
	}
}

func Database(err error) *LedgerError {
	return &LedgerError{
		kind:    kindDatabase,
		message: fmt.Sprintf("database error: %s", err),
	}
}

func Serialization(err error) *LedgerError {
	return &LedgerError{
		kind:    kindSerialization,
		message: fmt.Sprintf("serialization error: %s", err),
	}
}

// Is* helpers for callers to distinguish variants without a type switch.

func IsInsufficientFunds(err error) bool { return isKind(err, kindInsufficientFunds) }
func IsDuplicateKey(err error) bool      { return isKind(err, kindDuplicateKey) }
func IsAccountNotFound(err error) bool   { return isKind(err, kindAccountNotFound) }
func IsTransferNotFound(err error) bool  { return isKind(err, kindTransferNotFound) }

func isKind(err error, k ledgerErrorKind) bool {
	var le *LedgerError
	return errors.As(err, &le) && le.kind == k
}

// HTTPStatus maps each variant to its HTTP status code, matching the Rust
// IntoResponse impl exactly.
func HTTPStatus(err error) int {
	var le *LedgerError
	if !errors.As(err, &le) {
		return http.StatusInternalServerError
	}
	switch le.kind {
	case kindInsufficientFunds:
		return http.StatusUnprocessableEntity
	case kindDuplicateKey:
		// 200 — idempotent replay is not an error
		return http.StatusOK
	case kindInvalidAmount, kindInvalidIdempotencyKey:
		return http.StatusBadRequest
	case kindAccountNotFound, kindTransferNotFound:
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}
