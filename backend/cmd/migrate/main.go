package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const (
	adminDatabaseRole = "novotron_admin"
	defaultMigrateDir = "backend/migrations"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "migrate: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(output)

	dir := fs.String("dir", defaultMigrateDir, "directory containing goose SQL migrations")
	databaseURL := fs.String("database-url", "", "admin Postgres URL; defaults to DATABASE_URL")

	if err := fs.Parse(args); err != nil {
		return err
	}

	commandArgs := fs.Args()
	if len(commandArgs) != 1 {
		printUsage(output)
		return fmt.Errorf("expected exactly one command: up, down, or status")
	}

	dsn := strings.TrimSpace(*databaseURL)
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if dsn == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}
	if err := requireAdminDatabaseRole(dsn); err != nil {
		return err
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		_ = db.Close()
	}()

	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set goose dialect: %w", err)
	}
	goose.SetLogger(&gooseOutput{writer: output})

	switch commandArgs[0] {
	case "up":
		return goose.UpContext(ctx, db, *dir)
	case "down":
		return goose.DownContext(ctx, db, *dir)
	case "status":
		return goose.StatusContext(ctx, db, *dir)
	default:
		printUsage(output)
		return fmt.Errorf("unknown command %q", commandArgs[0])
	}
}

func requireAdminDatabaseRole(databaseURL string) error {
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	if cfg.User != adminDatabaseRole {
		return fmt.Errorf("DATABASE_URL must connect as %s, got %q", adminDatabaseRole, cfg.User)
	}

	return nil
}

func printUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, "usage: migrate [-dir backend/migrations] [-database-url DATABASE_URL] <up|down|status>")
}

type gooseOutput struct {
	writer io.Writer
}

func (g *gooseOutput) Fatalf(format string, args ...any) {
	_, _ = fmt.Fprintf(g.writer, format+"\n", args...)
}

func (g *gooseOutput) Printf(format string, args ...any) {
	_, _ = fmt.Fprintf(g.writer, format+"\n", args...)
}
