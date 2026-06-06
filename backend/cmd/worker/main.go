package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"novotron/backend/internal/ai"
	"novotron/backend/internal/alerts"
	"novotron/backend/internal/backup"
	"novotron/backend/internal/billing"
	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
	"novotron/backend/internal/digest"
	"novotron/backend/internal/dpdp"
	"novotron/backend/internal/gst"
	httplog "novotron/backend/internal/httpx/log"
	"novotron/backend/internal/notifications"
	"novotron/backend/internal/rules"
	"novotron/backend/internal/stock"
	"novotron/backend/internal/synchealth"
)

const (
	workerDatabaseRole  = "novotron_worker"
	defaultPollInterval = time.Second
	defaultRetryBackoff = time.Second
	maxRetryBackoff     = 5 * time.Minute
)

type Job struct {
	ID          int64
	OrgID       pgtype.UUID
	Kind        string
	Payload     []byte
	Attempts    int32
	MaxAttempts int32
}

type Handler func(context.Context, Job) error

type Registry map[string]Handler

func defaultRegistry(projectors ...*billing.Projector) Registry {
	registry := Registry{
		"noop": func(context.Context, Job) error {
			return nil
		},
	}
	for _, projector := range projectors {
		if projector == nil {
			continue
		}
		registry[billing.ProjectEventJobKind] = func(ctx context.Context, job Job) error {
			return projector.ProjectOutboxEvent(ctx, job.Payload)
		}
		break
	}

	return registry
}

func registerBaselineComputer(registry Registry, computer *rules.BaselineComputer) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if computer == nil {
		return registry
	}

	registry[rules.ComputeBaselinesJobKind] = func(ctx context.Context, job Job) error {
		return computer.HandleJob(ctx, job.Payload)
	}

	return registry
}

func registerAlertGenerator(registry Registry, generator *alerts.Generator) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if generator == nil {
		return registry
	}

	registry[alerts.GenerateAlertsJobKind] = func(ctx context.Context, job Job) error {
		return generator.HandleJob(ctx, job.Payload)
	}

	return registry
}

func registerAlertNarrationWorker(registry Registry, worker *alerts.NarrationWorker) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if worker == nil {
		return registry
	}

	registry[alerts.NarrateAlertsJobKind] = func(ctx context.Context, job Job) error {
		return worker.HandleJob(ctx, job.Payload)
	}

	return registry
}

func registerPrecisionReviewer(registry Registry, reviewer *rules.PrecisionReviewer) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if reviewer == nil {
		return registry
	}

	registry[rules.ReviewPrecisionJobKind] = func(ctx context.Context, job Job) error {
		return reviewer.HandleJob(ctx, job.Payload)
	}

	return registry
}

func registerStockVarianceReviewer(registry Registry, reviewer *stock.VarianceReviewer) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if reviewer == nil {
		return registry
	}

	registry[stock.ReviewVarianceJobKind] = func(ctx context.Context, job Job) error {
		return reviewer.HandleJob(ctx, job.Payload)
	}

	return registry
}

func registerDigestSnapshotter(registry Registry, service *digest.Service) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if service == nil {
		return registry
	}

	registry[digest.SnapshotJobKind] = func(ctx context.Context, job Job) error {
		return service.HandleSnapshotJob(ctx, job.Payload)
	}

	return registry
}

func registerNotificationDelivery(registry Registry, service *notifications.Service) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if service == nil {
		return registry
	}

	registry[notifications.DeliverJobKind] = func(ctx context.Context, job Job) error {
		return service.HandleDeliveryJob(ctx, job.Payload)
	}

	return registry
}

func registerGSTIRN(registry Registry, service *gst.Service) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if service == nil {
		return registry
	}

	registry[gst.GenerateIRNJobKind] = func(ctx context.Context, job Job) error {
		return service.HandleGenerateIRNJob(ctx, job.Payload, job.Attempts, job.MaxAttempts)
	}

	return registry
}

func registerSyncHealthMonitor(registry Registry, monitor *synchealth.Monitor) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if monitor == nil {
		return registry
	}

	registry[synchealth.CheckJobKind] = func(ctx context.Context, job Job) error {
		return monitor.HandleJob(ctx, job.Payload)
	}

	return registry
}

func registerBackupService(registry Registry, service *backup.Service) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if service == nil {
		return registry
	}

	registry[backup.TriggerJobKind] = func(ctx context.Context, job Job) error {
		return service.HandleBackupJob(ctx, job.Payload)
	}
	registry[backup.CheckJobKind] = func(ctx context.Context, job Job) error {
		return service.HandleCheckJob(ctx, job.Payload)
	}
	registry[backup.RestoreTestJobKind] = func(ctx context.Context, job Job) error {
		return service.HandleRestoreTestJob(ctx, job.Payload)
	}

	return registry
}

func registerDPDPService(registry Registry, service *dpdp.Service) Registry {
	if registry == nil {
		registry = Registry{}
	}
	if service == nil {
		return registry
	}

	registry[dpdp.RetentionJobKind] = func(ctx context.Context, job Job) error {
		return service.HandleRetentionJob(ctx, job.Payload)
	}

	return registry
}

func (r Registry) Handle(ctx context.Context, job Job) error {
	handler, ok := r[job.Kind]
	if !ok {
		return fmt.Errorf("no worker handler registered for kind %q", job.Kind)
	}

	return handler(ctx, job)
}

func (r Registry) Kinds() []string {
	kinds := make([]string, 0, len(r))
	for kind := range r {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)

	return kinds
}

type Worker struct {
	pool         *pgxpool.Pool
	registry     Registry
	logger       *slog.Logger
	workerID     string
	pollInterval time.Duration
	backoff      func(attempts int32) time.Duration
	now          func() time.Time
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Stdout); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "worker: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logOutput io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	level, err := httplog.ParseLevel(cfg.Log.Level)
	if err != nil {
		return err
	}
	logger := httplog.NewJSONLogger(logOutput, level)

	pool, err := newWorkerPool(ctx, cfg.Database.WorkerURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	appDB, err := db.Open(ctx, cfg.Database.AppURL)
	if err != nil {
		return err
	}
	defer appDB.Close()

	narrator, err := ai.NewNarrator(ai.Config{
		Provider:        cfg.AI.Provider,
		Model:           cfg.AI.Model,
		AnthropicAPIKey: cfg.AI.AnthropicAPIKey,
	})
	if err != nil {
		return err
	}

	notificationService := newNotificationService(appDB, cfg)
	gstService := gst.NewService(appDB, cfg.GST)
	backupService := backup.NewService(appDB, cfg.Backup, notificationService)
	dpdpService := dpdp.NewService(appDB, cfg.DPDP.PIIRetentionDays)
	registry := defaultRegistry(billing.NewProjectorWithPaidBillHook(appDB, gstService.EnqueueForPaidBill))
	registerBaselineComputer(registry, rules.NewBaselineComputer(appDB))
	registerAlertGenerator(registry, alerts.NewGeneratorWithNotifications(appDB, rules.NewEngine(appDB), narrator, notificationService))
	registerAlertNarrationWorker(registry, alerts.NewNarrationWorker(appDB, narrator))
	registerPrecisionReviewer(registry, rules.NewPrecisionReviewer(appDB))
	registerStockVarianceReviewer(registry, stock.NewVarianceReviewer(appDB))
	registerDigestSnapshotter(registry, digest.NewServiceWithNotifier(appDB, notificationService))
	registerNotificationDelivery(registry, notificationService)
	registerGSTIRN(registry, gstService)
	registerSyncHealthMonitor(registry, synchealth.NewMonitor(appDB, cfg.SyncHealth, notificationService))
	registerBackupService(registry, backupService)
	registerDPDPService(registry, dpdpService)
	registerSchedulerMaintenance(registry, appDB)

	worker := newWorker(pool, registry, logger)
	scheduler := newScheduler(pool, logger)
	outboxPublisher := newOutboxPublisher(pool, logger)
	go scheduler.Run(ctx)
	go outboxPublisher.Run(ctx)
	logger.InfoContext(ctx, "worker_started", "worker_id", worker.workerID)
	return worker.Run(ctx)
}

func newNotificationService(appDB *db.DB, cfg config.Config) *notifications.Service {
	channels := map[string]notifications.Channel{
		notifications.ChannelNtfy: notifications.NtfyChannel{
			BaseURL: cfg.Notify.NtfyBaseURL,
			Topic:   cfg.Notify.NtfyTopic,
		},
		notifications.ChannelEmail: notifications.SMTPChannel{
			Host: cfg.Notify.SMTPHost,
			Port: cfg.Notify.SMTPPort,
			From: cfg.Notify.SMTPFrom,
		},
	}
	if cfg.Notify.WhatsAppEnabled {
		channels[notifications.ChannelWhatsApp] = notifications.WhatsAppChannel{
			Endpoint: cfg.Notify.WhatsAppEndpoint,
			Token:    cfg.Notify.WhatsAppToken,
		}
	}

	return notifications.NewService(appDB, notifications.Config{
		NtfyTopic:       cfg.Notify.NtfyTopic,
		DigestEmailTo:   cfg.Notify.DigestEmailTo,
		WhatsAppEnabled: cfg.Notify.WhatsAppEnabled,
	}, channels)
}

func newWorker(pool *pgxpool.Pool, registry Registry, logger *slog.Logger) *Worker {
	if registry == nil {
		registry = Registry{}
	}
	if logger == nil {
		logger = slog.Default()
	}

	return &Worker{
		pool:         pool,
		registry:     registry,
		logger:       logger,
		workerID:     newWorkerID(),
		pollInterval: defaultPollInterval,
		backoff:      retryBackoff,
		now:          time.Now,
	}
}

func newWorkerPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	databaseURL = strings.TrimSpace(databaseURL)
	if databaseURL == "" {
		return nil, fmt.Errorf("worker database URL is required")
	}

	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse worker database URL: %w", err)
	}
	if cfg.ConnConfig.User != workerDatabaseRole {
		return nil, fmt.Errorf("worker database URL must connect as %s, got %q", workerDatabaseRole, cfg.ConnConfig.User)
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create worker database pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping worker database: %w", err)
	}

	return pool, nil
}

func (w *Worker) Run(ctx context.Context) error {
	if w == nil {
		return fmt.Errorf("worker is nil")
	}

	for {
		processed, err := w.ProcessOne(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			w.logger.ErrorContext(ctx, "worker_poll_failed", "error", err)
		}
		if processed {
			continue
		}

		timer := time.NewTimer(w.pollInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil
		case <-timer.C:
		}
	}
}

func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	if w == nil || w.pool == nil {
		return false, fmt.Errorf("worker database pool is nil")
	}

	tx, err := w.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, fmt.Errorf("begin job transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()

	job, found, err := w.lockNextJob(ctx, tx, w.registry.Kinds())
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}

	if err := w.registry.Handle(ctx, job); err != nil {
		if updateErr := w.markJobFailed(ctx, tx, job, err); updateErr != nil {
			return false, updateErr
		}
		w.logger.WarnContext(ctx, "job_failed", "job_id", job.ID, "kind", job.Kind, "attempts", job.Attempts+1, "max_attempts", job.MaxAttempts, "error", err)
	} else if err := w.markJobDone(ctx, tx, job); err != nil {
		return false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit job transaction: %w", err)
	}
	committed = true

	return true, nil
}

func (w *Worker) lockNextJob(ctx context.Context, tx pgx.Tx, kinds []string) (Job, bool, error) {
	if len(kinds) == 0 {
		return Job{}, false, nil
	}

	var job Job
	if err := tx.QueryRow(ctx, `
		SELECT id, org_id, kind, payload, attempts, max_attempts
		FROM jobs
		WHERE status = 'PENDING'
			AND run_after <= now()
			AND kind = ANY($1::text[])
		ORDER BY run_after, id
		FOR UPDATE SKIP LOCKED
		LIMIT 1
	`, kinds).Scan(&job.ID, &job.OrgID, &job.Kind, &job.Payload, &job.Attempts, &job.MaxAttempts); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Job{}, false, nil
		}
		return Job{}, false, fmt.Errorf("lock next job: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE jobs
		SET locked_at = now(), locked_by = $2
		WHERE id = $1
	`, job.ID, w.workerID); err != nil {
		return Job{}, false, fmt.Errorf("mark job locked: %w", err)
	}

	return job, true, nil
}

func (w *Worker) markJobDone(ctx context.Context, tx pgx.Tx, job Job) error {
	if _, err := tx.Exec(ctx, `
		UPDATE jobs
		SET status = 'DONE',
			last_error = NULL,
			locked_at = NULL,
			locked_by = NULL
		WHERE id = $1
	`, job.ID); err != nil {
		return fmt.Errorf("mark job done: %w", err)
	}

	w.logger.InfoContext(ctx, "job_done", "job_id", job.ID, "kind", job.Kind)
	return nil
}

func (w *Worker) markJobFailed(ctx context.Context, tx pgx.Tx, job Job, cause error) error {
	nextAttempts := job.Attempts + 1
	if nextAttempts >= job.MaxAttempts {
		if _, err := tx.Exec(ctx, `
			UPDATE jobs
			SET status = 'DEAD',
				attempts = $2,
				run_after = $3,
				last_error = $4,
				locked_at = NULL,
				locked_by = NULL
			WHERE id = $1
		`, job.ID, job.MaxAttempts, w.now().UTC(), cause.Error()); err != nil {
			return fmt.Errorf("mark job dead: %w", err)
		}
		if _, err := tx.Exec(ctx, `SELECT record_job_dead_letter($1, $2)`, job.ID, w.now().UTC()); err != nil {
			return fmt.Errorf("record job dead letter: %w", err)
		}
		return nil
	}

	runAfter := w.now().UTC().Add(w.backoff(nextAttempts))
	if _, err := tx.Exec(ctx, `
		UPDATE jobs
		SET status = 'PENDING',
			attempts = $2,
			run_after = $3,
			last_error = $4,
			locked_at = NULL,
			locked_by = NULL
		WHERE id = $1
	`, job.ID, nextAttempts, runAfter, cause.Error()); err != nil {
		return fmt.Errorf("schedule job retry: %w", err)
	}

	return nil
}

func retryBackoff(attempts int32) time.Duration {
	backoff := defaultRetryBackoff
	for i := int32(1); i < attempts && backoff < maxRetryBackoff; i++ {
		backoff *= 2
	}
	if backoff > maxRetryBackoff {
		return maxRetryBackoff
	}

	return backoff
}

func newWorkerID() string {
	var token [8]byte
	if _, err := rand.Read(token[:]); err == nil {
		return "worker-" + hex.EncodeToString(token[:])
	}

	return fmt.Sprintf("worker-%d", time.Now().UTC().UnixNano())
}
