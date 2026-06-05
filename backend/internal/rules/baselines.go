// Package rules contains the leakage-detection baseline and rule engine.
package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/billing"
	"novotron/backend/internal/db"
)

const (
	// ComputeBaselinesJobKind is the scheduled worker job for rolling staff baselines.
	ComputeBaselinesJobKind = "rules.compute_baselines"

	baselineWindowRolling30D = "rolling_30d"
	baselineLookbackDays     = 30

	MetricCancellationCount = "cancellation_count"
	MetricDiscountRate      = "discount_rate"
	MetricVoidRate          = "void_rate"
	MetricCashShare         = "cash_share"
)

// BaselineComputer computes rolling per-staff baseline snapshots.
type BaselineComputer struct {
	database *db.DB
	now      func() time.Time
}

// NewBaselineComputer creates a baseline computer backed by the app database role.
func NewBaselineComputer(database *db.DB) *BaselineComputer {
	return &BaselineComputer{
		database: database,
		now:      time.Now,
	}
}

// HandleJob decodes and runs a scheduled baseline computation job.
func (c *BaselineComputer) HandleJob(ctx context.Context, payload json.RawMessage) error {
	var message struct {
		OrgID string    `json:"org_id"`
		AsOf  time.Time `json:"as_of"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode baseline job payload: %w", err)
	}
	message.OrgID = strings.TrimSpace(message.OrgID)
	if message.OrgID == "" {
		return fmt.Errorf("baseline job org_id is required")
	}
	if message.AsOf.IsZero() {
		message.AsOf = c.currentTime()
	}

	return c.ComputeOrg(ctx, message.OrgID, message.AsOf)
}

// ComputeOrg writes one rolling 30-day baseline snapshot set for an org.
func (c *BaselineComputer) ComputeOrg(ctx context.Context, orgID string, asOf time.Time) error {
	if c == nil || c.database == nil {
		return fmt.Errorf("baseline computer is not configured")
	}
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return fmt.Errorf("baseline org id is required")
	}
	if asOf.IsZero() {
		asOf = c.currentTime()
	}

	return c.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		return computeOrgBaselinesTx(txCtx, tx, orgID, asOf.UTC())
	})
}

func (c *BaselineComputer) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now().UTC()
	}

	return time.Now().UTC()
}

type shiftSample struct {
	ID        string
	OrgID     string
	OutletID  string
	StaffID   string
	Role      string
	ShiftType string
}

type baselineGroupKey struct {
	OutletID  string
	StaffID   string
	Role      string
	ShiftType string
}

type metricSamples struct {
	CancellationCounts []float64
	DiscountRates      []float64
	VoidRates          []float64
	CashShares         []float64
}

func computeOrgBaselinesTx(ctx context.Context, tx pgx.Tx, orgID string, asOf time.Time) error {
	shifts, err := loadBaselineShiftSamples(ctx, tx, orgID, asOf)
	if err != nil {
		return err
	}

	groups := map[baselineGroupKey]*metricSamples{}
	for _, shift := range shifts {
		metrics, err := loadShiftMetrics(ctx, tx, shift)
		if err != nil {
			return err
		}
		key := baselineGroupKey{
			OutletID:  shift.OutletID,
			StaffID:   shift.StaffID,
			Role:      shift.Role,
			ShiftType: shift.ShiftType,
		}
		group := groups[key]
		if group == nil {
			group = &metricSamples{}
			groups[key] = group
		}
		group.CancellationCounts = append(group.CancellationCounts, metrics.CancellationCounts...)
		group.DiscountRates = append(group.DiscountRates, metrics.DiscountRates...)
		group.VoidRates = append(group.VoidRates, metrics.VoidRates...)
		group.CashShares = append(group.CashShares, metrics.CashShares...)
	}

	for key, samples := range groups {
		if err := insertBaselineMetric(ctx, tx, orgID, key, MetricCancellationCount, samples.CancellationCounts, asOf); err != nil {
			return err
		}
		if err := insertBaselineMetric(ctx, tx, orgID, key, MetricDiscountRate, samples.DiscountRates, asOf); err != nil {
			return err
		}
		if err := insertBaselineMetric(ctx, tx, orgID, key, MetricVoidRate, samples.VoidRates, asOf); err != nil {
			return err
		}
		if err := insertBaselineMetric(ctx, tx, orgID, key, MetricCashShare, samples.CashShares, asOf); err != nil {
			return err
		}
	}

	return nil
}

func loadBaselineShiftSamples(ctx context.Context, tx pgx.Tx, orgID string, asOf time.Time) ([]shiftSample, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			ss.id::text,
			ss.org_id::text,
			ss.outlet_id::text,
			ss.staff_id::text,
			s.role,
			ss.opened_at
		FROM shift_sessions ss
		JOIN staff s
		  ON s.org_id = ss.org_id
		 AND s.id = ss.staff_id
		WHERE ss.org_id = $1::uuid
		  AND ss.status = 'CLOSED'
		  AND ss.closed_at > $2
		  AND ss.closed_at <= $3
		ORDER BY ss.outlet_id, s.role, ss.staff_id, ss.opened_at
	`, orgID, asOf.AddDate(0, 0, -baselineLookbackDays), asOf)
	if err != nil {
		return nil, fmt.Errorf("load baseline shift samples: %w", err)
	}
	defer rows.Close()

	shifts := []shiftSample{}
	for rows.Next() {
		var shift shiftSample
		var openedAt time.Time
		if err := rows.Scan(&shift.ID, &shift.OrgID, &shift.OutletID, &shift.StaffID, &shift.Role, &openedAt); err != nil {
			return nil, fmt.Errorf("scan baseline shift sample: %w", err)
		}
		shift.Role = strings.ToUpper(strings.TrimSpace(shift.Role))
		shift.ShiftType = shiftTypeFor(openedAt)
		shifts = append(shifts, shift)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate baseline shift samples: %w", err)
	}

	return shifts, nil
}

func loadShiftMetrics(ctx context.Context, tx pgx.Tx, shift shiftSample) (metricSamples, error) {
	var cancellationCount float64
	var discountRate float64
	if err := tx.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = 'CANCELLED')::double precision,
			COALESCE(
				(SUM(discount_minor) FILTER (WHERE gross_minor > 0))::double precision
				/ NULLIF((SUM(gross_minor) FILTER (WHERE gross_minor > 0))::double precision, 0),
				0
			)
		FROM bills
		WHERE org_id = $1::uuid
		  AND shift_session_id = $2::uuid
	`, shift.OrgID, shift.ID).Scan(&cancellationCount, &discountRate); err != nil {
		return metricSamples{}, fmt.Errorf("load bill baseline metrics: %w", err)
	}

	var lineAddedCount float64
	var lineVoidedCount float64
	if err := tx.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE e.type = $3)::double precision,
			COUNT(*) FILTER (WHERE e.type = $4)::double precision
		FROM events e
		JOIN bills b
		  ON b.org_id = e.org_id
		 AND b.id = e.bill_id
		WHERE e.org_id = $1::uuid
		  AND b.shift_session_id = $2::uuid
	`, shift.OrgID, shift.ID, billing.EventLineAdded, billing.EventLineVoided).Scan(&lineAddedCount, &lineVoidedCount); err != nil {
		return metricSamples{}, fmt.Errorf("load void baseline metrics: %w", err)
	}
	voidRate := float64(0)
	if lineAddedCount > 0 {
		voidRate = lineVoidedCount / lineAddedCount
	}

	var cashShare float64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(
			SUM(CASE WHEN upper(p.mode) = 'CASH' THEN p.amount_minor ELSE 0 END)::double precision
			/ NULLIF(SUM(p.amount_minor)::double precision, 0),
			0
		)
		FROM payments p
		JOIN bills b
		  ON b.org_id = p.org_id
		 AND b.id = p.bill_id
		WHERE p.org_id = $1::uuid
		  AND b.shift_session_id = $2::uuid
	`, shift.OrgID, shift.ID).Scan(&cashShare); err != nil {
		return metricSamples{}, fmt.Errorf("load cash share baseline metric: %w", err)
	}

	return metricSamples{
		CancellationCounts: []float64{cancellationCount},
		DiscountRates:      []float64{discountRate},
		VoidRates:          []float64{voidRate},
		CashShares:         []float64{cashShare},
	}, nil
}

func insertBaselineMetric(ctx context.Context, tx pgx.Tx, orgID string, key baselineGroupKey, metric string, values []float64, computedAt time.Time) error {
	mean, stddev, sampleSize := summarize(values)
	if sampleSize == 0 {
		return nil
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO baselines (
			org_id,
			outlet_id,
			staff_id,
			metric,
			shift_type,
			"window",
			mean,
			stddev,
			sample_size,
			computed_at
		)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10)
	`, orgID, key.OutletID, key.StaffID, metric, key.ShiftType, baselineWindowRolling30D, mean, stddev, sampleSize, computedAt); err != nil {
		return fmt.Errorf("insert %s baseline: %w", metric, err)
	}

	return nil
}

func summarize(values []float64) (float64, float64, int) {
	if len(values) == 0 {
		return 0, 0, 0
	}

	var total float64
	for _, value := range values {
		total += value
	}
	mean := total / float64(len(values))

	var varianceTotal float64
	for _, value := range values {
		diff := value - mean
		varianceTotal += diff * diff
	}
	stddev := math.Sqrt(varianceTotal / float64(len(values)))

	return mean, stddev, len(values)
}

func shiftTypeFor(openedAt time.Time) string {
	hour := openedAt.UTC().Hour()
	switch {
	case hour >= 5 && hour < 11:
		return "breakfast"
	case hour >= 11 && hour < 16:
		return "lunch"
	case hour >= 16 && hour < 23:
		return "dinner"
	default:
		return "late"
	}
}
