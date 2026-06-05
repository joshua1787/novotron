package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const appDatabaseRole = "novotron_app"

// DB owns the runtime pgx pool and transaction helpers.
type DB struct {
	pool *pgxpool.Pool
}

// TxFunc is executed inside a database transaction.
type TxFunc func(ctx context.Context, tx pgx.Tx) error

// Open creates a runtime database handle backed by a pgx pool.
func Open(ctx context.Context, databaseURL string) (*DB, error) {
	pool, err := NewPool(ctx, databaseURL)
	if err != nil {
		return nil, err
	}

	return NewDB(pool), nil
}

// NewDB wraps an existing pgx pool.
func NewDB(pool *pgxpool.Pool) *DB {
	return &DB{pool: pool}
}

// NewPool creates a pgx pool for the runtime application role.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	databaseURL = strings.TrimSpace(databaseURL)
	if databaseURL == "" {
		return nil, fmt.Errorf("database URL is required")
	}

	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	if cfg.ConnConfig.User != appDatabaseRole {
		return nil, fmt.Errorf("database URL must connect as %s, got %q", appDatabaseRole, cfg.ConnConfig.User)
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return pool, nil
}

// Pool returns the underlying pgx pool.
func (db *DB) Pool() *pgxpool.Pool {
	if db == nil {
		return nil
	}

	return db.pool
}

// Close closes the underlying pgx pool.
func (db *DB) Close() {
	if db == nil || db.pool == nil {
		return
	}

	db.pool.Close()
}

// Tx executes fn in a transaction and applies tenant context when present.
func (db *DB) Tx(ctx context.Context, fn TxFunc) error {
	if db == nil || db.pool == nil {
		return fmt.Errorf("database pool is nil")
	}
	if fn == nil {
		return fmt.Errorf("transaction function is nil")
	}

	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}

	txCtx := ctx
	if orgID, ok := TenantFromContext(ctx); ok {
		txCtx, err = WithTenant(ctx, tx, orgID)
		if err != nil {
			return rollbackAfterError(ctx, tx, err)
		}
	}

	if err := fn(txCtx, tx); err != nil {
		return rollbackAfterError(ctx, tx, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

func rollbackAfterError(ctx context.Context, tx pgx.Tx, cause error) error {
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return fmt.Errorf("%w; rollback transaction: %v", cause, err)
	}

	return cause
}
