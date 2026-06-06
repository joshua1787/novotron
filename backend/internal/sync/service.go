package sync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/billing"
	"novotron/backend/internal/db"
)

const (
	// CurrentProtocolVersion is the latest sync protocol version spoken by this API.
	CurrentProtocolVersion = 4
	// MinimumProtocolVersion is the oldest sync protocol version allowed to continue.
	MinimumProtocolVersion = CurrentProtocolVersion - SupportedSchemaVersionWindow + 1
)

var (
	// ErrBatchOutOfOrder means the device did not submit strictly increasing local_seq values.
	ErrBatchOutOfOrder = errors.New("events must be submitted in local_seq order")
	// ErrDeviceMismatch means an event envelope was stamped for a different device than the bearer token.
	ErrDeviceMismatch = errors.New("event device does not match authenticated device")
)

// Service owns offline sync ingest workflows.
type Service struct {
	database *db.DB
}

// NewService creates a sync service backed by the application database role.
func NewService(database *db.DB) *Service {
	return &Service{database: database}
}

// PushRequest is the device batch submitted to POST /v1/sync/push.
type PushRequest struct {
	Events []Envelope `json:"events"`
}

// PushAck acknowledges one submitted event.
type PushAck struct {
	EventID   string `json:"event_id"`
	LocalSeq  int64  `json:"local_seq"`
	ServerSeq int64  `json:"server_seq"`
}

// PushResponse is returned after a batch is durably ingested or deduplicated.
type PushResponse struct {
	Acks              []PushAck `json:"acks"`
	LastAckedLocalSeq int64     `json:"last_acked_local_seq"`
}

// PullRequest asks the server for outlet events after a canonical cursor.
type PullRequest struct {
	Since           int64
	ProtocolVersion int
}

// PullEvent is a server-ordered event visible to a device's outlet.
type PullEvent struct {
	EventID       string          `json:"event_id"`
	DeviceID      string          `json:"device_id"`
	StaffID       *string         `json:"staff_id,omitempty"`
	LocalSeq      int64           `json:"local_seq"`
	ServerSeq     int64           `json:"server_seq"`
	ClientTS      time.Time       `json:"client_ts"`
	ServerSeqTS   time.Time       `json:"server_seq_ts"`
	Type          string          `json:"type"`
	SchemaVersion int             `json:"schema_version"`
	Payload       json.RawMessage `json:"payload"`
}

// PullResponse is returned by GET /v1/sync/pull.
type PullResponse struct {
	Events       []PullEvent `json:"events"`
	NextCursor   int64       `json:"next_cursor"`
	ForceUpgrade bool        `json:"force_upgrade"`
	Signal       string      `json:"signal,omitempty"`
}

// Push ingests an ordered device event batch idempotently.
func (s *Service) Push(ctx context.Context, device auth.DevicePrincipal, staff *auth.StaffPrincipal, request PushRequest) (PushResponse, error) {
	if s == nil || s.database == nil {
		return PushResponse{}, fmt.Errorf("sync service is not configured")
	}
	if err := validateDevicePrincipal(device); err != nil {
		return PushResponse{}, err
	}
	if len(request.Events) > 0 {
		if err := validateBatch(device, staff, request.Events); err != nil {
			return PushResponse{}, err
		}
	}

	response := PushResponse{
		Acks: make([]PushAck, 0, len(request.Events)),
	}
	err := s.database.Tx(db.ContextWithTenant(ctx, device.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		if err := refreshDeviceLastSeen(txCtx, tx, device); err != nil {
			return err
		}
		for _, envelope := range request.Events {
			ack, err := s.ingestEvent(txCtx, tx, device, staff, envelope)
			if err != nil {
				return err
			}
			response.Acks = append(response.Acks, ack)
		}

		lastAcked, err := lastAckedLocalSeq(txCtx, tx, device.DeviceID)
		if err != nil {
			return err
		}
		response.LastAckedLocalSeq = lastAcked

		return nil
	})
	if err != nil {
		return PushResponse{}, err
	}

	return response, nil
}

// Pull returns all outlet-visible events after a server cursor.
func (s *Service) Pull(ctx context.Context, device auth.DevicePrincipal, request PullRequest) (PullResponse, error) {
	if s == nil || s.database == nil {
		return PullResponse{}, fmt.Errorf("sync service is not configured")
	}
	if err := validateDevicePrincipal(device); err != nil {
		return PullResponse{}, err
	}
	if request.Since < 0 {
		return PullResponse{}, fmt.Errorf("since cursor must be non-negative")
	}
	if request.ProtocolVersion <= 0 {
		request.ProtocolVersion = CurrentProtocolVersion
	}

	response := PullResponse{
		Events:     []PullEvent{},
		NextCursor: request.Since,
	}
	if request.ProtocolVersion < MinimumProtocolVersion {
		response.ForceUpgrade = true
		response.Signal = ForceUpgradeSignal
	}

	err := s.database.Tx(db.ContextWithTenant(ctx, device.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		if err := refreshDeviceLastSeen(txCtx, tx, device); err != nil {
			return err
		}
		events, err := pullOutletEvents(txCtx, tx, device.OutletID, request.Since)
		if err != nil {
			return err
		}
		response.Events = events
		for _, event := range events {
			if event.ServerSeq > response.NextCursor {
				response.NextCursor = event.ServerSeq
			}
		}

		return nil
	})
	if err != nil {
		return PullResponse{}, err
	}

	return response, nil
}

func validateDevicePrincipal(device auth.DevicePrincipal) error {
	if strings.TrimSpace(device.DeviceID) == "" {
		return fmt.Errorf("device ID is required")
	}
	if strings.TrimSpace(device.OrgID) == "" {
		return fmt.Errorf("org ID is required")
	}
	if strings.TrimSpace(device.OutletID) == "" {
		return fmt.Errorf("outlet ID is required")
	}
	if device.TokenVersion <= 0 {
		return fmt.Errorf("token version must be positive")
	}

	return nil
}

func validateBatch(device auth.DevicePrincipal, staff *auth.StaffPrincipal, events []Envelope) error {
	var previousSeq int64
	for index, envelope := range events {
		if err := envelope.Validate(); err != nil {
			return err
		}
		if strings.TrimSpace(envelope.DeviceID) != device.DeviceID {
			return ErrDeviceMismatch
		}
		if index > 0 && envelope.LocalSeq <= previousSeq {
			return ErrBatchOutOfOrder
		}
		previousSeq = envelope.LocalSeq
	}
	if staff == nil {
		return nil
	}
	if staff.OrgID != device.OrgID || staff.OutletID != device.OutletID || staff.DeviceID != device.DeviceID {
		return ErrDeviceMismatch
	}

	return nil
}

func (s *Service) ingestEvent(ctx context.Context, tx pgx.Tx, device auth.DevicePrincipal, staff *auth.StaffPrincipal, envelope Envelope) (PushAck, error) {
	if ack, ok, err := existingAck(ctx, tx, device.DeviceID, envelope.LocalSeq); err != nil {
		return PushAck{}, err
	} else if ok {
		return ack, nil
	}

	eventType := normalizeEventType(envelope.Type)
	var staffID any
	if staff != nil {
		staffID = staff.StaffID
	}
	var billID any
	if extractedBillID := billIDFromPayload(envelope.Payload); extractedBillID != "" {
		billID = extractedBillID
	}

	var serverSeq int64
	err := tx.QueryRow(ctx, `
		INSERT INTO events (
			event_id,
			org_id,
			outlet_id,
			device_id,
			staff_id,
			local_seq,
			client_ts,
			type,
			schema_version,
			payload,
			bill_id
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11::uuid)
		RETURNING server_seq
	`,
		envelope.EventID,
		device.OrgID,
		device.OutletID,
		device.DeviceID,
		staffID,
		envelope.LocalSeq,
		envelope.ClientTS,
		eventType,
		envelope.SchemaVersion,
		string(envelope.Payload),
		billID,
	).Scan(&serverSeq)
	if err != nil {
		return PushAck{}, fmt.Errorf("insert event: %w", err)
	}

	outboxPayload, err := eventOutboxPayload(device, staff, envelope, eventType, serverSeq)
	if err != nil {
		return PushAck{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox (org_id, topic, payload)
		VALUES ($1, $2, $3::jsonb)
	`, device.OrgID, topicForEventType(eventType), string(outboxPayload)); err != nil {
		return PushAck{}, fmt.Errorf("insert event outbox row: %w", err)
	}
	if billID != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO jobs (org_id, kind, payload)
			VALUES ($1, $2, $3::jsonb)
		`, device.OrgID, billing.ProjectEventJobKind, string(outboxPayload)); err != nil {
			return PushAck{}, fmt.Errorf("enqueue bill projection job: %w", err)
		}
	}

	return PushAck{
		EventID:   envelope.EventID,
		LocalSeq:  envelope.LocalSeq,
		ServerSeq: serverSeq,
	}, nil
}

func existingAck(ctx context.Context, tx pgx.Tx, deviceID string, localSeq int64) (PushAck, bool, error) {
	var ack PushAck
	err := tx.QueryRow(ctx, `
		SELECT event_id::text, local_seq, server_seq
		FROM events
		WHERE device_id = $1
		  AND local_seq = $2
		LIMIT 1
	`, deviceID, localSeq).Scan(&ack.EventID, &ack.LocalSeq, &ack.ServerSeq)
	if err == nil {
		return ack, true, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return PushAck{}, false, nil
	}

	return PushAck{}, false, fmt.Errorf("lookup existing event ack: %w", err)
}

func lastAckedLocalSeq(ctx context.Context, tx pgx.Tx, deviceID string) (int64, error) {
	var lastAcked int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(max(local_seq), 0)
		FROM events
		WHERE device_id = $1
	`, deviceID).Scan(&lastAcked); err != nil {
		return 0, fmt.Errorf("lookup last acked local_seq: %w", err)
	}

	return lastAcked, nil
}

func refreshDeviceLastSeen(ctx context.Context, tx pgx.Tx, device auth.DevicePrincipal) error {
	tag, err := tx.Exec(ctx, `
		UPDATE devices
		SET last_seen_at = now()
		WHERE id = $1::uuid
		  AND org_id = $2::uuid
		  AND outlet_id = $3::uuid
		  AND status = 'ACTIVE'
	`, device.DeviceID, device.OrgID, device.OutletID)
	if err != nil {
		return fmt.Errorf("refresh device heartbeat: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("refresh device heartbeat: active device not found")
	}

	return nil
}

func billIDFromPayload(payload json.RawMessage) string {
	var fields struct {
		BillID string `json:"bill_id"`
	}
	if err := json.Unmarshal(payload, &fields); err != nil {
		return ""
	}

	return strings.TrimSpace(fields.BillID)
}

func pullOutletEvents(ctx context.Context, tx pgx.Tx, outletID string, since int64) ([]PullEvent, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			event_id::text,
			device_id::text,
			staff_id::text,
			local_seq,
			server_seq,
			client_ts,
			server_seq_ts,
			type,
			schema_version,
			payload
		FROM events
		WHERE outlet_id = $1
		  AND server_seq > $2
		ORDER BY server_seq ASC
	`, outletID, since)
	if err != nil {
		return nil, fmt.Errorf("query pull events: %w", err)
	}
	defer rows.Close()

	events := []PullEvent{}
	for rows.Next() {
		var event PullEvent
		var staffID sql.NullString
		var payload []byte
		if err := rows.Scan(
			&event.EventID,
			&event.DeviceID,
			&staffID,
			&event.LocalSeq,
			&event.ServerSeq,
			&event.ClientTS,
			&event.ServerSeqTS,
			&event.Type,
			&event.SchemaVersion,
			&payload,
		); err != nil {
			return nil, fmt.Errorf("scan pull event: %w", err)
		}
		if staffID.Valid {
			event.StaffID = &staffID.String
		}
		event.Payload = append(json.RawMessage(nil), payload...)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pull events: %w", err)
	}

	return events, nil
}

func topicForEventType(eventType string) string {
	return "events." + strings.ToLower(eventType)
}

func eventOutboxPayload(device auth.DevicePrincipal, staff *auth.StaffPrincipal, envelope Envelope, eventType string, serverSeq int64) ([]byte, error) {
	payload := map[string]any{
		"event_id":       envelope.EventID,
		"org_id":         device.OrgID,
		"outlet_id":      device.OutletID,
		"device_id":      device.DeviceID,
		"local_seq":      envelope.LocalSeq,
		"server_seq":     serverSeq,
		"client_ts":      envelope.ClientTS,
		"type":           eventType,
		"schema_version": envelope.SchemaVersion,
	}
	if staff != nil {
		payload["staff_id"] = staff.StaffID
	}
	if billID := billIDFromPayload(envelope.Payload); billID != "" {
		payload["bill_id"] = billID
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal event outbox payload: %w", err)
	}

	return encoded, nil
}
