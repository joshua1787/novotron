package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRequireAdminDatabaseRole(t *testing.T) {
	if err := requireAdminDatabaseRole("postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable"); err != nil {
		t.Fatalf("requireAdminDatabaseRole admin: %v", err)
	}

	err := requireAdminDatabaseRole("postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable")
	if err == nil {
		t.Fatal("requireAdminDatabaseRole accepted app role")
	}
	if !strings.Contains(err.Error(), "novotron_admin") {
		t.Fatalf("error = %q, want admin role detail", err)
	}
}

func TestRunRejectsNonAdminDatabaseURLBeforeConnecting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	t.Setenv("DATABASE_URL", "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable")

	var output bytes.Buffer
	err := run(ctx, nil, &output)
	if err == nil {
		t.Fatal("run accepted non-admin DATABASE_URL")
	}
	if !strings.Contains(err.Error(), "novotron_admin") {
		t.Fatalf("error = %q, want admin role detail", err)
	}
}

func TestRunRejectsUnexpectedArg(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var output bytes.Buffer
	err := run(ctx, []string{"extra"}, &output)
	if err == nil {
		t.Fatal("run accepted unexpected argument")
	}
	if !strings.Contains(err.Error(), "unexpected argument") {
		t.Fatalf("error = %q, want unexpected argument", err)
	}
	if !strings.Contains(output.String(), "usage: seed-demo") {
		t.Fatalf("output = %q, want usage", output.String())
	}
}

func TestRunRejectsInvalidBusinessDateBeforeConnecting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var output bytes.Buffer
	err := run(ctx, []string{
		"-database-url", "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"-business-date", "06-06-2026",
	}, &output)
	if err == nil {
		t.Fatal("run accepted invalid business date")
	}
	if !strings.Contains(err.Error(), "parse -business-date") {
		t.Fatalf("error = %q, want parse detail", err)
	}
}

func TestSeedDemoIntegrationIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, dsn := openSeedIntegrationDB(t, ctx)
	defer func() {
		_ = db.Close()
	}()

	runs := [][]string{
		nil,
		{
			"-database-url", dsn,
			"-business-date", defaultDemoDate,
		},
	}
	for i, args := range runs {
		var output bytes.Buffer
		err := run(ctx, args, &output)
		if err != nil {
			t.Fatalf("seed demo run %d: %v", i+1, err)
		}
		if !strings.Contains(output.String(), "owner@demo.novotron.ai") {
			t.Fatalf("seed output = %q, want owner login", output.String())
		}
	}

	assertSeedCount(t, ctx, db, "demo org", 1, `SELECT count(*) FROM organizations WHERE id = $1`, ids.Org)
	assertSeedCount(t, ctx, db, "demo outlet", 1, `SELECT count(*) FROM outlets WHERE id = $1`, ids.Outlet)
	assertSeedCount(t, ctx, db, "demo device", 1, `SELECT count(*) FROM devices WHERE id = $1 AND org_id = $2 AND status = 'ACTIVE'`, ids.Device, ids.Org)
	assertSeedCount(t, ctx, db, "demo staff", 3, `SELECT count(*) FROM staff WHERE org_id = $1 AND id = ANY($2::uuid[])`, ids.Org, seedUUIDArray(ids.ManagerStaff, ids.CashierStaff, ids.PeerStaff))
	assertSeedCount(t, ctx, db, "demo staff history", 3, `SELECT count(*) FROM staff_outlet_history WHERE org_id = $1 AND id = ANY($2::uuid[])`, ids.Org, seedUUIDArray(ids.ManagerStaffHistory, ids.CashierStaffHistory, ids.PeerStaffHistory))
	assertSeedCount(t, ctx, db, "demo menu", 4, `SELECT count(*) FROM menu_items WHERE org_id = $1 AND outlet_id = $2`, ids.Org, ids.Outlet)
	assertSeedCount(t, ctx, db, "demo bills", 11, `SELECT count(*) FROM bills WHERE org_id = $1 AND outlet_id = $2`, ids.Org, ids.Outlet)
	assertSeedCount(t, ctx, db, "demo paid bills", 8, `SELECT count(*) FROM bills WHERE org_id = $1 AND status = 'PAID'`, ids.Org)
	assertSeedCount(t, ctx, db, "demo cancellations", 3, `SELECT count(*) FROM bills WHERE org_id = $1 AND status = 'CANCELLED'`, ids.Org)
	assertSeedCount(t, ctx, db, "demo post-payment edit", 1, `SELECT count(*) FROM bills WHERE org_id = $1 AND edited_after_payment`, ids.Org)
	assertSeedCount(t, ctx, db, "demo sync evidence keys", 3, `SELECT count(*) FROM event_idempotency_keys WHERE org_id = $1 AND event_id = ANY($2::uuid[])`, ids.Org, seedUUIDArray(
		"92000000-0000-4000-8000-000000000401",
		"92000000-0000-4000-8000-000000000402",
		"92000000-0000-4000-8000-000000000403",
	))
	assertSeedCount(t, ctx, db, "demo alerts", 3, `SELECT count(*) FROM alerts WHERE org_id = $1 AND outlet_id = $2 AND id = ANY($3::uuid[])`, ids.Org, ids.Outlet, seedUUIDArray(
		"92000000-0000-4000-8000-000000000501",
		"92000000-0000-4000-8000-000000000502",
		"92000000-0000-4000-8000-000000000503",
	))
	assertSeedCount(t, ctx, db, "demo alert evidence", 3, `SELECT count(*) FROM alert_evidence_events WHERE org_id = $1 AND alert_id = ANY($2::uuid[])`, ids.Org, seedUUIDArray(
		"92000000-0000-4000-8000-000000000501",
		"92000000-0000-4000-8000-000000000502",
		"92000000-0000-4000-8000-000000000503",
	))
	assertSeedCount(t, ctx, db, "demo done task", 1, `SELECT count(*) FROM tasks WHERE org_id = $1 AND status = 'DONE'`, ids.Org)
	assertSeedCount(t, ctx, db, "demo digest", 1, `SELECT count(*) FROM daily_digests WHERE org_id = $1 AND outlet_id = $2 AND business_date = DATE '2026-06-06'`, ids.Org, ids.Outlet)
	assertSeedCount(t, ctx, db, "demo digest notification", 1, `SELECT count(*) FROM notification_deliveries WHERE org_id = $1 AND kind = 'DIGEST' AND source_digest_id = $2`, ids.Org, ids.Digest)
}

func openSeedIntegrationDB(t *testing.T, ctx context.Context) (*sql.DB, string) {
	t.Helper()

	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	if err := requireAdminDatabaseRole(dsn); err != nil {
		t.Skipf("DATABASE_URL is not an admin database URL: %v", err)
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		t.Skipf("database unavailable: %v", err)
	}

	var migrated bool
	if err := db.QueryRowContext(ctx, `
		SELECT to_regclass('public.organizations') IS NOT NULL
			AND to_regclass('public.outlets') IS NOT NULL
			AND to_regclass('public.staff') IS NOT NULL
			AND to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.daily_digests') IS NOT NULL
			AND to_regclass('public.notification_deliveries') IS NOT NULL
	`).Scan(&migrated); err != nil {
		_ = db.Close()
		t.Skipf("cannot inspect database schema: %v", err)
	}
	if !migrated {
		_ = db.Close()
		t.Skip("database schema is not migrated")
	}

	return db, dsn
}

func assertSeedCount(t *testing.T, ctx context.Context, db *sql.DB, label string, want int, query string, args ...any) {
	t.Helper()

	var got int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&got); err != nil {
		t.Fatalf("%s count: %v", label, err)
	}
	if got != want {
		t.Fatalf("%s count = %d, want %d", label, got, want)
	}
}

func seedUUIDArray(ids ...string) string {
	return "{" + strings.Join(ids, ",") + "}"
}
