package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/billing"
	"novotron/backend/internal/db"
)

const (
	RulePostPaymentEdit   = "post_payment_edit"
	RuleCancellationSpike = "cancellation_spike"
	RuleDiscountException = "discount_exception"
	RuleVoidAfterServed   = "void_after_served"
	RuleCashSkew          = "cash_skew"
	RuleVendorPriceDrift  = "vendor_price_drift"

	statisticalMinSampleSize = 3
	vendorPriceMinSampleSize = 3
	vendorPriceRollingLimit  = 10
	vendorPriceDriftRatio    = 1.25

	discountGrossFloorMinor    = 100_000
	discountAmountFloorMinor   = 30_000
	discountRateFloor          = 0.12
	discountPeerRatioFloor     = 1.8
	cancellationCountFloor     = 3
	cashVolumeFloorMinor       = 100_000
	cashShareFloor             = 0.75
	cashPeerDeltaFloor         = 0.35
	severityCriticalFloorMinor = 150_000
	severityHighFloorMinor     = 200_000
	severityMediumFloorMinor   = 80_000
)

// Window is the detection range evaluated by rules.
type Window struct {
	OrgID    string
	OutletID string
	From     time.Time
	To       time.Time
}

// Finding is a deterministic rule output that can become an alert.
type Finding struct {
	RuleKey          string             `json:"rule_key"`
	OrgID            string             `json:"org_id"`
	OutletID         string             `json:"outlet_id"`
	StaffID          string             `json:"staff_id,omitempty"`
	ShiftSessionID   string             `json:"shift_session_id,omitempty"`
	Counts           map[string]float64 `json:"counts"`
	Baseline         map[string]float64 `json:"baseline"`
	EvidenceEventIDs []string           `json:"evidence_event_ids"`
	Evidence         map[string]any     `json:"evidence,omitempty"`
	Severity         string             `json:"severity"`
}

// Rule is a deterministic leakage detector.
type Rule interface {
	Key() string
	Evaluate(ctx context.Context, window Window) ([]Finding, error)
}

type ruleEvaluator func(context.Context, pgx.Tx, Window) ([]Finding, error)

type databaseRule struct {
	key      string
	database *db.DB
	evaluate ruleEvaluator
}

// Engine runs the hardcoded leakage rule set.
type Engine struct {
	rules []Rule
}

// NewEngine creates an engine with exactly the M9.2 rule set.
func NewEngine(database *db.DB) *Engine {
	return &Engine{rules: NewRules(database)}
}

// NewRules returns the five named leakage rules required by M9.2.
func NewRules(database *db.DB) []Rule {
	return []Rule{
		databaseRule{key: RulePostPaymentEdit, database: database, evaluate: evaluatePostPaymentEdits},
		databaseRule{key: RuleCancellationSpike, database: database, evaluate: evaluateCancellationSpikes},
		databaseRule{key: RuleDiscountException, database: database, evaluate: evaluateDiscountExceptions},
		databaseRule{key: RuleVoidAfterServed, database: database, evaluate: evaluateVoidAfterServed},
		databaseRule{key: RuleCashSkew, database: database, evaluate: evaluateCashSkew},
		databaseRule{key: RuleVendorPriceDrift, database: database, evaluate: evaluateVendorPriceDrift},
	}
}

// Evaluate runs every configured rule and returns findings in deterministic order.
func (e *Engine) Evaluate(ctx context.Context, window Window) ([]Finding, error) {
	if e == nil {
		return nil, fmt.Errorf("rule engine is nil")
	}
	rules := e.rules
	if len(rules) == 0 {
		return nil, nil
	}

	all := []Finding{}
	for _, rule := range rules {
		findings, err := rule.Evaluate(ctx, window)
		if err != nil {
			return nil, fmt.Errorf("evaluate %s: %w", rule.Key(), err)
		}
		all = append(all, findings...)
	}
	sortFindings(all)

	return all, nil
}

func (r databaseRule) Key() string {
	return r.key
}

func (r databaseRule) Evaluate(ctx context.Context, window Window) ([]Finding, error) {
	if r.database == nil {
		return nil, fmt.Errorf("rule %s database is not configured", r.key)
	}
	if r.evaluate == nil {
		return nil, fmt.Errorf("rule %s evaluator is not configured", r.key)
	}
	normalized, err := normalizeWindow(window)
	if err != nil {
		return nil, err
	}

	var findings []Finding
	err = r.database.Tx(db.ContextWithTenant(ctx, normalized.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		var evalErr error
		findings, evalErr = r.evaluate(txCtx, tx, normalized)
		return evalErr
	})
	if err != nil {
		return nil, err
	}
	sortFindings(findings)

	return findings, nil
}

func normalizeWindow(window Window) (Window, error) {
	window.OrgID = strings.TrimSpace(window.OrgID)
	window.OutletID = strings.TrimSpace(window.OutletID)
	if window.OrgID == "" {
		return Window{}, fmt.Errorf("rule window org id is required")
	}
	if window.From.IsZero() {
		return Window{}, fmt.Errorf("rule window from is required")
	}
	if window.To.IsZero() {
		return Window{}, fmt.Errorf("rule window to is required")
	}
	window.From = window.From.UTC()
	window.To = window.To.UTC()
	if !window.To.After(window.From) {
		return Window{}, fmt.Errorf("rule window to must be after from")
	}

	return window, nil
}

func evaluatePostPaymentEdits(ctx context.Context, tx pgx.Tx, window Window) ([]Finding, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			b.outlet_id::text,
			b.staff_id::text,
			COALESCE(b.shift_session_id::text, ''),
			b.value_before_minor,
			b.value_after_minor,
			COALESCE(string_agg(e.event_id::text, ',' ORDER BY e.server_seq) FILTER (WHERE e.event_id IS NOT NULL), '')
		FROM bills b
		LEFT JOIN events e
		  ON e.org_id = b.org_id
		 AND e.bill_id = b.id
		 AND e.type = ANY($5::text[])
		 AND e.client_ts >= COALESCE(b.paid_at, b.created_at)
		WHERE b.org_id = $1::uuid
		  AND (NULLIF($2, '')::uuid IS NULL OR b.outlet_id = NULLIF($2, '')::uuid)
		  AND b.edited_after_payment = true
		  AND COALESCE(b.edited_at, b.paid_at, b.created_at) >= $3
		  AND COALESCE(b.edited_at, b.paid_at, b.created_at) < $4
		GROUP BY b.id, b.outlet_id, b.staff_id, b.shift_session_id, b.value_before_minor, b.value_after_minor
		ORDER BY b.outlet_id, b.staff_id, b.id
	`, window.OrgID, window.OutletID, window.From, window.To, []string{
		billing.EventLineAdded,
		billing.EventLineVoided,
		billing.EventDiscountApplied,
		billing.EventBillCancelled,
	})
	if err != nil {
		return nil, fmt.Errorf("query post-payment edits: %w", err)
	}
	defer rows.Close()

	findings := []Finding{}
	for rows.Next() {
		var outletID, staffID, shiftID, evidenceCSV string
		var valueBefore, valueAfter int64
		if err := rows.Scan(&outletID, &staffID, &shiftID, &valueBefore, &valueAfter, &evidenceCSV); err != nil {
			return nil, fmt.Errorf("scan post-payment edit: %w", err)
		}
		drop := valueBefore - valueAfter
		if drop < 0 {
			drop = 0
		}
		findings = append(findings, Finding{
			RuleKey:        RulePostPaymentEdit,
			OrgID:          window.OrgID,
			OutletID:       outletID,
			StaffID:        staffID,
			ShiftSessionID: shiftID,
			Counts: map[string]float64{
				"occurrences":          1,
				"value_before_minor":   float64(valueBefore),
				"value_after_minor":    float64(valueAfter),
				"value_at_risk_minor":  float64(drop),
				"absolute_rule_breach": 1,
			},
			Baseline: map[string]float64{
				"baseline_applicable": 0,
			},
			EvidenceEventIDs: splitEvidenceIDs(evidenceCSV),
			Severity:         severityFromRatio(2, float64(drop)),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate post-payment edits: %w", err)
	}

	return findings, nil
}

type cancellationGroup struct {
	OutletID       string
	StaffID        string
	ShiftSessionID string
	ShiftType      string
	Count          int
	ValueMinor     int64
	EvidenceIDs    []string
}

func evaluateCancellationSpikes(ctx context.Context, tx pgx.Tx, window Window) ([]Finding, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			b.outlet_id::text,
			b.staff_id::text,
			b.shift_session_id::text,
			ss.opened_at,
			GREATEST(b.value_before_minor, b.gross_minor, b.net_minor),
			COALESCE(string_agg(e.event_id::text, ',' ORDER BY e.server_seq) FILTER (WHERE e.event_id IS NOT NULL), '')
		FROM bills b
		JOIN shift_sessions ss
		  ON ss.org_id = b.org_id
		 AND ss.id = b.shift_session_id
		LEFT JOIN events e
		  ON e.org_id = b.org_id
		 AND e.bill_id = b.id
		 AND e.type = $5
		WHERE b.org_id = $1::uuid
		  AND (NULLIF($2, '')::uuid IS NULL OR b.outlet_id = NULLIF($2, '')::uuid)
		  AND b.status = 'CANCELLED'
		  AND COALESCE(b.cancelled_at, b.created_at) >= $3
		  AND COALESCE(b.cancelled_at, b.created_at) < $4
		GROUP BY b.id, b.outlet_id, b.staff_id, b.shift_session_id, ss.opened_at, b.value_before_minor, b.gross_minor, b.net_minor
		ORDER BY b.outlet_id, b.staff_id, b.shift_session_id
	`, window.OrgID, window.OutletID, window.From, window.To, billing.EventBillCancelled)
	if err != nil {
		return nil, fmt.Errorf("query cancellations: %w", err)
	}
	defer rows.Close()

	groups := map[string]*cancellationGroup{}
	for rows.Next() {
		var outletID, staffID, shiftID, evidenceCSV string
		var openedAt time.Time
		var valueMinor int64
		if err := rows.Scan(&outletID, &staffID, &shiftID, &openedAt, &valueMinor, &evidenceCSV); err != nil {
			return nil, fmt.Errorf("scan cancellation: %w", err)
		}
		key := strings.Join([]string{outletID, staffID, shiftID}, "\x00")
		group := groups[key]
		if group == nil {
			group = &cancellationGroup{
				OutletID:       outletID,
				StaffID:        staffID,
				ShiftSessionID: shiftID,
				ShiftType:      shiftTypeFor(openedAt),
			}
			groups[key] = group
		}
		group.Count++
		group.ValueMinor += valueMinor
		group.EvidenceIDs = appendUnique(group.EvidenceIDs, splitEvidenceIDs(evidenceCSV)...)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cancellations: %w", err)
	}

	findings := []Finding{}
	for _, group := range groups {
		if group.Count < cancellationCountFloor {
			continue
		}
		baseline, ok, err := latestBaseline(ctx, tx, window.OrgID, group.OutletID, group.StaffID, MetricCancellationCount, group.ShiftType, window.To)
		if err != nil {
			return nil, err
		}
		if !ok || baseline.SampleSize < statisticalMinSampleSize {
			continue
		}
		threshold := baseline.Mean + 2*baseline.Stddev
		if float64(group.Count) <= threshold {
			continue
		}
		ratio := ratioAgainst(float64(group.Count), baseline.Mean)
		findings = append(findings, Finding{
			RuleKey:        RuleCancellationSpike,
			OrgID:          window.OrgID,
			OutletID:       group.OutletID,
			StaffID:        group.StaffID,
			ShiftSessionID: group.ShiftSessionID,
			Counts: map[string]float64{
				"cancelled_bill_count":  float64(group.Count),
				"cancelled_value_minor": float64(group.ValueMinor),
				"threshold":             threshold,
				"absolute_floor":        cancellationCountFloor,
			},
			Baseline:         baseline.toMap(),
			Severity:         severityFromRatio(ratio, float64(group.ValueMinor)),
			EvidenceEventIDs: group.EvidenceIDs,
		})
	}

	return findings, nil
}

type discountAggregate struct {
	OutletID    string
	StaffID     string
	Role        string
	GrossMinor  int64
	Discount    int64
	EvidenceIDs []string
}

func evaluateDiscountExceptions(ctx context.Context, tx pgx.Tx, window Window) ([]Finding, error) {
	aggregates, err := loadDiscountAggregates(ctx, tx, window)
	if err != nil {
		return nil, err
	}

	findings := []Finding{}
	for _, aggregate := range aggregates {
		if aggregate.GrossMinor < discountGrossFloorMinor || aggregate.Discount < discountAmountFloorMinor {
			continue
		}
		staffRate := float64(aggregate.Discount) / float64(aggregate.GrossMinor)
		if staffRate < discountRateFloor {
			continue
		}
		baseline, ok, err := latestBaseline(ctx, tx, window.OrgID, aggregate.OutletID, aggregate.StaffID, MetricDiscountRate, "", window.To)
		if err != nil {
			return nil, err
		}
		if !ok || baseline.SampleSize < statisticalMinSampleSize {
			continue
		}

		peerRates := peerDiscountRates(aggregates, aggregate, true)
		if len(peerRates) == 0 {
			peerRates = peerDiscountRates(aggregates, aggregate, false)
		}
		if len(peerRates) == 0 {
			continue
		}
		peerMedian := median(peerRates)
		policyRate := discountPolicyRate(aggregate.Role)
		ratio := ratioAgainst(staffRate, peerMedian)
		if staffRate <= policyRate || ratio < discountPeerRatioFloor {
			continue
		}
		excessMinor := float64(aggregate.Discount) - peerMedian*float64(aggregate.GrossMinor)
		if excessMinor < 0 {
			excessMinor = 0
		}

		baselineValues := baseline.toMap()
		baselineValues["peer_median_rate"] = peerMedian
		baselineValues["policy_rate"] = policyRate
		baselineValues["staff_rate"] = staffRate
		findings = append(findings, Finding{
			RuleKey:  RuleDiscountException,
			OrgID:    window.OrgID,
			OutletID: aggregate.OutletID,
			StaffID:  aggregate.StaffID,
			Counts: map[string]float64{
				"gross_minor":          float64(aggregate.GrossMinor),
				"discount_minor":       float64(aggregate.Discount),
				"discount_rate":        staffRate,
				"times_peer_median":    ratio,
				"value_at_risk_minor":  excessMinor,
				"absolute_gross_floor": discountGrossFloorMinor,
			},
			Baseline:         baselineValues,
			Severity:         severityFromRatio(ratio, excessMinor),
			EvidenceEventIDs: aggregate.EvidenceIDs,
		})
	}

	return findings, nil
}

func loadDiscountAggregates(ctx context.Context, tx pgx.Tx, window Window) ([]discountAggregate, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			b.outlet_id::text,
			b.staff_id::text,
			UPPER(s.role),
			b.gross_minor,
			b.discount_minor,
			COALESCE(string_agg(e.event_id::text, ',' ORDER BY e.server_seq) FILTER (WHERE e.event_id IS NOT NULL), '')
		FROM bills b
		JOIN staff s
		  ON s.org_id = b.org_id
		 AND s.id = b.staff_id
		LEFT JOIN events e
		  ON e.org_id = b.org_id
		 AND e.bill_id = b.id
		 AND e.type = $5
		WHERE b.org_id = $1::uuid
		  AND (NULLIF($2, '')::uuid IS NULL OR b.outlet_id = NULLIF($2, '')::uuid)
		  AND b.status = 'PAID'
		  AND COALESCE(b.paid_at, b.created_at) >= $3
		  AND COALESCE(b.paid_at, b.created_at) < $4
		GROUP BY b.id, b.outlet_id, b.staff_id, s.role, b.gross_minor, b.discount_minor
		ORDER BY b.outlet_id, b.staff_id, b.id
	`, window.OrgID, window.OutletID, window.From, window.To, billing.EventDiscountApplied)
	if err != nil {
		return nil, fmt.Errorf("query paid discounts: %w", err)
	}
	defer rows.Close()

	byStaff := map[string]*discountAggregate{}
	for rows.Next() {
		var outletID, staffID, role, evidenceCSV string
		var grossMinor, discountMinor int64
		if err := rows.Scan(&outletID, &staffID, &role, &grossMinor, &discountMinor, &evidenceCSV); err != nil {
			return nil, fmt.Errorf("scan paid discount: %w", err)
		}
		key := strings.Join([]string{outletID, staffID}, "\x00")
		aggregate := byStaff[key]
		if aggregate == nil {
			aggregate = &discountAggregate{
				OutletID: outletID,
				StaffID:  staffID,
				Role:     strings.ToUpper(strings.TrimSpace(role)),
			}
			byStaff[key] = aggregate
		}
		aggregate.GrossMinor += grossMinor
		aggregate.Discount += discountMinor
		if discountMinor > 0 {
			aggregate.EvidenceIDs = appendUnique(aggregate.EvidenceIDs, splitEvidenceIDs(evidenceCSV)...)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate paid discounts: %w", err)
	}

	aggregates := make([]discountAggregate, 0, len(byStaff))
	for _, aggregate := range byStaff {
		aggregates = append(aggregates, *aggregate)
	}
	sort.Slice(aggregates, func(i, j int) bool {
		if aggregates[i].OutletID != aggregates[j].OutletID {
			return aggregates[i].OutletID < aggregates[j].OutletID
		}
		return aggregates[i].StaffID < aggregates[j].StaffID
	})

	return aggregates, nil
}

func peerDiscountRates(aggregates []discountAggregate, target discountAggregate, sameRole bool) []float64 {
	rates := []float64{}
	for _, peer := range aggregates {
		if peer.OutletID != target.OutletID || peer.StaffID == target.StaffID {
			continue
		}
		if sameRole && peer.Role != target.Role {
			continue
		}
		if peer.GrossMinor < discountGrossFloorMinor {
			continue
		}
		rates = append(rates, float64(peer.Discount)/float64(peer.GrossMinor))
	}

	return rates
}

type voidGroup struct {
	OutletID    string
	StaffID     string
	Count       int
	ValueMinor  int64
	EvidenceIDs []string
}

func evaluateVoidAfterServed(ctx context.Context, tx pgx.Tx, window Window) ([]Finding, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			e.event_id::text,
			e.payload,
			e.outlet_id::text,
			COALESCE(b.staff_id::text, e.staff_id::text, ''),
			COALESCE(b.shift_session_id::text, '')
		FROM events e
		LEFT JOIN bills b
		  ON b.org_id = e.org_id
		 AND b.id = e.bill_id
		WHERE e.org_id = $1::uuid
		  AND (NULLIF($2, '')::uuid IS NULL OR e.outlet_id = NULLIF($2, '')::uuid)
		  AND e.type = $5
		  AND e.client_ts >= $3
		  AND e.client_ts < $4
		  AND (
			LOWER(COALESCE(e.payload->>'served', '')) IN ('true', '1', 'yes')
			OR LOWER(COALESCE(e.payload->>'fired', '')) IN ('true', '1', 'yes')
			OR e.payload ? 'served_at'
			OR e.payload ? 'fired_at'
			OR LOWER(COALESCE(e.payload->>'kitchen_status', '')) IN ('served', 'fired')
		  )
		ORDER BY e.outlet_id, COALESCE(b.staff_id::text, e.staff_id::text, ''), e.server_seq
	`, window.OrgID, window.OutletID, window.From, window.To, billing.EventLineVoided)
	if err != nil {
		return nil, fmt.Errorf("query void-after-served events: %w", err)
	}
	defer rows.Close()

	groups := map[string]*voidGroup{}
	for rows.Next() {
		var eventID, outletID, staffID, shiftID string
		var payload []byte
		if err := rows.Scan(&eventID, &payload, &outletID, &staffID, &shiftID); err != nil {
			return nil, fmt.Errorf("scan void-after-served event: %w", err)
		}
		if strings.TrimSpace(staffID) == "" {
			continue
		}
		key := strings.Join([]string{outletID, staffID}, "\x00")
		group := groups[key]
		if group == nil {
			group = &voidGroup{OutletID: outletID, StaffID: staffID}
			groups[key] = group
		}
		group.Count++
		group.ValueMinor += payloadMinor(payload, "value_minor", "line_total_minor", "amount_minor")
		group.EvidenceIDs = appendUnique(group.EvidenceIDs, eventID)
		_ = shiftID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate void-after-served events: %w", err)
	}

	findings := []Finding{}
	for _, group := range groups {
		findings = append(findings, Finding{
			RuleKey:  RuleVoidAfterServed,
			OrgID:    window.OrgID,
			OutletID: group.OutletID,
			StaffID:  group.StaffID,
			Counts: map[string]float64{
				"void_after_served_count": float64(group.Count),
				"value_at_risk_minor":     float64(group.ValueMinor),
				"absolute_rule_breach":    1,
			},
			Baseline: map[string]float64{
				"baseline_applicable": 0,
			},
			Severity:         severityFromRatio(2, float64(group.ValueMinor)),
			EvidenceEventIDs: group.EvidenceIDs,
		})
	}

	return findings, nil
}

type cashGroup struct {
	OutletID       string
	StaffID        string
	ShiftSessionID string
	ShiftType      string
	CashMinor      int64
	TotalMinor     int64
	EvidenceIDs    []string
}

func evaluateCashSkew(ctx context.Context, tx pgx.Tx, window Window) ([]Finding, error) {
	groups, err := loadCashGroups(ctx, tx, window)
	if err != nil {
		return nil, err
	}

	findings := []Finding{}
	for _, group := range groups {
		if group.TotalMinor < cashVolumeFloorMinor {
			continue
		}
		cashShare := float64(group.CashMinor) / float64(group.TotalMinor)
		if cashShare < cashShareFloor {
			continue
		}
		baseline, ok, err := latestBaseline(ctx, tx, window.OrgID, group.OutletID, group.StaffID, MetricCashShare, group.ShiftType, window.To)
		if err != nil {
			return nil, err
		}
		if !ok || baseline.SampleSize < statisticalMinSampleSize {
			continue
		}
		if cashShare <= baseline.Mean+2*baseline.Stddev {
			continue
		}

		peerRates := peerCashRates(groups, group)
		if len(peerRates) == 0 {
			continue
		}
		peerMedian := median(peerRates)
		if cashShare < peerMedian+cashPeerDeltaFloor {
			continue
		}
		ratio := ratioAgainst(cashShare, peerMedian)
		baselineValues := baseline.toMap()
		baselineValues["peer_median_cash_share"] = peerMedian
		baselineValues["staff_cash_share"] = cashShare
		findings = append(findings, Finding{
			RuleKey:        RuleCashSkew,
			OrgID:          window.OrgID,
			OutletID:       group.OutletID,
			StaffID:        group.StaffID,
			ShiftSessionID: group.ShiftSessionID,
			Counts: map[string]float64{
				"cash_minor":        float64(group.CashMinor),
				"total_minor":       float64(group.TotalMinor),
				"cash_share":        cashShare,
				"times_peer_median": ratio,
			},
			Baseline:         baselineValues,
			Severity:         severityFromRatio(ratio, float64(group.CashMinor)),
			EvidenceEventIDs: group.EvidenceIDs,
		})
	}

	return findings, nil
}

func evaluateVendorPriceDrift(ctx context.Context, tx pgx.Tx, window Window) ([]Finding, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			current_price.outlet_id::text,
			current_price.vendor_id::text,
			current_price.ingredient_id::text,
			current_price.purchase_id::text,
			current_price.purchase_line_id::text,
			current_price.id::text,
			current_price.unit_price_minor,
			current_price.observed_at,
			baseline.sample_size,
			baseline.avg_minor,
			CEIL(baseline.avg_minor * $7)::bigint AS threshold_minor,
			COALESCE(baseline.previous_purchase_ids, '[]'::jsonb)::text
		FROM vendor_price_history current_price
		CROSS JOIN LATERAL (
			SELECT
				count(*)::integer AS sample_size,
				COALESCE(avg(previous_price.unit_price_minor)::double precision, 0) AS avg_minor,
				jsonb_agg(previous_price.purchase_id::text ORDER BY previous_price.observed_at DESC, previous_price.created_at DESC) AS previous_purchase_ids
			FROM (
				SELECT purchase_id, unit_price_minor, observed_at, created_at
				FROM vendor_price_history
				WHERE org_id = current_price.org_id
				  AND outlet_id = current_price.outlet_id
				  AND vendor_id = current_price.vendor_id
				  AND ingredient_id = current_price.ingredient_id
				  AND observed_at < current_price.observed_at
				ORDER BY observed_at DESC, created_at DESC
				LIMIT $5
			) previous_price
		) baseline
		WHERE current_price.org_id = $1::uuid
		  AND (NULLIF($2, '')::uuid IS NULL OR current_price.outlet_id = NULLIF($2, '')::uuid)
		  AND current_price.observed_at >= $3
		  AND current_price.observed_at < $4
		  AND baseline.sample_size >= $6
		  AND baseline.avg_minor > 0
		  AND current_price.unit_price_minor::double precision > baseline.avg_minor * $7
		ORDER BY current_price.outlet_id, current_price.vendor_id, current_price.ingredient_id, current_price.observed_at, current_price.id
	`, window.OrgID, window.OutletID, window.From, window.To, vendorPriceRollingLimit, vendorPriceMinSampleSize, vendorPriceDriftRatio)
	if err != nil {
		return nil, fmt.Errorf("query vendor price drift: %w", err)
	}
	defer rows.Close()

	findings := []Finding{}
	for rows.Next() {
		var outletID, vendorID, ingredientID, purchaseID, purchaseLineID, priceHistoryID string
		var previousPurchaseIDs string
		var unitPriceMinor, thresholdMinor int64
		var observedAt time.Time
		var sampleSize int
		var avgMinor float64
		if err := rows.Scan(
			&outletID,
			&vendorID,
			&ingredientID,
			&purchaseID,
			&purchaseLineID,
			&priceHistoryID,
			&unitPriceMinor,
			&observedAt,
			&sampleSize,
			&avgMinor,
			&thresholdMinor,
			&previousPurchaseIDs,
		); err != nil {
			return nil, fmt.Errorf("scan vendor price drift: %w", err)
		}

		ratio := ratioAgainst(float64(unitPriceMinor), avgMinor)
		increaseMinor := float64(unitPriceMinor) - avgMinor
		if increaseMinor < 0 {
			increaseMinor = 0
		}
		findings = append(findings, Finding{
			RuleKey:  RuleVendorPriceDrift,
			OrgID:    window.OrgID,
			OutletID: outletID,
			Counts: map[string]float64{
				"current_unit_price_minor": float64(unitPriceMinor),
				"increase_minor":           increaseMinor,
				"price_ratio":              ratio,
			},
			Baseline: map[string]float64{
				"rolling_average_minor": avgMinor,
				"sample_size":           float64(sampleSize),
				"threshold_minor":       float64(thresholdMinor),
				"threshold_ratio":       vendorPriceDriftRatio,
			},
			Evidence: map[string]any{
				"vendor_id":             vendorID,
				"ingredient_id":         ingredientID,
				"purchase_id":           purchaseID,
				"purchase_line_id":      purchaseLineID,
				"price_history_id":      priceHistoryID,
				"previous_purchase_ids": jsonRawArray(previousPurchaseIDs),
				"observed_at":           observedAt.Format(time.RFC3339Nano),
			},
			Severity: severityFromRatio(ratio, increaseMinor),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate vendor price drift: %w", err)
	}

	return findings, nil
}

func loadCashGroups(ctx context.Context, tx pgx.Tx, window Window) ([]cashGroup, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			b.outlet_id::text,
			b.staff_id::text,
			b.shift_session_id::text,
			ss.opened_at,
			p.mode,
			p.amount_minor,
			COALESCE(string_agg(e.event_id::text, ',' ORDER BY e.server_seq) FILTER (WHERE e.event_id IS NOT NULL), '')
		FROM payments p
		JOIN bills b
		  ON b.org_id = p.org_id
		 AND b.id = p.bill_id
		JOIN shift_sessions ss
		  ON ss.org_id = b.org_id
		 AND ss.id = b.shift_session_id
		LEFT JOIN events e
		  ON e.org_id = b.org_id
		 AND e.bill_id = b.id
		 AND e.type = $5
		WHERE b.org_id = $1::uuid
		  AND (NULLIF($2, '')::uuid IS NULL OR b.outlet_id = NULLIF($2, '')::uuid)
		  AND b.status = 'PAID'
		  AND COALESCE(b.paid_at, b.created_at) >= $3
		  AND COALESCE(b.paid_at, b.created_at) < $4
		GROUP BY b.id, b.outlet_id, b.staff_id, b.shift_session_id, ss.opened_at, p.id, p.mode, p.amount_minor
		ORDER BY b.outlet_id, b.staff_id, b.shift_session_id
	`, window.OrgID, window.OutletID, window.From, window.To, billing.EventPaymentTaken)
	if err != nil {
		return nil, fmt.Errorf("query cash payments: %w", err)
	}
	defer rows.Close()

	byShift := map[string]*cashGroup{}
	for rows.Next() {
		var outletID, staffID, shiftID, mode, evidenceCSV string
		var openedAt time.Time
		var amountMinor int64
		if err := rows.Scan(&outletID, &staffID, &shiftID, &openedAt, &mode, &amountMinor, &evidenceCSV); err != nil {
			return nil, fmt.Errorf("scan cash payment: %w", err)
		}
		key := strings.Join([]string{outletID, staffID, shiftID}, "\x00")
		group := byShift[key]
		if group == nil {
			group = &cashGroup{
				OutletID:       outletID,
				StaffID:        staffID,
				ShiftSessionID: shiftID,
				ShiftType:      shiftTypeFor(openedAt),
			}
			byShift[key] = group
		}
		group.TotalMinor += amountMinor
		if strings.EqualFold(strings.TrimSpace(mode), "CASH") {
			group.CashMinor += amountMinor
		}
		group.EvidenceIDs = appendUnique(group.EvidenceIDs, splitEvidenceIDs(evidenceCSV)...)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cash payments: %w", err)
	}

	groups := make([]cashGroup, 0, len(byShift))
	for _, group := range byShift {
		groups = append(groups, *group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].OutletID != groups[j].OutletID {
			return groups[i].OutletID < groups[j].OutletID
		}
		if groups[i].ShiftSessionID != groups[j].ShiftSessionID {
			return groups[i].ShiftSessionID < groups[j].ShiftSessionID
		}
		return groups[i].StaffID < groups[j].StaffID
	})

	return groups, nil
}

func peerCashRates(groups []cashGroup, target cashGroup) []float64 {
	rates := []float64{}
	for _, peer := range groups {
		if peer.OutletID != target.OutletID || peer.ShiftType != target.ShiftType || peer.StaffID == target.StaffID {
			continue
		}
		if peer.TotalMinor < cashVolumeFloorMinor {
			continue
		}
		rates = append(rates, float64(peer.CashMinor)/float64(peer.TotalMinor))
	}

	return rates
}

type baselineStats struct {
	Mean       float64
	Stddev     float64
	SampleSize int
}

func (s baselineStats) toMap() map[string]float64 {
	return map[string]float64{
		"mean":        s.Mean,
		"stddev":      s.Stddev,
		"sample_size": float64(s.SampleSize),
	}
}

func latestBaseline(ctx context.Context, tx pgx.Tx, orgID string, outletID string, staffID string, metric string, shiftType string, computedBefore time.Time) (baselineStats, bool, error) {
	var stats baselineStats
	err := tx.QueryRow(ctx, `
		SELECT mean::double precision, stddev::double precision, sample_size
		FROM baselines
		WHERE org_id = $1::uuid
		  AND outlet_id = $2::uuid
		  AND staff_id = $3::uuid
		  AND metric = $4
		  AND ($5 = '' OR shift_type = $5)
		  AND "window" = $6
		  AND computed_at <= $7
		ORDER BY computed_at DESC, sample_size DESC
		LIMIT 1
	`, orgID, outletID, staffID, metric, shiftType, baselineWindowRolling30D, computedBefore).Scan(&stats.Mean, &stats.Stddev, &stats.SampleSize)
	if errors.Is(err, pgx.ErrNoRows) {
		return baselineStats{}, false, nil
	}
	if err != nil {
		return baselineStats{}, false, fmt.Errorf("load %s baseline: %w", metric, err)
	}

	return stats, true, nil
}

func discountPolicyRate(role string) float64 {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "OWNER", "ADMIN":
		return 1
	case "MANAGER":
		return 0.20
	case "WAITER", "CASHIER":
		return 0.10
	default:
		return 0
	}
}

func severityFromRatio(ratio float64, valueMinor float64) string {
	if math.IsNaN(ratio) || ratio < 0 {
		ratio = 0
	}
	if math.IsInf(ratio, 0) {
		ratio = 999
	}
	switch {
	case ratio >= 3 && valueMinor >= severityCriticalFloorMinor:
		return "critical"
	case ratio >= 2.5 || valueMinor >= severityHighFloorMinor:
		return "high"
	case ratio >= 1.8 || valueMinor >= severityMediumFloorMinor:
		return "medium"
	default:
		return "low"
	}
}

func ratioAgainst(observed float64, baseline float64) float64 {
	if baseline <= 0 {
		if observed <= 0 {
			return 1
		}
		return 999
	}

	return observed / baseline
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	copied := append([]float64(nil), values...)
	sort.Float64s(copied)
	mid := len(copied) / 2
	if len(copied)%2 == 1 {
		return copied[mid]
	}

	return (copied[mid-1] + copied[mid]) / 2
}

func splitEvidenceIDs(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	ids := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			ids = append(ids, part)
		}
	}

	return ids
}

func jsonRawArray(value string) json.RawMessage {
	value = strings.TrimSpace(value)
	if value == "" || !strings.HasPrefix(value, "[") || !json.Valid([]byte(value)) {
		return json.RawMessage(`[]`)
	}

	return json.RawMessage(value)
}

func appendUnique(existing []string, ids ...string) []string {
	seen := make(map[string]struct{}, len(existing)+len(ids))
	for _, id := range existing {
		seen[id] = struct{}{}
	}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		existing = append(existing, id)
	}

	return existing
}

func payloadMinor(payload []byte, keys ...string) int64 {
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return 0
	}
	for _, key := range keys {
		value, ok := decoded[key]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case float64:
			return int64(typed)
		case int64:
			return typed
		case json.Number:
			parsed, _ := typed.Int64()
			return parsed
		case string:
			var parsed int64
			if _, err := fmt.Sscanf(typed, "%d", &parsed); err == nil {
				return parsed
			}
		}
	}

	return 0
}

func sortFindings(findings []Finding) {
	sort.Slice(findings, func(i, j int) bool {
		left := findings[i]
		right := findings[j]
		if left.RuleKey != right.RuleKey {
			return left.RuleKey < right.RuleKey
		}
		if left.OutletID != right.OutletID {
			return left.OutletID < right.OutletID
		}
		if left.StaffID != right.StaffID {
			return left.StaffID < right.StaffID
		}
		return left.ShiftSessionID < right.ShiftSessionID
	})
}
