// Package alerts owns alert persistence helpers shared by rule workers.
package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrEvidenceEventNotFound means an evidence event is not a raw event for the org.
	ErrEvidenceEventNotFound = errors.New("alert evidence event not found")
)

// Alert is the durable alert row created by detection workers.
type Alert struct {
	OrgID          string
	OutletID       string
	RuleKey        string
	Severity       string
	StaffID        string
	ShiftSessionID string
	SummaryText    string
	Evidence       any
}

// EvidenceEvent is a raw immutable event linked to an alert.
type EvidenceEvent struct {
	EventID   string
	ServerSeq int64
}

// Create inserts one alert and attaches any source events that triggered it.
func Create(ctx context.Context, tx pgx.Tx, alert Alert, evidenceEventIDs []string) (string, error) {
	if tx == nil {
		return "", fmt.Errorf("alert transaction is nil")
	}
	normalized, err := normalizeAlert(alert)
	if err != nil {
		return "", err
	}
	evidenceJSON, err := marshalEvidence(normalized.Evidence)
	if err != nil {
		return "", err
	}

	var alertID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO alerts (
			org_id,
			outlet_id,
			rule_key,
			severity,
			staff_id,
			shift_session_id,
			summary_text,
			evidence
		)
		VALUES (
			$1::uuid,
			$2::uuid,
			$3,
			$4,
			NULLIF($5, '')::uuid,
			NULLIF($6, '')::uuid,
			NULLIF($7, ''),
			$8
		)
		RETURNING id::text
	`, normalized.OrgID, normalized.OutletID, normalized.RuleKey, normalized.Severity, normalized.StaffID, normalized.ShiftSessionID, normalized.SummaryText, evidenceJSON).Scan(&alertID); err != nil {
		return "", fmt.Errorf("insert alert: %w", err)
	}

	if err := AttachEvidenceEvents(ctx, tx, normalized.OrgID, alertID, evidenceEventIDs); err != nil {
		return "", err
	}

	return alertID, nil
}

// AttachEvidenceEvents links raw source events to an alert idempotently.
func AttachEvidenceEvents(ctx context.Context, tx pgx.Tx, orgID string, alertID string, eventIDs []string) error {
	if tx == nil {
		return fmt.Errorf("alert transaction is nil")
	}
	orgID = strings.TrimSpace(orgID)
	alertID = strings.TrimSpace(alertID)
	if orgID == "" {
		return fmt.Errorf("alert org id is required")
	}
	if alertID == "" {
		return fmt.Errorf("alert id is required")
	}

	for _, eventID := range uniqueIDs(eventIDs) {
		var serverSeq int64
		if err := tx.QueryRow(ctx, `
			SELECT server_seq
			FROM events
			WHERE org_id = $1::uuid
			  AND event_id = $2::uuid
		`, orgID, eventID).Scan(&serverSeq); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("%w: %s", ErrEvidenceEventNotFound, eventID)
			}
			return fmt.Errorf("load alert evidence event: %w", err)
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO alert_evidence_events (alert_id, org_id, event_id)
			VALUES ($1::uuid, $2::uuid, $3::uuid)
			ON CONFLICT (alert_id, event_id) DO NOTHING
		`, alertID, orgID, eventID); err != nil {
			return fmt.Errorf("attach alert evidence event: %w", err)
		}
	}

	return nil
}

// ListEvidenceEvents returns linked raw events in canonical server order.
func ListEvidenceEvents(ctx context.Context, tx pgx.Tx, orgID string, alertID string) ([]EvidenceEvent, error) {
	if tx == nil {
		return nil, fmt.Errorf("alert transaction is nil")
	}
	orgID = strings.TrimSpace(orgID)
	alertID = strings.TrimSpace(alertID)
	if orgID == "" {
		return nil, fmt.Errorf("alert org id is required")
	}
	if alertID == "" {
		return nil, fmt.Errorf("alert id is required")
	}

	rows, err := tx.Query(ctx, `
		SELECT e.event_id::text, e.server_seq
		FROM alert_evidence_events ae
		JOIN events e
		  ON e.org_id = ae.org_id
		 AND e.event_id = ae.event_id
		WHERE ae.org_id = $1::uuid
		  AND ae.alert_id = $2::uuid
		ORDER BY e.server_seq ASC
	`, orgID, alertID)
	if err != nil {
		return nil, fmt.Errorf("list alert evidence events: %w", err)
	}
	defer rows.Close()

	events := []EvidenceEvent{}
	for rows.Next() {
		var event EvidenceEvent
		if err := rows.Scan(&event.EventID, &event.ServerSeq); err != nil {
			return nil, fmt.Errorf("scan alert evidence event: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate alert evidence events: %w", err)
	}

	return events, nil
}

func normalizeAlert(alert Alert) (Alert, error) {
	alert.OrgID = strings.TrimSpace(alert.OrgID)
	alert.OutletID = strings.TrimSpace(alert.OutletID)
	alert.RuleKey = strings.TrimSpace(alert.RuleKey)
	alert.Severity = strings.TrimSpace(alert.Severity)
	alert.StaffID = strings.TrimSpace(alert.StaffID)
	alert.ShiftSessionID = strings.TrimSpace(alert.ShiftSessionID)
	alert.SummaryText = strings.TrimSpace(alert.SummaryText)

	switch {
	case alert.OrgID == "":
		return Alert{}, fmt.Errorf("alert org id is required")
	case alert.OutletID == "":
		return Alert{}, fmt.Errorf("alert outlet id is required")
	case alert.RuleKey == "":
		return Alert{}, fmt.Errorf("alert rule key is required")
	case alert.Severity == "":
		return Alert{}, fmt.Errorf("alert severity is required")
	}

	return alert, nil
}

func marshalEvidence(value any) ([]byte, error) {
	if value == nil {
		return []byte(`{}`), nil
	}

	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 || body[0] != '{' {
		return nil, fmt.Errorf("alert evidence must encode to a JSON object")
	}

	return body, nil
}

func uniqueIDs(ids []string) []string {
	seen := map[string]struct{}{}
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}

	return unique
}
