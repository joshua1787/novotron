package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestNewPoolRequiresAppRole(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := NewPool(ctx, "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable")
	if err == nil {
		t.Fatal("NewPool accepted a non-app database role")
	}
}

func TestTxAppliesTenantContext(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminConn, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()

	if err := adminConn.PingContext(ctx); err != nil {
		t.Skipf("admin database unavailable: %v", err)
	}

	var migrated bool
	if err := adminConn.QueryRowContext(ctx, `
		SELECT to_regclass('public.bills') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check RLS migration state: %v", err)
	}
	if !migrated {
		t.Skip("RLS tenant policy migration is not applied")
	}

	cleanupRLSFixtures(t, ctx, adminConn)
	defer cleanupRLSFixtures(t, ctx, adminConn)
	seedRLSFixtures(t, ctx, adminConn)

	database, err := Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	err = database.Tx(ContextWithTenant(ctx, rlsOrgA), func(txCtx context.Context, tx pgx.Tx) error {
		if got, ok := TenantFromContext(txCtx); !ok || got != rlsOrgA {
			return fmt.Errorf("tenant context = %q, %t; want %q, true", got, ok, rlsOrgA)
		}

		var visibleBills int
		if err := tx.QueryRow(txCtx, `SELECT count(*) FROM bills`).Scan(&visibleBills); err != nil {
			return fmt.Errorf("count visible bills: %w", err)
		}
		if visibleBills != 1 {
			return fmt.Errorf("visible bill count = %d, want 1", visibleBills)
		}

		var orgBBills int
		if err := tx.QueryRow(txCtx, `SELECT count(*) FROM bills WHERE org_id = $1`, rlsOrgB).Scan(&orgBBills); err != nil {
			return fmt.Errorf("count org B bills from org A context: %w", err)
		}
		if orgBBills != 0 {
			return fmt.Errorf("org B bill count from org A context = %d, want 0", orgBBills)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("Tx with tenant context: %v", err)
	}
}
