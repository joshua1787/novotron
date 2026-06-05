package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/db"
)

const (
	// ReviewPrecisionJobKind is the scheduled worker job for rule precision review.
	ReviewPrecisionJobKind = "rules.review_precision"

	DefaultPrecisionThreshold = 0.50
)

// PrecisionReviewOptions controls one rule precision review run.
type PrecisionReviewOptions struct {
	Threshold   float64
	MinReviewed int
	AsOf        time.Time
}

// PrecisionReviewResult is the durable metric computed for one rule.
type PrecisionReviewResult struct {
	RuleKey       string
	ReviewedCount int
	UsefulCount   int
	Precision     float64
	Threshold     float64
	LowPrecision  bool
}

// PrecisionReviewer computes reviewed alert precision and suppresses low-signal rules.
type PrecisionReviewer struct {
	database *db.DB
	now      func() time.Time
}

// NewPrecisionReviewer creates a precision reviewer backed by the app database role.
func NewPrecisionReviewer(database *db.DB) *PrecisionReviewer {
	return &PrecisionReviewer{
		database: database,
		now:      time.Now,
	}
}

// HandleJob decodes and runs a scheduled rule precision review job.
func (r *PrecisionReviewer) HandleJob(ctx context.Context, payload json.RawMessage) error {
	var message struct {
		OrgID       string    `json:"org_id"`
		Threshold   float64   `json:"threshold"`
		MinReviewed int       `json:"min_reviewed"`
		AsOf        time.Time `json:"as_of"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode precision review job payload: %w", err)
	}

	_, err := r.ReviewOrg(ctx, strings.TrimSpace(message.OrgID), PrecisionReviewOptions{
		Threshold:   message.Threshold,
		MinReviewed: message.MinReviewed,
		AsOf:        message.AsOf,
	})
	return err
}

// ReviewOrg computes precision for every reviewed rule in an org.
func (r *PrecisionReviewer) ReviewOrg(ctx context.Context, orgID string, options PrecisionReviewOptions) ([]PrecisionReviewResult, error) {
	if r == nil || r.database == nil {
		return nil, fmt.Errorf("precision reviewer is not configured")
	}
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return nil, fmt.Errorf("precision review org id is required")
	}
	options = normalizePrecisionOptions(options, r.currentTime())

	var results []PrecisionReviewResult
	err := r.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		var reviewErr error
		results, reviewErr = reviewOrgPrecisionTx(txCtx, tx, orgID, options)
		return reviewErr
	})
	if err != nil {
		return nil, err
	}

	return results, nil
}

func (r *PrecisionReviewer) currentTime() time.Time {
	if r != nil && r.now != nil {
		return r.now().UTC()
	}

	return time.Now().UTC()
}

func normalizePrecisionOptions(options PrecisionReviewOptions, now time.Time) PrecisionReviewOptions {
	if options.Threshold <= 0 {
		options.Threshold = DefaultPrecisionThreshold
	}
	if options.MinReviewed <= 0 {
		options.MinReviewed = 1
	}
	if options.AsOf.IsZero() {
		options.AsOf = now
	}
	options.AsOf = options.AsOf.UTC()

	return options
}

func reviewOrgPrecisionTx(ctx context.Context, tx pgx.Tx, orgID string, options PrecisionReviewOptions) ([]PrecisionReviewResult, error) {
	if options.Threshold <= 0 || options.Threshold > 1 {
		return nil, fmt.Errorf("precision threshold must be > 0 and <= 1")
	}

	rows, err := tx.Query(ctx, `
		SELECT
			rule_key,
			COUNT(*)::integer AS reviewed_count,
			COUNT(*) FILTER (WHERE status = 'USEFUL')::integer AS useful_count
		FROM alerts
		WHERE org_id = $1::uuid
		  AND status IN ('USEFUL', 'FALSE_ALARM', 'RESOLVED', 'NEEDS_FOLLOWUP')
		GROUP BY rule_key
		HAVING COUNT(*) >= $2
		ORDER BY rule_key
	`, orgID, options.MinReviewed)
	if err != nil {
		return nil, fmt.Errorf("load rule precision samples: %w", err)
	}

	results := []PrecisionReviewResult{}
	for rows.Next() {
		var result PrecisionReviewResult
		if err := rows.Scan(&result.RuleKey, &result.ReviewedCount, &result.UsefulCount); err != nil {
			return nil, fmt.Errorf("scan rule precision sample: %w", err)
		}
		result.Threshold = options.Threshold
		result.Precision = float64(result.UsefulCount) / float64(result.ReviewedCount)
		result.LowPrecision = result.Precision < options.Threshold

		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate rule precision samples: %w", err)
	}
	rows.Close()

	for _, result := range results {
		if err := persistPrecisionDecision(ctx, tx, orgID, result, options.AsOf); err != nil {
			return nil, err
		}
		if err := applyLowPrecisionVisibility(ctx, tx, orgID, result); err != nil {
			return nil, err
		}
	}

	return results, nil
}

// ReviewRulePrecisionTx recomputes precision for one reviewed rule inside an existing tenant transaction.
func ReviewRulePrecisionTx(ctx context.Context, tx pgx.Tx, orgID string, ruleKey string, options PrecisionReviewOptions) (PrecisionReviewResult, bool, error) {
	if tx == nil {
		return PrecisionReviewResult{}, false, fmt.Errorf("precision review transaction is nil")
	}
	orgID = strings.TrimSpace(orgID)
	ruleKey = strings.TrimSpace(ruleKey)
	if orgID == "" {
		return PrecisionReviewResult{}, false, fmt.Errorf("precision review org id is required")
	}
	if ruleKey == "" {
		return PrecisionReviewResult{}, false, fmt.Errorf("precision review rule key is required")
	}
	options = normalizePrecisionOptions(options, time.Now().UTC())
	if options.Threshold <= 0 || options.Threshold > 1 {
		return PrecisionReviewResult{}, false, fmt.Errorf("precision threshold must be > 0 and <= 1")
	}

	var result PrecisionReviewResult
	err := tx.QueryRow(ctx, `
		SELECT
			rule_key,
			COUNT(*)::integer AS reviewed_count,
			COUNT(*) FILTER (WHERE status = 'USEFUL')::integer AS useful_count
		FROM alerts
		WHERE org_id = $1::uuid
		  AND rule_key = $2
		  AND status IN ('USEFUL', 'FALSE_ALARM', 'RESOLVED', 'NEEDS_FOLLOWUP')
		GROUP BY rule_key
		HAVING COUNT(*) >= $3
	`, orgID, ruleKey, options.MinReviewed).Scan(&result.RuleKey, &result.ReviewedCount, &result.UsefulCount)
	switch {
	case err == nil:
	case errors.Is(err, pgx.ErrNoRows):
		return PrecisionReviewResult{}, false, nil
	default:
		return PrecisionReviewResult{}, false, fmt.Errorf("load rule precision sample: %w", err)
	}

	result.Threshold = options.Threshold
	result.Precision = float64(result.UsefulCount) / float64(result.ReviewedCount)
	result.LowPrecision = result.Precision < options.Threshold

	if err := persistPrecisionDecision(ctx, tx, orgID, result, options.AsOf); err != nil {
		return PrecisionReviewResult{}, false, err
	}
	if err := applyLowPrecisionVisibility(ctx, tx, orgID, result); err != nil {
		return PrecisionReviewResult{}, false, err
	}

	return result, true, nil
}

func persistPrecisionDecision(ctx context.Context, tx pgx.Tx, orgID string, result PrecisionReviewResult, asOf time.Time) error {
	var previousLow bool
	var hadPrevious bool
	err := tx.QueryRow(ctx, `
		SELECT low_precision
		FROM rule_precision
		WHERE org_id = $1::uuid
		  AND rule_key = $2
	`, orgID, result.RuleKey).Scan(&previousLow)
	switch {
	case err == nil:
		hadPrevious = true
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("load previous rule precision: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO rule_precision (
			org_id,
			rule_key,
			reviewed_count,
			useful_count,
			precision,
			threshold,
			low_precision,
			computed_at
		)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (org_id, rule_key) DO UPDATE
		SET reviewed_count = EXCLUDED.reviewed_count,
		    useful_count = EXCLUDED.useful_count,
		    precision = EXCLUDED.precision,
		    threshold = EXCLUDED.threshold,
		    low_precision = EXCLUDED.low_precision,
		    computed_at = EXCLUDED.computed_at
	`, orgID, result.RuleKey, result.ReviewedCount, result.UsefulCount, result.Precision, result.Threshold, result.LowPrecision, asOf); err != nil {
		return fmt.Errorf("upsert rule precision: %w", err)
	}

	shouldLog := (!hadPrevious && result.LowPrecision) || (hadPrevious && previousLow != result.LowPrecision)
	if !shouldLog {
		return nil
	}
	decision := "RESTORED"
	if result.LowPrecision {
		decision = "LOW_PRECISION"
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO rule_precision_decisions (
			org_id,
			rule_key,
			decision,
			reviewed_count,
			useful_count,
			precision,
			threshold,
			created_at
		)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8)
	`, orgID, result.RuleKey, decision, result.ReviewedCount, result.UsefulCount, result.Precision, result.Threshold, asOf); err != nil {
		return fmt.Errorf("insert rule precision decision: %w", err)
	}

	return nil
}

func applyLowPrecisionVisibility(ctx context.Context, tx pgx.Tx, orgID string, result PrecisionReviewResult) error {
	if result.LowPrecision {
		if _, err := tx.Exec(ctx, `
			UPDATE alerts
			SET visibility = 'low_precision',
			    severity = CASE severity
			        WHEN 'critical' THEN 'high'
			        WHEN 'high' THEN 'medium'
			        WHEN 'medium' THEN 'low'
			        ELSE severity
			    END
			WHERE org_id = $1::uuid
			  AND rule_key = $2
			  AND status = 'NEW'
			  AND visibility <> 'low_precision'
		`, orgID, result.RuleKey); err != nil {
			return fmt.Errorf("suppress low-precision alerts: %w", err)
		}
		return nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE alerts
		SET visibility = 'normal'
		WHERE org_id = $1::uuid
		  AND rule_key = $2
		  AND status = 'NEW'
		  AND visibility = 'low_precision'
	`, orgID, result.RuleKey); err != nil {
		return fmt.Errorf("restore rule alert visibility: %w", err)
	}

	return nil
}
