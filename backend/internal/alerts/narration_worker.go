package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/ai"
	"novotron/backend/internal/db"
)

const (
	// NarrateAlertsJobKind enriches new alerts that do not yet have summary text.
	NarrateAlertsJobKind = "alerts.narrate"

	defaultNarrationLimit = 50
	maxNarrationLimit     = 200
)

// NarrationWorker fills missing alert summary_text with validated AI narration.
type NarrationWorker struct {
	database *db.DB
	narrator ai.Narrator
}

// NewNarrationWorker creates a worker that enriches alert summaries without blocking alert creation.
func NewNarrationWorker(database *db.DB, narrator ai.Narrator) *NarrationWorker {
	return &NarrationWorker{
		database: database,
		narrator: narrator,
	}
}

// HandleJob decodes an alert narration job and enriches one alert or a bounded batch.
func (w *NarrationWorker) HandleJob(ctx context.Context, payload json.RawMessage) error {
	var message struct {
		OrgID   string `json:"org_id"`
		AlertID string `json:"alert_id"`
		Limit   int    `json:"limit"`
	}
	if len(payload) == 0 {
		payload = []byte(`{}`)
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode alert narration job payload: %w", err)
	}

	_, err := w.Enrich(ctx, message.OrgID, message.AlertID, message.Limit)
	return err
}

// Enrich updates NEW alerts with missing summaries. Provider failures degrade to template text.
func (w *NarrationWorker) Enrich(ctx context.Context, orgID string, alertID string, limit int) (int, error) {
	if w == nil || w.database == nil {
		return 0, fmt.Errorf("alert narration worker is not configured")
	}
	orgID = strings.TrimSpace(orgID)
	alertID = strings.TrimSpace(alertID)
	if orgID == "" {
		return 0, fmt.Errorf("alert narration org id is required")
	}
	limit = normalizeNarrationLimit(limit)

	var enriched int
	err := w.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(txCtx, `
			SELECT id::text, rule_key, severity, evidence
			FROM alerts
			WHERE org_id = $1::uuid
			  AND status = 'NEW'
			  AND (summary_text IS NULL OR btrim(summary_text) = '')
			  AND (NULLIF($2, '')::uuid IS NULL OR id = NULLIF($2, '')::uuid)
			ORDER BY created_at ASC, id ASC
			FOR UPDATE SKIP LOCKED
			LIMIT $3
		`, orgID, alertID, limit)
		if err != nil {
			return fmt.Errorf("list alerts for narration: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var row alertNarrationRow
			var evidenceBytes []byte
			if err := rows.Scan(&row.AlertID, &row.RuleKey, &row.Severity, &evidenceBytes); err != nil {
				return fmt.Errorf("scan alert narration row: %w", err)
			}
			if err := json.Unmarshal(evidenceBytes, &row.Evidence); err != nil {
				return fmt.Errorf("decode alert evidence for narration: %w", err)
			}

			summary, evidence, err := buildAlertNarration(txCtx, w.narrator, row)
			if err != nil {
				return err
			}
			evidenceBody, err := json.Marshal(evidence)
			if err != nil {
				return fmt.Errorf("marshal narrated alert evidence: %w", err)
			}

			if _, err := tx.Exec(txCtx, `
				UPDATE alerts
				SET summary_text = $3,
					evidence = $4::jsonb
				WHERE org_id = $1::uuid
				  AND id = $2::uuid
			`, orgID, row.AlertID, summary, string(evidenceBody)); err != nil {
				return fmt.Errorf("update narrated alert: %w", err)
			}
			enriched++
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate alerts for narration: %w", err)
		}

		return nil
	})
	if err != nil {
		return 0, err
	}

	return enriched, nil
}

type alertNarrationRow struct {
	AlertID  string
	RuleKey  string
	Severity string
	Evidence map[string]any
}

func buildAlertNarration(ctx context.Context, narrator ai.Narrator, row alertNarrationRow) (string, map[string]any, error) {
	evidence := cloneEvidence(row.Evidence)
	finding := ai.Finding{
		RuleKey:  firstEvidenceString(evidence, "rule_key", row.RuleKey),
		Severity: row.Severity,
		Counts:   evidenceFloatMap(evidence, "counts"),
		Baseline: evidenceFloatMap(evidence, "baseline"),
	}
	narration := ai.NarrateValidated(ctx, narrator, finding)
	evidence["narration"] = map[string]any{
		"provider":        narration.Provider,
		"model":           narration.Model,
		"fallback":        narration.Fallback,
		"fallback_reason": narration.FallbackReason,
	}

	return narration.Text, evidence, nil
}

func normalizeNarrationLimit(limit int) int {
	if limit <= 0 {
		return defaultNarrationLimit
	}
	if limit > maxNarrationLimit {
		return maxNarrationLimit
	}

	return limit
}

func cloneEvidence(evidence map[string]any) map[string]any {
	clone := make(map[string]any, len(evidence)+1)
	for key, value := range evidence {
		clone[key] = value
	}

	return clone
}

func firstEvidenceString(evidence map[string]any, key string, fallback string) string {
	value, ok := evidence[key]
	if !ok {
		return strings.TrimSpace(fallback)
	}
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		if text != "" {
			return text
		}
	}

	return strings.TrimSpace(fallback)
}

func evidenceFloatMap(evidence map[string]any, key string) map[string]float64 {
	raw, ok := evidence[key]
	if !ok {
		return nil
	}
	values, ok := raw.(map[string]any)
	if !ok {
		return nil
	}

	numbers := make(map[string]float64, len(values))
	for name, value := range values {
		number, ok := asFloat64(value)
		if !ok {
			continue
		}
		numbers[name] = number
	}
	if len(numbers) == 0 {
		return nil
	}

	return numbers
}

func asFloat64(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case json.Number:
		number, err := typed.Float64()
		return number, err == nil
	case string:
		number := json.Number(strings.TrimSpace(typed))
		parsed, err := number.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}
