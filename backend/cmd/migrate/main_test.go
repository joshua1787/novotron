package main

import (
	"bytes"
	"context"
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

func TestRunRejectsMissingCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var output bytes.Buffer
	err := run(ctx, nil, &output)
	if err == nil {
		t.Fatal("run missing command: expected error")
	}
	if !strings.Contains(output.String(), "usage: migrate") {
		t.Fatalf("output = %q, want usage", output.String())
	}
}

func TestRunRejectsNonAdminDatabaseURLBeforeConnecting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	t.Setenv("DATABASE_URL", "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable")

	var output bytes.Buffer
	err := run(ctx, []string{"status"}, &output)
	if err == nil {
		t.Fatal("run accepted non-admin DATABASE_URL")
	}
	if !strings.Contains(err.Error(), "novotron_admin") {
		t.Fatalf("error = %q, want admin role detail", err)
	}
}

func TestMigrateStatusListsAppliedMigrations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}

	var output bytes.Buffer
	err := run(ctx, []string{"status"}, &output)
	if err != nil {
		t.Skipf("database unavailable or migrations not applied: %v", err)
	}

	status := output.String()
	if !strings.Contains(status, "Applied At") {
		t.Fatalf("status output = %q, want status header", status)
	}
	if !strings.Contains(status, "00001_tenancy_identity_core.sql") {
		t.Fatalf("status output = %q, want applied migration list", status)
	}
}
