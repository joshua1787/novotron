package tasks

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	"novotron/backend/internal/storage"
)

func TestTaskLifecycleAlertToCompleteAndManagerOutletScope(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
	if !taskLifecycleSchemaReady(t, ctx, adminConn) {
		t.Skip("task lifecycle schema is not migrated")
	}

	fixture := seedTaskLifecycleFixture(t, ctx, adminConn)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	presigner := &fakeTaskPresigner{}
	service := NewService(database, presigner)
	manager := auth.Principal{
		UserID: fixture.ManagerUserID,
		OrgID:  fixture.OrgID,
		Role:   auth.RoleManager,
	}

	dueAt := time.Date(2026, time.June, 7, 10, 0, 0, 0, time.UTC)
	response, err := service.CreateTask(ctx, manager, CreateTaskRequest{
		OutletID:        fixture.OutletAID,
		AlertID:         &fixture.AlertAID,
		AssigneeStaffID: fixture.StaffAID,
		Title:           "Verify cash drawer",
		Detail:          "Check cash against the alert evidence.",
		DueAt:           dueAt,
		Attachment: &TaskAttachmentRequest{
			Filename:    "cash drawer.jpg",
			ContentType: "image/jpeg",
		},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if response.Task.AlertID == nil || *response.Task.AlertID != fixture.AlertAID {
		t.Fatalf("created task alert_id = %v, want %s", response.Task.AlertID, fixture.AlertAID)
	}
	if response.Task.Status != "OPEN" || response.Task.AssigneeStaffID != fixture.StaffAID {
		t.Fatalf("created task = %+v", response.Task)
	}
	if response.Task.DueAt == nil || !response.Task.DueAt.Equal(dueAt) {
		t.Fatalf("created due_at = %v, want %s", response.Task.DueAt, dueAt)
	}
	if response.Upload == nil || response.Upload.URL == "" {
		t.Fatalf("upload = %+v, want presigned upload", response.Upload)
	}
	if response.Task.Attachment == nil || response.Task.Attachment.Filename != "cash_drawer.jpg" {
		t.Fatalf("attachment = %+v", response.Task.Attachment)
	}
	if !strings.Contains(response.Task.Attachment.ObjectKey, "/tasks/"+response.Task.ID+"/cash_drawer.jpg") {
		t.Fatalf("attachment object key = %q", response.Task.Attachment.ObjectKey)
	}
	if presigner.lastObjectKey != response.Task.Attachment.ObjectKey || presigner.lastContentType != "image/jpeg" {
		t.Fatalf("presigner saw key/type = %q/%q", presigner.lastObjectKey, presigner.lastContentType)
	}

	list, err := service.ListTasks(ctx, manager, ListTasksRequest{OutletID: fixture.OutletAID, Status: "open"})
	if err != nil {
		t.Fatalf("ListTasks outlet A: %v", err)
	}
	if len(list.Tasks) != 1 || list.Tasks[0].ID != response.Task.ID {
		t.Fatalf("outlet A tasks = %+v, want created task only", list.Tasks)
	}
	allVisible, err := service.ListTasks(ctx, manager, ListTasksRequest{})
	if err != nil {
		t.Fatalf("ListTasks all visible: %v", err)
	}
	if len(allVisible.Tasks) != 1 || allVisible.Tasks[0].OutletID != fixture.OutletAID {
		t.Fatalf("manager visible tasks = %+v, want only outlet A", allVisible.Tasks)
	}
	if _, err := service.ListTasks(ctx, manager, ListTasksRequest{OutletID: fixture.OutletBID}); !errors.Is(err, ErrTaskForbidden) {
		t.Fatalf("ListTasks outlet B error = %v, want ErrTaskForbidden", err)
	}

	completed, err := service.CompleteTask(ctx, manager, response.Task.ID)
	if err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
	if completed.Status != "DONE" || completed.CompletedAt == nil {
		t.Fatalf("completed task = %+v", completed)
	}
	assertTaskLifecycleAlertResolved(t, ctx, adminConn, fixture.AlertAID)
	if _, err := service.CompleteTask(ctx, manager, response.Task.ID); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("second CompleteTask error = %v, want ErrTaskConflict", err)
	}

	standalone, err := service.CreateTask(ctx, manager, CreateTaskRequest{
		OutletID:        fixture.OutletAID,
		AssigneeStaffID: fixture.StaffAID,
		Title:           "Count stock",
		Detail:          "Count closing stock for the manager log.",
	})
	if err != nil {
		t.Fatalf("CreateTask standalone: %v", err)
	}
	cancelled, err := service.CancelTask(ctx, manager, standalone.Task.ID)
	if err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	if cancelled.Status != "CANCELLED" {
		t.Fatalf("cancelled status = %q", cancelled.Status)
	}
	if _, err := service.CancelTask(ctx, manager, standalone.Task.ID); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("second CancelTask error = %v, want ErrTaskConflict", err)
	}
}

type taskLifecycleFixture struct {
	OrgID         string
	OutletAID     string
	OutletBID     string
	ManagerUserID string
	StaffAID      string
	StaffBID      string
	AlertAID      string
}

type fakeTaskPresigner struct {
	lastObjectKey   string
	lastContentType string
}

func (f *fakeTaskPresigner) PresignPutObject(ctx context.Context, objectKey string, contentType string, expires time.Duration) (storage.PresignedPutObject, error) {
	if err := ctx.Err(); err != nil {
		return storage.PresignedPutObject{}, err
	}
	f.lastObjectKey = objectKey
	f.lastContentType = contentType

	return storage.PresignedPutObject{
		URL:       "http://minio.test/" + objectKey,
		ExpiresAt: time.Date(2026, time.June, 6, 10, 15, 0, 0, time.UTC),
		Headers: map[string]string{
			"Content-Type": contentType,
		},
	}, nil
}

func taskLifecycleSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.tasks') IS NOT NULL
			AND to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.user_outlet_access') IS NOT NULL
			AND EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = 'tasks'
				  AND column_name = 'attachment_object_key'
			)
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check task lifecycle schema state: %v", err)
	}

	return migrated
}

func seedTaskLifecycleFixture(t *testing.T, ctx context.Context, conn *sql.DB) taskLifecycleFixture {
	t.Helper()

	fixture := taskLifecycleFixture{
		OrgID:         randomTaskTestUUID(t),
		OutletAID:     randomTaskTestUUID(t),
		OutletBID:     randomTaskTestUUID(t),
		ManagerUserID: randomTaskTestUUID(t),
		StaffAID:      randomTaskTestUUID(t),
		StaffBID:      randomTaskTestUUID(t),
		AlertAID:      randomTaskTestUUID(t),
	}

	execTaskSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Task Lifecycle Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execTaskSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES
			($1, $3, 'Task Lifecycle Outlet A', 'Bengaluru', '29ABCDE1234F1Z5', 'KA'),
			($2, $3, 'Task Lifecycle Outlet B', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletAID, fixture.OutletBID, fixture.OrgID)
	execTaskSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES ($1, $2, 'MANAGER', $3, 'hashed-password', 'ACTIVE')
	`, fixture.ManagerUserID, fixture.OrgID, "manager-"+fixture.ManagerUserID+"@example.test")
	execTaskSQL(t, ctx, conn, `
		INSERT INTO user_outlet_access (org_id, user_id, outlet_id, role)
		VALUES ($1, $2, $3, 'MANAGER')
	`, fixture.OrgID, fixture.ManagerUserID, fixture.OutletAID)
	execTaskSQL(t, ctx, conn, `
		INSERT INTO staff (
			id,
			org_id,
			current_outlet_id,
			role,
			display_name,
			pin_hash,
			status,
			consent_given_at
		)
		VALUES
			($1, $3, $4, 'MANAGER', 'Outlet A Manager', 'hashed-pin-a', 'ACTIVE', now()),
			($2, $3, $5, 'MANAGER', 'Outlet B Manager', 'hashed-pin-b', 'ACTIVE', now())
	`, fixture.StaffAID, fixture.StaffBID, fixture.OrgID, fixture.OutletAID, fixture.OutletBID)
	execTaskSQL(t, ctx, conn, `
		INSERT INTO alerts (
			id,
			org_id,
			outlet_id,
			rule_key,
			severity,
			staff_id,
			summary_text,
			evidence
		)
		VALUES ($1, $2, $3, 'post_payment_edit', 'high', $4, 'Post-payment edit detected.', '{"count":1}'::jsonb)
	`, fixture.AlertAID, fixture.OrgID, fixture.OutletAID, fixture.StaffAID)
	execTaskSQL(t, ctx, conn, `
		INSERT INTO tasks (
			org_id,
			outlet_id,
			assignee_staff_id,
			title,
			detail
		)
		VALUES ($1, $2, $3, 'Hidden outlet task', 'The outlet B task must stay hidden.')
	`, fixture.OrgID, fixture.OutletBID, fixture.StaffBID)

	return fixture
}

func assertTaskLifecycleAlertResolved(t *testing.T, ctx context.Context, conn *sql.DB, alertID string) {
	t.Helper()

	var status string
	var reviewedAt time.Time
	if err := conn.QueryRowContext(ctx, `
		SELECT status, reviewed_at
		FROM alerts
		WHERE id = $1
	`, alertID).Scan(&status, &reviewedAt); err != nil {
		t.Fatalf("load source alert: %v", err)
	}
	if status != "RESOLVED" || reviewedAt.IsZero() {
		t.Fatalf("source alert status/reviewed_at = %q/%s", status, reviewedAt)
	}
}

func execTaskSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec task SQL: %v", err)
	}
}

func randomTaskTestUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
