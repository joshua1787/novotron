// Package backup coordinates database backup, stale-backup alerting, and restore-test evidence.
package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/alerts"
	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
	"novotron/backend/internal/notifications"
)

const (
	TriggerJobKind     = "backup.trigger"
	CheckJobKind       = "backup.check"
	RestoreTestJobKind = "backup.restore_test"
	RuleKey            = "backup_stale"

	runTypeBackup      = "BACKUP"
	runTypeRestoreTest = "RESTORE_TEST"
	statusStarted      = "STARTED"
	statusSucceeded    = "SUCCEEDED"
	statusFailed       = "FAILED"
	defaultPrimary     = "minio"
)

const maxCommandOutputBytes = 16 * 1024

// CommandResult captures the observable command outcome that is safe to store.
type CommandResult struct {
	Output   string
	ExitCode int
}

// CommandRunner executes a configured backup command.
type CommandRunner func(context.Context, string) (CommandResult, error)

// Service owns backup and restore-test worker handlers.
type Service struct {
	database      *db.DB
	config        config.BackupConfig
	notifications *notifications.Service
	runCommand    CommandRunner
	now           func() time.Time
}

// BackupResult describes one backup or restore-test run.
type BackupResult struct {
	RunID  string
	Status string
	Output string
}

// StalenessResult reports whether backup age is inside policy and alert routing.
type StalenessResult struct {
	Stale         bool
	LatestSuccess *time.Time
	AlertsCreated int
}

type alertTarget struct {
	OrgID      string
	OutletID   string
	OutletName string
}

// NewService creates the backup service used by worker jobs.
func NewService(database *db.DB, cfg config.BackupConfig, notificationService *notifications.Service) *Service {
	return &Service{
		database:      database,
		config:        normalizeConfig(cfg),
		notifications: notificationService,
		runCommand:    shellCommandRunner,
		now:           time.Now,
	}
}

// HandleBackupJob runs the configured database backup command.
func (s *Service) HandleBackupJob(ctx context.Context, payload []byte) error {
	var message struct {
		Date string `json:"date"`
	}
	if len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, &message); err != nil {
			return fmt.Errorf("decode backup job payload: %w", err)
		}
	}

	_, err := s.RunBackup(ctx, map[string]any{"date": strings.TrimSpace(message.Date)})
	return err
}

// HandleCheckJob verifies that a recent successful backup exists and alerts when stale.
func (s *Service) HandleCheckJob(ctx context.Context, payload []byte) error {
	var message struct {
		ReferenceTS time.Time `json:"reference_ts"`
	}
	if len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, &message); err != nil {
			return fmt.Errorf("decode backup check payload: %w", err)
		}
	}

	_, err := s.CheckStaleness(ctx, message.ReferenceTS)
	return err
}

// HandleRestoreTestJob runs the configured restore-test command and stores the result.
func (s *Service) HandleRestoreTestJob(ctx context.Context, payload []byte) error {
	var message struct {
		WeekStart string `json:"week_start"`
	}
	if len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, &message); err != nil {
			return fmt.Errorf("decode restore-test job payload: %w", err)
		}
	}

	_, err := s.RunRestoreTest(ctx, map[string]any{"week_start": strings.TrimSpace(message.WeekStart)})
	return err
}

// RunBackup executes a full backup or records a dry-run success in development.
func (s *Service) RunBackup(ctx context.Context, metadata map[string]any) (BackupResult, error) {
	cfg := normalizeConfig(s.config)
	runID, err := s.startRun(ctx, runTypeBackup, cfg, metadata)
	if err != nil {
		return BackupResult{}, err
	}

	commandMetadata := map[string]any{
		"dry_run":        cfg.DryRun,
		"offsite_target": cfg.OffsiteTarget,
	}
	if cfg.DryRun {
		output := "backup dry-run recorded; set BACKUP_DRY_RUN=false to execute BACKUP_COMMAND"
		if err := s.finishRun(ctx, runID, statusSucceeded, commandMetadata, output, nil); err != nil {
			return BackupResult{}, err
		}
		return BackupResult{RunID: runID, Status: statusSucceeded, Output: output}, nil
	}

	result, err := s.execute(ctx, cfg.Command)
	commandMetadata["exit_code"] = result.ExitCode
	if err != nil {
		if finishErr := s.finishRun(ctx, runID, statusFailed, commandMetadata, result.Output, err); finishErr != nil {
			return BackupResult{}, errors.Join(err, finishErr)
		}
		return BackupResult{RunID: runID, Status: statusFailed, Output: result.Output}, err
	}

	if err := s.finishRun(ctx, runID, statusSucceeded, commandMetadata, result.Output, nil); err != nil {
		return BackupResult{}, err
	}
	return BackupResult{RunID: runID, Status: statusSucceeded, Output: result.Output}, nil
}

// RunRestoreTest executes the restore-test command and records whether the restored data reconciles.
func (s *Service) RunRestoreTest(ctx context.Context, metadata map[string]any) (BackupResult, error) {
	cfg := normalizeConfig(s.config)
	runID, err := s.startRun(ctx, runTypeRestoreTest, cfg, metadata)
	if err != nil {
		return BackupResult{}, err
	}
	if strings.TrimSpace(cfg.RestoreTestCommand) == "" {
		err := fmt.Errorf("RESTORE_TEST_COMMAND is required")
		if finishErr := s.finishRun(ctx, runID, statusFailed, nil, "", err); finishErr != nil {
			return BackupResult{}, errors.Join(err, finishErr)
		}
		return BackupResult{RunID: runID, Status: statusFailed}, err
	}

	result, err := s.execute(ctx, cfg.RestoreTestCommand)
	metadata = map[string]any{"exit_code": result.ExitCode}
	if err != nil {
		if finishErr := s.finishRun(ctx, runID, statusFailed, metadata, result.Output, err); finishErr != nil {
			return BackupResult{}, errors.Join(err, finishErr)
		}
		return BackupResult{RunID: runID, Status: statusFailed, Output: result.Output}, err
	}

	if err := s.finishRun(ctx, runID, statusSucceeded, metadata, result.Output, nil); err != nil {
		return BackupResult{}, err
	}
	return BackupResult{RunID: runID, Status: statusSucceeded, Output: result.Output}, nil
}

// CheckStaleness alerts once per tenant when no successful backup exists inside MaxAgeHours.
func (s *Service) CheckStaleness(ctx context.Context, reference time.Time) (StalenessResult, error) {
	if s == nil || s.database == nil || s.database.Pool() == nil {
		return StalenessResult{}, fmt.Errorf("backup service is not configured")
	}
	if reference.IsZero() {
		reference = s.currentTime()
	}
	reference = reference.UTC()
	cfg := normalizeConfig(s.config)
	cutoff := reference.Add(-time.Duration(cfg.MaxAgeHours) * time.Hour)

	latest, err := s.latestSuccessfulBackup(ctx)
	if err != nil {
		return StalenessResult{}, err
	}
	result := StalenessResult{LatestSuccess: latest}
	if latest != nil && !latest.Before(cutoff) {
		return result, nil
	}
	result.Stale = true

	targets, err := s.alertTargets(ctx)
	if err != nil {
		return StalenessResult{}, err
	}
	for _, target := range targets {
		created, err := s.alertTarget(ctx, target, latest, reference, cfg)
		if err != nil {
			return StalenessResult{}, err
		}
		if created {
			result.AlertsCreated++
		}
	}

	return result, nil
}

func (s *Service) startRun(ctx context.Context, runType string, cfg config.BackupConfig, metadata map[string]any) (string, error) {
	if s == nil || s.database == nil || s.database.Pool() == nil {
		return "", fmt.Errorf("backup service is not configured")
	}
	body, err := json.Marshal(objectMetadata(metadata))
	if err != nil {
		return "", fmt.Errorf("marshal backup run metadata: %w", err)
	}

	var id string
	if err := s.database.Pool().QueryRow(ctx, `
		INSERT INTO backup_runs (
			run_type,
			status,
			target_primary,
			target_offsite,
			started_at,
			metadata
		)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6)
		RETURNING id::text
	`, runType, statusStarted, defaultPrimary, cfg.OffsiteTarget, s.currentTime(), body).Scan(&id); err != nil {
		return "", fmt.Errorf("insert backup run: %w", err)
	}

	return id, nil
}

func (s *Service) finishRun(ctx context.Context, runID string, status string, metadata map[string]any, output string, cause error) error {
	body, err := json.Marshal(objectMetadata(metadata))
	if err != nil {
		return fmt.Errorf("marshal backup finish metadata: %w", err)
	}

	errorText := ""
	if cause != nil {
		errorText = cause.Error()
	}
	if _, err := s.database.Pool().Exec(ctx, `
		UPDATE backup_runs
		SET status = $2,
			completed_at = $3,
			metadata = backup_runs.metadata || $4::jsonb || jsonb_build_object('output', $5::text),
			error = NULLIF($6, '')
		WHERE id = $1::uuid
	`, runID, status, s.currentTime(), body, truncateForStorage(output), errorText); err != nil {
		return fmt.Errorf("update backup run: %w", err)
	}
	return nil
}

func (s *Service) latestSuccessfulBackup(ctx context.Context) (*time.Time, error) {
	var latest pgtype.Timestamptz
	err := s.database.Pool().QueryRow(ctx, `
		SELECT completed_at
		FROM backup_runs
		WHERE run_type = $1
		  AND status = $2
		ORDER BY completed_at DESC
		LIMIT 1
	`, runTypeBackup, statusSucceeded).Scan(&latest)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load latest backup run: %w", err)
	}
	if !latest.Valid {
		return nil, nil
	}
	value := latest.Time.UTC()
	return &value, nil
}

func (s *Service) alertTargets(ctx context.Context) ([]alertTarget, error) {
	rows, err := s.database.Pool().Query(ctx, `
		SELECT org_id::text, outlet_id::text, outlet_name
		FROM backup_alert_targets()
		ORDER BY org_id, outlet_id
	`)
	if err != nil {
		return nil, fmt.Errorf("load backup alert targets: %w", err)
	}
	defer rows.Close()

	targets := []alertTarget{}
	for rows.Next() {
		var target alertTarget
		if err := rows.Scan(&target.OrgID, &target.OutletID, &target.OutletName); err != nil {
			return nil, fmt.Errorf("scan backup alert target: %w", err)
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate backup alert targets: %w", err)
	}
	return targets, nil
}

func (s *Service) alertTarget(ctx context.Context, target alertTarget, latest *time.Time, reference time.Time, cfg config.BackupConfig) (bool, error) {
	dedupeAfter := reference.Add(-24 * time.Hour)
	created := false
	err := s.database.Tx(db.ContextWithTenant(ctx, target.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(txCtx, `
			SELECT EXISTS (
				SELECT 1
				FROM alerts
				WHERE org_id = $1::uuid
				  AND outlet_id = $2::uuid
				  AND rule_key = $3
				  AND status IN ('NEW', 'NEEDS_FOLLOWUP')
				  AND created_at >= $4
			)
		`, target.OrgID, target.OutletID, RuleKey, dedupeAfter).Scan(&exists); err != nil {
			return fmt.Errorf("lookup recent backup stale alert: %w", err)
		}
		if exists {
			return nil
		}

		alertID, err := alerts.Create(txCtx, tx, alerts.Alert{
			OrgID:       target.OrgID,
			OutletID:    target.OutletID,
			RuleKey:     RuleKey,
			Severity:    "critical",
			SummaryText: "No successful backup inside recovery window",
			Evidence: map[string]any{
				"signal":            RuleKey,
				"outlet_name":       target.OutletName,
				"latest_success_at": formatOptionalTime(latest),
				"reference_ts":      reference.Format(time.RFC3339),
				"max_age_hours":     cfg.MaxAgeHours,
				"target_primary":    defaultPrimary,
				"target_offsite":    cfg.OffsiteTarget,
			},
		}, nil)
		if err != nil {
			return err
		}
		if err := s.notifications.EnqueueAlert(txCtx, tx, alertID); err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		if isMissingAlertTarget(err) {
			return false, nil
		}
		return false, err
	}
	return created, nil
}

func isMissingAlertTarget(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		return false
	}
	switch pgErr.ConstraintName {
	case "alerts_org_id_fkey", "alerts_outlet_fk":
		return true
	default:
		return false
	}
}

func (s *Service) execute(ctx context.Context, command string) (CommandResult, error) {
	if s == nil || s.runCommand == nil {
		return CommandResult{}, fmt.Errorf("backup command runner is not configured")
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return CommandResult{}, fmt.Errorf("backup command is empty")
	}
	return s.runCommand(ctx, command)
}

func shellCommandRunner(ctx context.Context, command string) (CommandResult, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	output, err := cmd.CombinedOutput()
	result := CommandResult{Output: truncateForStorage(string(output))}
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return result, fmt.Errorf("run command %q: %w", command, err)
	}
	return result, nil
}

func normalizeConfig(cfg config.BackupConfig) config.BackupConfig {
	if cfg.MaxAgeHours <= 0 {
		cfg.MaxAgeHours = 24
	}
	cfg.Command = strings.TrimSpace(cfg.Command)
	cfg.OffsiteTarget = strings.TrimSpace(cfg.OffsiteTarget)
	cfg.RestoreTestCommand = strings.TrimSpace(cfg.RestoreTestCommand)
	return cfg
}

func objectMetadata(metadata map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range metadata {
		key = strings.TrimSpace(key)
		if key != "" && value != nil {
			out[key] = value
		}
	}
	return out
}

func truncateForStorage(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= maxCommandOutputBytes {
		return value
	}
	return value[:maxCommandOutputBytes]
}

func formatOptionalTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC().Format(time.RFC3339)
}

func (s *Service) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}
