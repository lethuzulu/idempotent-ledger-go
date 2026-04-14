package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Db wraps the connection pool. The pool field is private — callers go
// through the typed query methods, not raw SQL.
type Db struct {
	pool *pgxpool.Pool
}

// New connects to Postgres and returns a Db. The pool is configured with
// a maximum of 10 connections, matching the Rust project's PgPoolOptions.
func New(ctx context.Context, databaseURL string) (*Db, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = 10

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect to database: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return &Db{pool: pool}, nil
}

// Pool returns the underlying pgxpool, used by tests that need to set up
// fixtures directly.
func (d *Db) Pool() *pgxpool.Pool {
	return d.pool
}

// Close releases all pool connections.
func (d *Db) Close() {
	d.pool.Close()
}

// Migrate runs all pending up migrations from the migrations/ directory.
func Migrate(databaseURL string) error {
	// golang-migrate expects the pgx/v5 driver scheme
	pgxURL := "pgx5://" + databaseURL[len("postgres://"):]

	m, err := migrate.New("file://migrations", pgxURL)
	if err != nil {
		return fmt.Errorf("initialise migrator: %w", err)
	}
	defer m.Close()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("run migrations: %w", err)
	}

	slog.Info("migrations applied")
	return nil
}
