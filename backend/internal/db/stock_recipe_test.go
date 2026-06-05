package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestStockRecipeSchemaSmoke(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Fatalf("close database: %v", err)
		}
	}()

	if err := conn.PingContext(ctx); err != nil {
		t.Skipf("database unavailable: %v", err)
	}

	var migrated bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.stock_events') IS NOT NULL`).Scan(&migrated); err != nil {
		t.Fatalf("check migration state: %v", err)
	}
	if !migrated {
		t.Skip("stock recipe migration is not applied")
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Fatalf("rollback transaction: %v", err)
		}
	}()

	seedStockRecipeSmoke(t, ctx, tx)
	assertRecipeAndStockEventPersisted(t, ctx, tx)
}

func seedStockRecipeSmoke(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	execSmokeSQL(t, ctx, tx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ('17000000-0000-0000-0000-000000000001', 'Stock Recipe Smoke Org', '29ABCDE1234F1Z5')
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES (
			'27000000-0000-0000-0000-000000000001',
			'17000000-0000-0000-0000-000000000001',
			'Stock Recipe Smoke Outlet',
			'Bengaluru',
			'29ABCDE1234F1Z5',
			'KA'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO ingredients (id, org_id, name, unit)
		VALUES (
			'87000000-0000-0000-0000-000000000001',
			'17000000-0000-0000-0000-000000000001',
			'Coffee Beans',
			'g'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO menu_items (
			id,
			org_id,
			outlet_id,
			name,
			price_minor,
			category,
			hsn_sac_code,
			active
		)
		VALUES (
			'88000000-0000-0000-0000-000000000001',
			'17000000-0000-0000-0000-000000000001',
			'27000000-0000-0000-0000-000000000001',
			'Filter Coffee',
			5000,
			'Beverages',
			'996331',
			true
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO recipes (
			id,
			org_id,
			menu_item_id,
			ingredient_id,
			qty_per_unit
		)
		VALUES (
			'89000000-0000-0000-0000-000000000001',
			'17000000-0000-0000-0000-000000000001',
			'88000000-0000-0000-0000-000000000001',
			'87000000-0000-0000-0000-000000000001',
			12.5
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO stock_events (
			id,
			org_id,
			outlet_id,
			ingredient_id,
			type,
			qty,
			ref
		)
		VALUES (
			'8a000000-0000-0000-0000-000000000001',
			'17000000-0000-0000-0000-000000000001',
			'27000000-0000-0000-0000-000000000001',
			'87000000-0000-0000-0000-000000000001',
			'PURCHASE_IN',
			1000,
			'stock-smoke'
		)
	`)
}

func assertRecipeAndStockEventPersisted(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	var recipeCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*)
		FROM recipes r
		JOIN menu_items mi
			ON mi.org_id = r.org_id
			AND mi.id = r.menu_item_id
		JOIN ingredients i
			ON i.org_id = r.org_id
			AND i.id = r.ingredient_id
		WHERE r.org_id = '17000000-0000-0000-0000-000000000001'
	`).Scan(&recipeCount); err != nil {
		t.Fatalf("count recipe joins: %v", err)
	}
	if recipeCount != 1 {
		t.Fatalf("recipe join count = %d, want 1", recipeCount)
	}

	var stockEventCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*)
		FROM stock_events se
		JOIN outlets o
			ON o.org_id = se.org_id
			AND o.id = se.outlet_id
		JOIN ingredients i
			ON i.org_id = se.org_id
			AND i.id = se.ingredient_id
		WHERE se.org_id = '17000000-0000-0000-0000-000000000001'
	`).Scan(&stockEventCount); err != nil {
		t.Fatalf("count stock event joins: %v", err)
	}
	if stockEventCount != 1 {
		t.Fatalf("stock event join count = %d, want 1", stockEventCount)
	}
}
