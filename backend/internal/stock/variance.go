package stock

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/db"
)

const (
	// ReviewVarianceJobKind is the scheduled worker job for stock variance review.
	ReviewVarianceJobKind = "stock.review_variance"

	defaultVarianceThresholdPercent = 10.0
	defaultVarianceWindow           = 24 * time.Hour
)

// VarianceReviewer compares stock movement against recipe-derived expected usage.
type VarianceReviewer struct {
	database *db.DB
	now      func() time.Time
}

// NewVarianceReviewer creates a variance reviewer backed by the app database role.
func NewVarianceReviewer(database *db.DB) *VarianceReviewer {
	return &VarianceReviewer{
		database: database,
		now:      time.Now,
	}
}

// VarianceWindow controls one stock variance review run.
type VarianceWindow struct {
	OrgID            string
	OutletID         string
	From             time.Time
	To               time.Time
	ThresholdPercent float64
}

// GeneratedAlert describes the stock_gap alert created or reused for one variance.
type GeneratedAlert struct {
	AlertID    string
	LogicalKey string
	Created    bool
}

type varianceRow struct {
	OutletID              string
	IngredientID          string
	IngredientName        string
	Unit                  string
	OpeningQty            float64
	OpeningStockEventID   string
	OpeningAt             time.Time
	ClosingQty            float64
	ClosingStockEventID   string
	ClosingAt             time.Time
	PurchaseQty           float64
	ExpectedQty           float64
	PurchaseStockEventIDs []string
	RecipeStockEventIDs   []string
}

type stockGapAlertRow struct {
	OrgID       string
	OutletID    string
	RuleKey     string
	Severity    string
	SummaryText string
	Evidence    map[string]any
}

// HandleJob decodes and runs a scheduled stock variance review job.
func (r *VarianceReviewer) HandleJob(ctx context.Context, payload json.RawMessage) error {
	var message struct {
		OrgID            string    `json:"org_id"`
		OutletID         string    `json:"outlet_id"`
		From             time.Time `json:"from"`
		To               time.Time `json:"to"`
		ThresholdPercent float64   `json:"threshold_percent"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode stock variance job payload: %w", err)
	}

	_, err := r.Review(ctx, VarianceWindow{
		OrgID:            message.OrgID,
		OutletID:         message.OutletID,
		From:             message.From,
		To:               message.To,
		ThresholdPercent: message.ThresholdPercent,
	})

	return err
}

// Review creates stock_gap alerts for ingredients where actual movement and expected usage diverge.
func (r *VarianceReviewer) Review(ctx context.Context, window VarianceWindow) ([]GeneratedAlert, error) {
	if r == nil || r.database == nil {
		return nil, fmt.Errorf("stock variance reviewer is not configured")
	}
	normalized, err := r.normalizeWindow(window)
	if err != nil {
		return nil, err
	}

	generated := []GeneratedAlert{}
	err = r.database.Tx(db.ContextWithTenant(ctx, normalized.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		rows, loadErr := loadVarianceRows(txCtx, tx, normalized)
		if loadErr != nil {
			return loadErr
		}

		for _, row := range rows {
			actualQty := row.OpeningQty + row.PurchaseQty - row.ClosingQty
			varianceQty := actualQty - row.ExpectedQty
			variancePercent := percentOf(varianceQty, row.ExpectedQty)
			if math.Abs(variancePercent) <= normalized.ThresholdPercent {
				continue
			}

			logicalKey := stockGapLogicalKey(row, normalized)
			alert := stockGapAlert(row, normalized, logicalKey, actualQty, varianceQty, variancePercent)

			one, createErr := createStockGapDeduped(txCtx, tx, alert, logicalKey)
			if createErr != nil {
				return createErr
			}
			generated = append(generated, one)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return generated, nil
}

func (r *VarianceReviewer) normalizeWindow(window VarianceWindow) (VarianceWindow, error) {
	window.OrgID = strings.TrimSpace(window.OrgID)
	window.OutletID = strings.TrimSpace(window.OutletID)
	if window.OrgID == "" {
		return VarianceWindow{}, fmt.Errorf("stock variance org id is required")
	}
	if window.ThresholdPercent <= 0 {
		window.ThresholdPercent = defaultVarianceThresholdPercent
	}

	now := time.Now().UTC()
	if r != nil && r.now != nil {
		now = r.now().UTC()
	}
	if window.To.IsZero() {
		window.To = now
	}
	if window.From.IsZero() {
		window.From = window.To.Add(-defaultVarianceWindow)
	}
	window.From = window.From.UTC()
	window.To = window.To.UTC()
	if !window.To.After(window.From) {
		return VarianceWindow{}, fmt.Errorf("stock variance window to must be after from")
	}

	return window, nil
}

func loadVarianceRows(ctx context.Context, tx pgx.Tx, window VarianceWindow) ([]varianceRow, error) {
	rows, err := tx.Query(ctx, `
		WITH combos AS (
			SELECT DISTINCT outlet_id, ingredient_id
			FROM stock_events
			WHERE org_id = $1::uuid
			  AND (NULLIF($2, '')::uuid IS NULL OR outlet_id = NULLIF($2, '')::uuid)
			  AND created_at <= $4
		),
		opening AS (
			SELECT DISTINCT ON (outlet_id, ingredient_id)
				outlet_id,
				ingredient_id,
				id,
				qty,
				created_at
			FROM stock_events
			WHERE org_id = $1::uuid
			  AND type = $5
			  AND (NULLIF($2, '')::uuid IS NULL OR outlet_id = NULLIF($2, '')::uuid)
			  AND created_at <= $3
			ORDER BY outlet_id, ingredient_id, created_at DESC, server_seq DESC
		),
		closing AS (
			SELECT DISTINCT ON (outlet_id, ingredient_id)
				outlet_id,
				ingredient_id,
				id,
				qty,
				created_at
			FROM stock_events
			WHERE org_id = $1::uuid
			  AND type = $5
			  AND (NULLIF($2, '')::uuid IS NULL OR outlet_id = NULLIF($2, '')::uuid)
			  AND created_at <= $4
			ORDER BY outlet_id, ingredient_id, created_at DESC, server_seq DESC
		)
		SELECT
			c.outlet_id::text,
			c.ingredient_id::text,
			i.name,
			i.unit,
			o.qty::double precision,
			o.id::text,
			o.created_at,
			cl.qty::double precision,
			cl.id::text,
			cl.created_at,
			COALESCE(SUM(e.qty) FILTER (WHERE e.type = $6), 0)::double precision AS purchase_qty,
			COALESCE(SUM(e.qty) FILTER (WHERE e.type = $7), 0)::double precision AS expected_qty,
			COALESCE(string_agg(e.id::text, ',' ORDER BY e.server_seq) FILTER (WHERE e.type = $6), '') AS purchase_event_ids,
			COALESCE(string_agg(e.id::text, ',' ORDER BY e.server_seq) FILTER (WHERE e.type = $7), '') AS recipe_event_ids
		FROM combos c
		JOIN ingredients i
		  ON i.org_id = $1::uuid
		 AND i.id = c.ingredient_id
		JOIN opening o
		  ON o.outlet_id = c.outlet_id
		 AND o.ingredient_id = c.ingredient_id
		JOIN closing cl
		  ON cl.outlet_id = c.outlet_id
		 AND cl.ingredient_id = c.ingredient_id
		LEFT JOIN stock_events e
		  ON e.org_id = $1::uuid
		 AND e.outlet_id = c.outlet_id
		 AND e.ingredient_id = c.ingredient_id
		 AND e.created_at >= $3
		 AND e.created_at < $4
		GROUP BY
			c.outlet_id,
			c.ingredient_id,
			i.name,
			i.unit,
			o.qty,
			o.id,
			o.created_at,
			cl.qty,
			cl.id,
			cl.created_at
		ORDER BY c.outlet_id, i.name, c.ingredient_id
	`, window.OrgID, window.OutletID, window.From, window.To, EventStocktake, EventPurchaseIn, EventRecipeConsumed)
	if err != nil {
		return nil, fmt.Errorf("load stock variance rows: %w", err)
	}
	defer rows.Close()

	var results []varianceRow
	for rows.Next() {
		var row varianceRow
		var purchaseIDs string
		var recipeIDs string
		if err := rows.Scan(
			&row.OutletID,
			&row.IngredientID,
			&row.IngredientName,
			&row.Unit,
			&row.OpeningQty,
			&row.OpeningStockEventID,
			&row.OpeningAt,
			&row.ClosingQty,
			&row.ClosingStockEventID,
			&row.ClosingAt,
			&row.PurchaseQty,
			&row.ExpectedQty,
			&purchaseIDs,
			&recipeIDs,
		); err != nil {
			return nil, fmt.Errorf("scan stock variance row: %w", err)
		}
		row.PurchaseStockEventIDs = splitCSV(purchaseIDs)
		row.RecipeStockEventIDs = splitCSV(recipeIDs)
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stock variance rows: %w", err)
	}

	return results, nil
}

func stockGapAlert(row varianceRow, window VarianceWindow, logicalKey string, actualQty float64, varianceQty float64, variancePercent float64) stockGapAlertRow {
	absVariancePercent := math.Abs(variancePercent)
	evidence := map[string]any{
		"logical_key":          logicalKey,
		"rule_key":             "stock_gap",
		"ingredient_id":        row.IngredientID,
		"ingredient_name":      row.IngredientName,
		"unit":                 row.Unit,
		"from":                 window.From,
		"to":                   window.To,
		"opening_qty":          round4(row.OpeningQty),
		"purchase_qty":         round4(row.PurchaseQty),
		"closing_qty":          round4(row.ClosingQty),
		"expected_qty":         round4(row.ExpectedQty),
		"actual_qty":           round4(actualQty),
		"variance_qty":         round4(varianceQty),
		"variance_percent":     round4(variancePercent),
		"threshold_percent":    round4(window.ThresholdPercent),
		"opening_stocktake_id": row.OpeningStockEventID,
		"opening_stocktake_at": row.OpeningAt,
		"closing_stocktake_id": row.ClosingStockEventID,
		"closing_stocktake_at": row.ClosingAt,
		"purchase_event_ids":   row.PurchaseStockEventIDs,
		"recipe_event_ids":     row.RecipeStockEventIDs,
		"deterministic_source": "stock_variance_job",
		"analog_hole":          true,
	}

	return stockGapAlertRow{
		OrgID:       window.OrgID,
		OutletID:    row.OutletID,
		RuleKey:     "stock_gap",
		Severity:    stockGapSeverity(absVariancePercent),
		SummaryText: stockGapSummary(row, actualQty, varianceQty),
		Evidence:    evidence,
	}
}

func createStockGapDeduped(ctx context.Context, tx pgx.Tx, alert stockGapAlertRow, logicalKey string) (GeneratedAlert, error) {
	logicalKey = strings.TrimSpace(logicalKey)
	if logicalKey == "" {
		return GeneratedAlert{}, fmt.Errorf("stock gap logical key is required")
	}

	var existingID string
	err := tx.QueryRow(ctx, `
		SELECT id::text
		FROM alerts
		WHERE org_id = $1::uuid
		  AND rule_key = $2
		  AND evidence->>'logical_key' = $3
		ORDER BY created_at ASC, id ASC
		LIMIT 1
	`, alert.OrgID, alert.RuleKey, logicalKey).Scan(&existingID)
	if err == nil {
		return GeneratedAlert{AlertID: existingID, LogicalKey: logicalKey, Created: false}, nil
	}
	if err != pgx.ErrNoRows {
		return GeneratedAlert{}, fmt.Errorf("check existing stock gap alert: %w", err)
	}

	evidenceBody, err := json.Marshal(alert.Evidence)
	if err != nil {
		return GeneratedAlert{}, fmt.Errorf("marshal stock gap evidence: %w", err)
	}

	var alertID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO alerts (
			org_id,
			outlet_id,
			rule_key,
			severity,
			summary_text,
			evidence
		)
		VALUES (
			$1::uuid,
			$2::uuid,
			$3,
			$4,
			NULLIF($5, ''),
			$6::jsonb
		)
		RETURNING id::text
	`, alert.OrgID, alert.OutletID, alert.RuleKey, alert.Severity, alert.SummaryText, string(evidenceBody)).Scan(&alertID); err != nil {
		return GeneratedAlert{}, fmt.Errorf("insert stock gap alert: %w", err)
	}

	return GeneratedAlert{AlertID: alertID, LogicalKey: logicalKey, Created: true}, nil
}

func stockGapLogicalKey(row varianceRow, window VarianceWindow) string {
	return strings.Join([]string{
		"stock_gap",
		row.OutletID,
		row.IngredientID,
		window.From.Format(time.RFC3339),
		window.To.Format(time.RFC3339),
	}, ":")
}

func stockGapSummary(row varianceRow, actualQty float64, varianceQty float64) string {
	direction := "above"
	if varianceQty < 0 {
		direction = "below"
	}

	return fmt.Sprintf(
		"Stock gap detected for %s; actual stock movement was %.4f %s, %.4f %s %s billed recipe usage.",
		row.IngredientName,
		actualQty,
		row.Unit,
		math.Abs(varianceQty),
		row.Unit,
		direction,
	)
}

func stockGapSeverity(absVariancePercent float64) string {
	if absVariancePercent >= 50 {
		return "critical"
	}
	if absVariancePercent >= 25 {
		return "high"
	}

	return "medium"
}

func percentOf(value float64, expected float64) float64 {
	denominator := math.Abs(expected)
	if denominator < 1 {
		denominator = 1
	}

	return (value / denominator) * 100
}

func round4(value float64) float64 {
	return math.Round(value*10000) / 10000
}

func splitCSV(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}

	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}

	return result
}
