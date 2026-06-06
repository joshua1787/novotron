package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"novotron/backend/internal/db"
)

const (
	defaultSchedulerInterval = time.Minute

	ensureEventPartitionJobKind = "maintenance.ensure_event_partition"
)

type Scheduler struct {
	pool     *pgxpool.Pool
	logger   *slog.Logger
	interval time.Duration
	orgID    string
	now      func() time.Time
}

type scheduledJobRun struct {
	JobKey      string
	ScopeKey    string
	WindowStart time.Time
	JobKind     string
	JobID       int64
}

func newScheduler(pool *pgxpool.Pool, logger *slog.Logger) *Scheduler {
	if logger == nil {
		logger = slog.Default()
	}

	return &Scheduler{
		pool:     pool,
		logger:   logger,
		interval: defaultSchedulerInterval,
		now:      time.Now,
	}
}

func (s *Scheduler) Run(ctx context.Context) {
	if s == nil {
		return
	}

	s.enqueueAndLog(ctx)

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.enqueueAndLog(ctx)
		}
	}
}

func (s *Scheduler) enqueueAndLog(ctx context.Context) {
	count, err := s.EnqueueDue(ctx, s.currentTime())
	if err != nil {
		s.logger.WarnContext(ctx, "scheduler_enqueue_failed", "error", err)
		return
	}
	if count > 0 {
		s.logger.InfoContext(ctx, "scheduler_enqueued_jobs", "count", count)
	}
}

func (s *Scheduler) EnqueueDue(ctx context.Context, reference time.Time) (int, error) {
	if s == nil || s.pool == nil {
		return 0, fmt.Errorf("scheduler database pool is nil")
	}
	if reference.IsZero() {
		reference = s.currentTime()
	}

	query := `
		SELECT job_key, scope_key, window_start, job_kind, job_id
		FROM enqueue_due_scheduled_jobs($1)
		UNION ALL
		SELECT job_key, scope_key, window_start, job_kind, job_id
		FROM enqueue_due_backup_jobs($1)
		UNION ALL
		SELECT job_key, scope_key, window_start, job_kind, job_id
		FROM enqueue_due_dpdp_jobs($1)
	`
	args := []any{reference.UTC()}
	if strings.TrimSpace(s.orgID) != "" {
		query = `
			SELECT job_key, scope_key, window_start, job_kind, job_id
			FROM enqueue_due_scheduled_jobs_for_org($1, $2::uuid)
			UNION ALL
			SELECT job_key, scope_key, window_start, job_kind, job_id
			FROM enqueue_due_dpdp_jobs_for_org($1, $2::uuid)
		`
		args = append(args, strings.TrimSpace(s.orgID))
	}

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("enqueue due scheduled jobs: %w", err)
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var run scheduledJobRun
		if err := rows.Scan(&run.JobKey, &run.ScopeKey, &run.WindowStart, &run.JobKind, &run.JobID); err != nil {
			return 0, fmt.Errorf("scan scheduled job run: %w", err)
		}
		count++
		s.logger.InfoContext(ctx, "scheduled_job_enqueued",
			"job_id", run.JobID,
			"job_key", run.JobKey,
			"scope_key", run.ScopeKey,
			"window_start", run.WindowStart,
			"kind", run.JobKind,
		)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate scheduled job runs: %w", err)
	}

	return count, nil
}

func (s *Scheduler) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}

	return time.Now().UTC()
}

func registerSchedulerMaintenance(registry Registry, database *db.DB) Registry {
	if registry == nil {
		registry = Registry{}
	}

	registry[ensureEventPartitionJobKind] = func(ctx context.Context, job Job) error {
		return handleEnsureEventPartitionJob(ctx, database, job.Payload)
	}

	return registry
}

func handleEnsureEventPartitionJob(ctx context.Context, database *db.DB, payload []byte) error {
	if database == nil || database.Pool() == nil {
		return fmt.Errorf("partition maintenance database is not configured")
	}

	var message struct {
		MonthStart string `json:"month_start"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode partition job payload: %w", err)
	}
	monthStart := strings.TrimSpace(message.MonthStart)
	if monthStart == "" {
		return fmt.Errorf("partition job month_start is required")
	}
	if _, err := time.Parse(time.DateOnly, monthStart); err != nil {
		return fmt.Errorf("partition job month_start must be YYYY-MM-DD: %w", err)
	}

	var partitionName string
	if err := database.Pool().QueryRow(ctx, `SELECT ensure_event_partition($1::date)::text`, monthStart).Scan(&partitionName); err != nil {
		return fmt.Errorf("ensure event partition: %w", err)
	}

	return nil
}
