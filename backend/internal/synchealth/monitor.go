// Package synchealth turns device silence during service hours into operator-visible alerts.
package synchealth

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/alerts"
	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
	"novotron/backend/internal/notifications"
)

const (
	// CheckJobKind is the scheduled worker job that scans for silent devices.
	CheckJobKind = "sync_health.check"
	// RuleKey is the soft leakage signal stored on generated alerts.
	RuleKey = "sync_silence"

	defaultStaleAfterMinutes = 30
	defaultOpenStartHour     = 10
	defaultOpenEndHour       = 23
	dedupeWindow             = 24 * time.Hour
)

// Monitor checks active devices for missing sync heartbeats.
type Monitor struct {
	database      *db.DB
	config        config.SyncHealthConfig
	notifications *notifications.Service
	now           func() time.Time
}

// CheckRequest scopes a sync-health scan to one tenant and optionally one outlet.
type CheckRequest struct {
	OrgID     string
	OutletID  string
	Reference time.Time
}

// CheckResult reports how much work the monitor performed.
type CheckResult struct {
	Checked       bool
	StaleDevices  int
	AlertsCreated int
}

type staleDevice struct {
	DeviceID   string
	OutletID   string
	OutletName string
	LastSeenAt *time.Time
}

// NewMonitor creates a sync-health monitor.
func NewMonitor(database *db.DB, cfg config.SyncHealthConfig, notificationService *notifications.Service) *Monitor {
	return &Monitor{
		database:      database,
		config:        normalizeConfig(cfg),
		notifications: notificationService,
		now:           time.Now,
	}
}

// HandleJob decodes a scheduled job payload and runs the monitor.
func (m *Monitor) HandleJob(ctx context.Context, payload []byte) error {
	var message struct {
		OrgID       string    `json:"org_id"`
		OutletID    string    `json:"outlet_id"`
		ReferenceTS time.Time `json:"reference_ts"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode sync-health job payload: %w", err)
	}

	_, err := m.Check(ctx, CheckRequest{
		OrgID:     message.OrgID,
		OutletID:  message.OutletID,
		Reference: message.ReferenceTS,
	})
	return err
}

// Check creates one warning alert per stale active device during open hours.
func (m *Monitor) Check(ctx context.Context, request CheckRequest) (CheckResult, error) {
	if m == nil || m.database == nil {
		return CheckResult{}, fmt.Errorf("sync-health monitor is not configured")
	}
	request.OrgID = strings.TrimSpace(request.OrgID)
	request.OutletID = strings.TrimSpace(request.OutletID)
	if request.OrgID == "" {
		return CheckResult{}, fmt.Errorf("sync-health org_id is required")
	}
	reference := request.Reference
	if reference.IsZero() {
		reference = m.currentTime()
	}
	reference = reference.UTC()

	cfg := normalizeConfig(m.config)
	if !InOpenWindow(reference, cfg.OpenStartHour, cfg.OpenEndHour) {
		return CheckResult{Checked: false}, nil
	}

	result := CheckResult{Checked: true}
	staleBefore := reference.Add(-time.Duration(cfg.StaleAfterMinutes) * time.Minute)
	dedupeAfter := reference.Add(-dedupeWindow)

	err := m.database.Tx(db.ContextWithTenant(ctx, request.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		devices, err := loadStaleDevices(txCtx, tx, request, staleBefore)
		if err != nil {
			return err
		}
		result.StaleDevices = len(devices)
		for _, device := range devices {
			exists, err := recentSyncSilenceAlertExists(txCtx, tx, request.OrgID, device, dedupeAfter)
			if err != nil {
				return err
			}
			if exists {
				continue
			}

			alertID, err := alerts.Create(txCtx, tx, alertForDevice(request.OrgID, device, cfg, reference, staleBefore), nil)
			if err != nil {
				return err
			}
			if err := m.notifications.EnqueueAlert(txCtx, tx, alertID); err != nil {
				return err
			}
			result.AlertsCreated++
		}

		return nil
	})
	if err != nil {
		return CheckResult{}, err
	}

	return result, nil
}

// InOpenWindow reports whether the reference hour falls in a start-inclusive, end-exclusive window.
func InOpenWindow(reference time.Time, startHour int, endHour int) bool {
	if startHour == endHour {
		return false
	}
	hour := reference.Hour()
	if startHour < endHour {
		return hour >= startHour && hour < endHour
	}

	return hour >= startHour || hour < endHour
}

func loadStaleDevices(ctx context.Context, tx pgx.Tx, request CheckRequest, staleBefore time.Time) ([]staleDevice, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			d.id::text,
			d.outlet_id::text,
			o.name,
			d.last_seen_at
		FROM devices d
		JOIN outlets o
		  ON o.org_id = d.org_id
		 AND o.id = d.outlet_id
		WHERE d.org_id = $1::uuid
		  AND d.status = 'ACTIVE'
		  AND ($2 = '' OR d.outlet_id = $2::uuid)
		  AND (d.last_seen_at IS NULL OR d.last_seen_at < $3)
		ORDER BY o.name, d.id
	`, request.OrgID, request.OutletID, staleBefore)
	if err != nil {
		return nil, fmt.Errorf("query stale sync devices: %w", err)
	}
	defer rows.Close()

	devices := []staleDevice{}
	for rows.Next() {
		var device staleDevice
		var lastSeen pgtype.Timestamptz
		if err := rows.Scan(&device.DeviceID, &device.OutletID, &device.OutletName, &lastSeen); err != nil {
			return nil, fmt.Errorf("scan stale sync device: %w", err)
		}
		if lastSeen.Valid {
			seen := lastSeen.Time.UTC()
			device.LastSeenAt = &seen
		}
		devices = append(devices, device)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stale sync devices: %w", err)
	}

	return devices, nil
}

func recentSyncSilenceAlertExists(ctx context.Context, tx pgx.Tx, orgID string, device staleDevice, dedupeAfter time.Time) (bool, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM alerts
			WHERE org_id = $1::uuid
			  AND outlet_id = $2::uuid
			  AND rule_key = $3
			  AND status IN ('NEW', 'NEEDS_FOLLOWUP')
			  AND evidence->>'device_id' = $4
			  AND created_at >= $5
		)
	`, orgID, device.OutletID, RuleKey, device.DeviceID, dedupeAfter).Scan(&exists); err != nil {
		return false, fmt.Errorf("lookup existing sync silence alert: %w", err)
	}

	return exists, nil
}

func alertForDevice(orgID string, device staleDevice, cfg config.SyncHealthConfig, reference time.Time, staleBefore time.Time) alerts.Alert {
	var lastSeen any
	if device.LastSeenAt != nil {
		lastSeen = device.LastSeenAt.Format(time.RFC3339)
	}

	return alerts.Alert{
		OrgID:       orgID,
		OutletID:    device.OutletID,
		RuleKey:     RuleKey,
		Severity:    "warning",
		SummaryText: fmt.Sprintf("Outlet %s stopped syncing during open hours", device.OutletName),
		Evidence: map[string]any{
			"signal":                RuleKey,
			"leakage_flag":          "soft",
			"device_id":             device.DeviceID,
			"outlet_id":             device.OutletID,
			"outlet_name":           device.OutletName,
			"last_seen_at":          lastSeen,
			"reference_ts":          reference.Format(time.RFC3339),
			"stale_since":           staleBefore.Format(time.RFC3339),
			"stale_after_minutes":   cfg.StaleAfterMinutes,
			"open_start_hour":       cfg.OpenStartHour,
			"open_end_hour":         cfg.OpenEndHour,
			"notification_audience": "owner_and_ops",
		},
	}
}

func normalizeConfig(cfg config.SyncHealthConfig) config.SyncHealthConfig {
	if cfg.StaleAfterMinutes <= 0 {
		cfg.StaleAfterMinutes = defaultStaleAfterMinutes
	}
	if cfg.OpenStartHour < 0 || cfg.OpenStartHour > 23 {
		cfg.OpenStartHour = defaultOpenStartHour
	}
	if cfg.OpenEndHour < 0 || cfg.OpenEndHour > 23 {
		cfg.OpenEndHour = defaultOpenEndHour
	}
	if cfg.OpenStartHour == cfg.OpenEndHour {
		cfg.OpenStartHour = defaultOpenStartHour
		cfg.OpenEndHour = defaultOpenEndHour
	}

	return cfg
}

func (m *Monitor) currentTime() time.Time {
	if m != nil && m.now != nil {
		return m.now().UTC()
	}

	return time.Now().UTC()
}
