package audit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestAuditEventsAreAppendOnly(t *testing.T) {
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
	if !auditSchemaReady(t, ctx, conn) {
		t.Skip("audit schema is not migrated")
	}

	orgID := randomAuditUUID(t)
	cleanupAuditFixture(t, ctx, conn, orgID)
	defer cleanupAuditFixture(t, ctx, conn, orgID)

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Audit Immutability Org', '29ABCDE1234F1A1')
	`, orgID); err != nil {
		t.Fatalf("seed audit org: %v", err)
	}

	var auditID string
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO audit_events (org_id, action, target_type, target_id, before, after, request_id)
		VALUES ($1, 'audit.test', 'organization', $1, '{}'::jsonb, '{"name":"Audit Immutability Org"}'::jsonb, 'audit-immutability-test')
		RETURNING id::text
	`, orgID).Scan(&auditID); err != nil {
		t.Fatalf("seed audit event: %v", err)
	}

	if _, err := conn.ExecContext(ctx, `UPDATE audit_events SET action = 'audit.changed' WHERE id = $1`, auditID); err == nil {
		t.Fatal("UPDATE audit_events succeeded, want blocked append-only mutation")
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM audit_events WHERE id = $1`, auditID); err == nil {
		t.Fatal("DELETE audit_events succeeded, want blocked append-only mutation")
	}

	var count int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM audit_events WHERE id = $1`, auditID).Scan(&count); err != nil {
		t.Fatalf("count audit event after blocked mutations: %v", err)
	}
	if count != 1 {
		t.Fatalf("audit row count after blocked mutations = %d, want 1", count)
	}
}

func auditSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.audit_events') IS NOT NULL
			AND to_regprocedure('public.audit_events_prevent_mutation()') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check audit schema state: %v", err)
	}

	return migrated
}

func cleanupAuditFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin audit cleanup: %v", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, `SET LOCAL app.audit_maintenance = 'on'`); err != nil {
		t.Fatalf("enable audit cleanup: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM audit_events WHERE org_id = $1`, orgID); err != nil {
		t.Fatalf("delete audit events: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, orgID); err != nil {
		t.Fatalf("delete audit org: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit audit cleanup: %v", err)
	}
}

func randomAuditUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("read random uuid bytes: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
