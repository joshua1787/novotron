// Package audit records append-only domain audit events.
package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Event is one immutable audit record.
type Event struct {
	OrgID         string
	ActorUserID   string
	ActorStaffID  string
	ActorDeviceID string
	Action        string
	TargetType    string
	TargetID      string
	Before        any
	After         any
	RequestID     string
}

// Record inserts one immutable audit event using the caller's tenant-scoped tx.
func Record(ctx context.Context, tx pgx.Tx, event Event) error {
	if tx == nil {
		return fmt.Errorf("audit transaction is nil")
	}
	normalized, err := normalizeEvent(event)
	if err != nil {
		return err
	}

	beforeJSON, err := marshalObject(normalized.Before)
	if err != nil {
		return fmt.Errorf("marshal audit before: %w", err)
	}
	afterJSON, err := marshalObject(normalized.After)
	if err != nil {
		return fmt.Errorf("marshal audit after: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_events (
			org_id,
			actor_user_id,
			actor_staff_id,
			actor_device_id,
			action,
			target_type,
			target_id,
			before,
			after,
			request_id
		)
		VALUES ($1, NULLIF($2, '')::uuid, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, $9, $10)
	`, normalized.OrgID, normalized.ActorUserID, normalized.ActorStaffID, normalized.ActorDeviceID, normalized.Action, normalized.TargetType, normalized.TargetID, beforeJSON, afterJSON, normalized.RequestID); err != nil {
		return fmt.Errorf("insert audit event: %w", err)
	}

	return nil
}

func normalizeEvent(event Event) (Event, error) {
	event.OrgID = strings.TrimSpace(event.OrgID)
	event.ActorUserID = strings.TrimSpace(event.ActorUserID)
	event.ActorStaffID = strings.TrimSpace(event.ActorStaffID)
	event.ActorDeviceID = strings.TrimSpace(event.ActorDeviceID)
	event.Action = strings.TrimSpace(event.Action)
	event.TargetType = strings.TrimSpace(event.TargetType)
	event.TargetID = strings.TrimSpace(event.TargetID)
	event.RequestID = strings.TrimSpace(event.RequestID)

	switch {
	case event.OrgID == "":
		return Event{}, fmt.Errorf("audit org id is required")
	case event.Action == "":
		return Event{}, fmt.Errorf("audit action is required")
	case event.TargetType == "":
		return Event{}, fmt.Errorf("audit target type is required")
	case event.TargetID == "":
		return Event{}, fmt.Errorf("audit target id is required")
	case event.RequestID == "":
		return Event{}, fmt.Errorf("audit request id is required")
	}

	return event, nil
}

func marshalObject(value any) ([]byte, error) {
	if value == nil {
		return []byte(`{}`), nil
	}

	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 || body[0] != '{' {
		return nil, fmt.Errorf("audit value must encode to a JSON object")
	}

	return body, nil
}
