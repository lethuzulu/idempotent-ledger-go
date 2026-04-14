package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/lethuzulu/idempotent-ledger-go/internal/db"
	ledgererrors "github.com/lethuzulu/idempotent-ledger-go/internal/errors"
	"github.com/lethuzulu/idempotent-ledger-go/internal/ledger"
	"github.com/lethuzulu/idempotent-ledger-go/internal/types"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	databaseURL := mustEnv("DATABASE_URL")

	if err := db.Migrate(databaseURL); err != nil {
		slog.Error("migrations failed", "error", err)
		os.Exit(1)
	}

	database, err := db.New(context.Background(), databaseURL)
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer database.Close()

	svc := ledger.New(database)

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)

	r.Post("/transfers", transferHandler(svc))
	r.Get("/transfers/{id}", getTransferHandler(svc))
	r.Get("/accounts/{id}/balance", balanceHandler(svc))

	addr := ":3000"
	slog.Info("ledger listening", "addr", addr)
	if err := http.ListenAndServe(addr, r); err != nil {
		slog.Error("server error", "error", err)
		os.Exit(1)
	}
}

// --- handlers ----------------------------------------------------------------

func transferHandler(svc *ledger.LedgerService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IdempotencyKey string `json:"idempotency_key"`
			FromAccount    string `json:"from_account"`
			ToAccount      string `json:"to_account"`
			Amount         int64  `json:"amount"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}

		iKey, err := types.NewIdempotencyKey(body.IdempotencyKey)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		fromID, err := uuid.Parse(body.FromAccount)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid from_account UUID")
			return
		}
		toID, err := uuid.Parse(body.ToAccount)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid to_account UUID")
			return
		}
		amount, err := types.FromCents(body.Amount)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}

		req := types.TransferRequest{
			IdempotencyKey: iKey,
			FromAccount:    types.AccountID(fromID),
			ToAccount:      types.AccountID(toID),
			Amount:         amount,
			TransferID:     types.NewTransferID(),
		}

		result, err := svc.Transfer(r.Context(), req)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func getTransferHandler(svc *ledger.LedgerService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid transfer ID")
			return
		}
		result, err := svc.GetTransfer(r.Context(), types.TransferID(id))
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func balanceHandler(svc *ledger.LedgerService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid account ID")
			return
		}
		balance, err := svc.GetBalance(r.Context(), types.AccountID(id))
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"account_id":    id.String(),
			"balance_cents": balance,
		})
	}
}

// --- response helpers --------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// writeServiceError maps a LedgerError to the correct HTTP status, mirroring
// the Rust IntoResponse impl.
func writeServiceError(w http.ResponseWriter, err error) {
	status := ledgererrors.HTTPStatus(err)

	// DuplicateKey is a 200 with a "replayed" body, not an error response
	if ledgererrors.IsDuplicateKey(err) {
		writeJSON(w, http.StatusOK, map[string]bool{"replayed": true})
		return
	}

	// Hide internal details for server errors
	message := err.Error()
	var le *ledgererrors.LedgerError
	if errors.As(err, &le) && status == http.StatusInternalServerError {
		message = "internal server error"
	}

	writeError(w, status, message)
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		slog.Error("required environment variable not set", "key", key)
		os.Exit(1)
	}
	return v
}
