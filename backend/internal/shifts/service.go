// Package shifts owns staff shift sessions and cash drawer lifecycle commands.
package shifts

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

const (
	shiftCommandSchemaVersion         = 1
	defaultCashVarianceThresholdMinor = int64(100)

	// EventShiftOpened is emitted when a staff member opens a shift session.
	EventShiftOpened = "SHIFT_OPENED"
	// EventShiftClosed is emitted when a staff member closes a shift session.
	EventShiftClosed = "SHIFT_CLOSED"
	// CashVarianceTopic is emitted when counted cash differs beyond the configured threshold.
	CashVarianceTopic = "cash_variance"
)

// Service validates shift commands and writes shift session rows.
type Service struct {
	database *db.DB
}

// NewService creates a shift service backed by the application database role.
func NewService(database *db.DB) *Service {
	return &Service{database: database}
}

// CommandMeta carries event envelope fields that callers may provide explicitly.
type CommandMeta struct {
	EventID  string
	LocalSeq int64
	ClientTS time.Time
}

// OpenCommand opens a new shift session.
type OpenCommand struct {
	CommandMeta
	ShiftSessionID string
	OpenedAt       time.Time
}

// CloseCommand closes an open shift session.
type CloseCommand struct {
	CommandMeta
	ShiftSessionID   string
	ClosedAt         time.Time
	CountedCashMinor *int64
}

// ShiftSession is the tenant-scoped shift row returned by command handlers.
type ShiftSession struct {
	ID                string     `json:"id"`
	OrgID             string     `json:"org_id"`
	OutletID          string     `json:"outlet_id"`
	StaffID           string     `json:"staff_id"`
	OpenedAt          time.Time  `json:"opened_at"`
	ClosedAt          *time.Time `json:"closed_at,omitempty"`
	Status            string     `json:"status"`
	CountedCashMinor  *int64     `json:"counted_cash_minor,omitempty"`
	ExpectedCashMinor *int64     `json:"expected_cash_minor,omitempty"`
	CashVarianceMinor *int64     `json:"cash_variance_minor,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type openShiftRequest struct {
	ShiftSessionID string    `json:"shift_session_id"`
	OpenedAt       time.Time `json:"opened_at"`
}

type closeShiftRequest struct {
	ClosedAt         time.Time `json:"closed_at"`
	CountedCashMinor *int64    `json:"counted_cash_minor"`
}

type preparedActor struct {
	OrgID    string
	OutletID string
	DeviceID string
	StaffID  string
	Role     string
}

type emittedShiftEvent struct {
	EventID   string
	Type      string
	LocalSeq  int64
	ServerSeq int64
	ClientTS  time.Time
}

// HandleOpen processes POST /v1/shifts/open.
func (s *Service) HandleOpen(w http.ResponseWriter, r *http.Request) {
	device, staff, ok := shiftPrincipalsFromRequest(w, r)
	if !ok {
		return
	}

	var request openShiftRequest
	if err := decodeShiftJSON(r, &request); err != nil {
		writeShiftError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	shift, err := s.Open(r.Context(), device, staff, OpenCommand{
		ShiftSessionID: strings.TrimSpace(request.ShiftSessionID),
		OpenedAt:       request.OpenedAt,
	})
	if err != nil {
		writeShiftServiceError(w, err)
		return
	}

	writeShiftJSON(w, http.StatusCreated, shift)
}

// HandleClose processes POST /v1/shifts/{id}/close.
func (s *Service) HandleClose(w http.ResponseWriter, r *http.Request) {
	device, staff, ok := shiftPrincipalsFromRequest(w, r)
	if !ok {
		return
	}

	var request closeShiftRequest
	if err := decodeShiftJSON(r, &request); err != nil {
		writeShiftError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	shift, err := s.Close(r.Context(), device, staff, CloseCommand{
		ShiftSessionID:   chi.URLParam(r, "id"),
		ClosedAt:         request.ClosedAt,
		CountedCashMinor: request.CountedCashMinor,
	})
	if err != nil {
		writeShiftServiceError(w, err)
		return
	}

	writeShiftJSON(w, http.StatusOK, shift)
}

// Open validates the actor and opens a shift session.
func (s *Service) Open(ctx context.Context, device auth.DevicePrincipal, staff auth.StaffPrincipal, command OpenCommand) (ShiftSession, error) {
	var opened ShiftSession
	if err := s.withCommandTx(ctx, device, staff, func(txCtx context.Context, tx pgx.Tx, actor preparedActor) error {
		shiftID, err := ensureShiftUUID(command.ShiftSessionID)
		if err != nil {
			return fmt.Errorf("shift session id: %w", err)
		}
		if err := requireNoOpenShift(txCtx, tx, actor); err != nil {
			return err
		}
		event, err := prepareShiftEventMeta(txCtx, tx, actor, command.CommandMeta)
		if err != nil {
			return err
		}
		openedAt := command.OpenedAt
		if openedAt.IsZero() {
			openedAt = event.ClientTS
		}

		opened, err = scanShiftSession(tx.QueryRow(txCtx, `
			INSERT INTO shift_sessions (
				id,
				org_id,
				outlet_id,
				staff_id,
				opened_at,
				status
			)
			VALUES ($1, $2, $3, $4, $5, 'OPEN')
			RETURNING
				id::text,
				org_id::text,
				outlet_id::text,
				staff_id::text,
				opened_at,
				closed_at,
				status,
				counted_cash_minor,
				expected_cash_minor,
				cash_variance_minor,
				created_at,
				updated_at
		`, shiftID, actor.OrgID, actor.OutletID, actor.StaffID, openedAt))
		if err != nil {
			return fmt.Errorf("insert shift session: %w", err)
		}

		payload := map[string]any{
			"shift_session_id": shiftID,
			"staff_id":         actor.StaffID,
			"opened_at":        opened.OpenedAt,
		}
		return appendShiftEvent(txCtx, tx, actor, event, EventShiftOpened, payload)
	}); err != nil {
		return ShiftSession{}, err
	}

	return opened, nil
}

// Close validates the actor and closes an open shift session.
func (s *Service) Close(ctx context.Context, device auth.DevicePrincipal, staff auth.StaffPrincipal, command CloseCommand) (ShiftSession, error) {
	var closed ShiftSession
	if err := s.withCommandTx(ctx, device, staff, func(txCtx context.Context, tx pgx.Tx, actor preparedActor) error {
		shiftID := strings.TrimSpace(command.ShiftSessionID)
		if shiftID == "" {
			return fmt.Errorf("shift session id is required")
		}
		countedCashMinor, err := validateCountedCash(command.CountedCashMinor)
		if err != nil {
			return err
		}
		event, err := prepareShiftEventMeta(txCtx, tx, actor, command.CommandMeta)
		if err != nil {
			return err
		}
		closedAt := command.ClosedAt
		if closedAt.IsZero() {
			closedAt = event.ClientTS
		}
		expectedCashMinor, err := expectedCashMinorForShift(txCtx, tx, actor, shiftID)
		if err != nil {
			return err
		}
		cashVarianceMinor := countedCashMinor - expectedCashMinor

		closed, err = scanShiftSession(tx.QueryRow(txCtx, `
			UPDATE shift_sessions
			SET
				closed_at = $5,
				counted_cash_minor = $6,
				expected_cash_minor = $7,
				cash_variance_minor = $8,
				status = 'CLOSED',
				updated_at = now()
			WHERE org_id = $1
				AND outlet_id = $2
				AND staff_id = $3
				AND id = $4
				AND status = 'OPEN'
				AND closed_at IS NULL
			RETURNING
				id::text,
				org_id::text,
				outlet_id::text,
				staff_id::text,
				opened_at,
				closed_at,
				status,
				counted_cash_minor,
				expected_cash_minor,
				cash_variance_minor,
				created_at,
				updated_at
		`, actor.OrgID, actor.OutletID, actor.StaffID, shiftID, closedAt, countedCashMinor, expectedCashMinor, cashVarianceMinor))
		if err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("open shift session does not exist")
			}
			return fmt.Errorf("close shift session: %w", err)
		}

		payload := map[string]any{
			"shift_session_id":    shiftID,
			"staff_id":            actor.StaffID,
			"opened_at":           closed.OpenedAt,
			"closed_at":           closed.ClosedAt,
			"counted_cash_minor":  countedCashMinor,
			"expected_cash_minor": expectedCashMinor,
			"cash_variance_minor": cashVarianceMinor,
		}
		if err := appendShiftEvent(txCtx, tx, actor, event, EventShiftClosed, payload); err != nil {
			return err
		}
		return emitCashVarianceSignal(txCtx, tx, actor, event, closed, countedCashMinor, expectedCashMinor, cashVarianceMinor)
	}); err != nil {
		return ShiftSession{}, err
	}

	return closed, nil
}

func (s *Service) withCommandTx(ctx context.Context, device auth.DevicePrincipal, staff auth.StaffPrincipal, fn func(context.Context, pgx.Tx, preparedActor) error) error {
	if s == nil || s.database == nil {
		return fmt.Errorf("shift service is not configured")
	}
	if fn == nil {
		return fmt.Errorf("shift command transaction function is nil")
	}
	actor, err := prepareShiftActor(device, staff)
	if err != nil {
		return err
	}

	return s.database.Tx(db.ContextWithTenant(ctx, actor.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		if err := requireActiveShiftActor(txCtx, tx, actor); err != nil {
			return err
		}
		return fn(txCtx, tx, actor)
	})
}

func prepareShiftActor(device auth.DevicePrincipal, staff auth.StaffPrincipal) (preparedActor, error) {
	actor := preparedActor{
		OrgID:    strings.TrimSpace(staff.OrgID),
		OutletID: strings.TrimSpace(staff.OutletID),
		DeviceID: strings.TrimSpace(staff.DeviceID),
		StaffID:  strings.TrimSpace(staff.StaffID),
		Role:     strings.ToUpper(strings.TrimSpace(staff.Role)),
	}
	if actor.OrgID == "" || actor.OutletID == "" || actor.DeviceID == "" || actor.StaffID == "" || actor.Role == "" {
		return preparedActor{}, fmt.Errorf("staff session principal is required")
	}
	if strings.TrimSpace(device.OrgID) != actor.OrgID || strings.TrimSpace(device.OutletID) != actor.OutletID || strings.TrimSpace(device.DeviceID) != actor.DeviceID {
		return preparedActor{}, fmt.Errorf("staff session does not match device")
	}

	return actor, nil
}

func requireActiveShiftActor(ctx context.Context, tx pgx.Tx, actor preparedActor) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM staff s
			JOIN devices d ON d.org_id = s.org_id
			WHERE s.org_id = $1
				AND s.id = $2
				AND s.current_outlet_id = $3
				AND s.status = 'ACTIVE'
				AND d.id = $4
				AND d.outlet_id = $3
				AND d.status = 'ACTIVE'
		)
	`, actor.OrgID, actor.StaffID, actor.OutletID, actor.DeviceID).Scan(&exists); err != nil {
		return fmt.Errorf("check shift actor: %w", err)
	}
	if !exists {
		return fmt.Errorf("active staff/device actor is required")
	}

	return nil
}

func requireNoOpenShift(ctx context.Context, tx pgx.Tx, actor preparedActor) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM shift_sessions
			WHERE org_id = $1
				AND outlet_id = $2
				AND staff_id = $3
				AND status = 'OPEN'
		)
	`, actor.OrgID, actor.OutletID, actor.StaffID).Scan(&exists); err != nil {
		return fmt.Errorf("check open shift session: %w", err)
	}
	if exists {
		return fmt.Errorf("staff already has an open shift session")
	}

	return nil
}

func validateCountedCash(countedCashMinor *int64) (int64, error) {
	if countedCashMinor == nil {
		return 0, fmt.Errorf("counted cash is required")
	}
	if *countedCashMinor < 0 {
		return 0, fmt.Errorf("counted cash must be non-negative")
	}

	return *countedCashMinor, nil
}

func expectedCashMinorForShift(ctx context.Context, tx pgx.Tx, actor preparedActor, shiftSessionID string) (int64, error) {
	var expectedCashMinor int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(p.amount_minor), 0)::bigint
		FROM payments p
		JOIN bills b ON b.org_id = p.org_id
			AND b.id = p.bill_id
		WHERE b.org_id = $1
			AND b.outlet_id = $2
			AND b.staff_id = $3
			AND b.shift_session_id = $4
			AND upper(p.mode) = 'CASH'
	`, actor.OrgID, actor.OutletID, actor.StaffID, shiftSessionID).Scan(&expectedCashMinor); err != nil {
		return 0, fmt.Errorf("compute expected cash: %w", err)
	}

	return expectedCashMinor, nil
}

func emitCashVarianceSignal(ctx context.Context, tx pgx.Tx, actor preparedActor, event emittedShiftEvent, shift ShiftSession, countedCashMinor int64, expectedCashMinor int64, cashVarianceMinor int64) error {
	if absInt64(cashVarianceMinor) <= defaultCashVarianceThresholdMinor {
		return nil
	}

	payload, err := json.Marshal(map[string]any{
		"signal":              CashVarianceTopic,
		"event_id":            event.EventID,
		"org_id":              actor.OrgID,
		"outlet_id":           actor.OutletID,
		"staff_id":            actor.StaffID,
		"shift_session_id":    shift.ID,
		"opened_at":           shift.OpenedAt,
		"closed_at":           shift.ClosedAt,
		"counted_cash_minor":  countedCashMinor,
		"expected_cash_minor": expectedCashMinor,
		"cash_variance_minor": cashVarianceMinor,
		"threshold_minor":     defaultCashVarianceThresholdMinor,
	})
	if err != nil {
		return fmt.Errorf("marshal cash variance signal: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox (org_id, topic, payload)
		SELECT $1, $2, $3::jsonb
		WHERE NOT EXISTS (
			SELECT 1
			FROM outbox
			WHERE org_id = $1
				AND topic = $2
				AND payload->>'shift_session_id' = $4
		)
	`, actor.OrgID, CashVarianceTopic, string(payload), shift.ID); err != nil {
		return fmt.Errorf("emit cash variance signal: %w", err)
	}

	return nil
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}

	return value
}

func prepareShiftEventMeta(ctx context.Context, tx pgx.Tx, actor preparedActor, meta CommandMeta) (emittedShiftEvent, error) {
	eventID, err := ensureShiftUUID(meta.EventID)
	if err != nil {
		return emittedShiftEvent{}, fmt.Errorf("event id: %w", err)
	}
	localSeq := meta.LocalSeq
	if localSeq < 0 {
		return emittedShiftEvent{}, fmt.Errorf("local_seq must be non-negative")
	}
	if localSeq == 0 {
		localSeq, err = nextShiftLocalSeq(ctx, tx, actor.DeviceID)
		if err != nil {
			return emittedShiftEvent{}, err
		}
	}
	clientTS := meta.ClientTS
	if clientTS.IsZero() {
		clientTS = time.Now().UTC()
	}

	return emittedShiftEvent{
		EventID:  eventID,
		LocalSeq: localSeq,
		ClientTS: clientTS,
	}, nil
}

func appendShiftEvent(ctx context.Context, tx pgx.Tx, actor preparedActor, event emittedShiftEvent, eventType string, payload any) error {
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal shift event payload: %w", err)
	}

	eventType = strings.ToUpper(strings.TrimSpace(eventType))
	var serverSeq int64
	if err := tx.QueryRow(ctx, `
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
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, NULL)
		RETURNING server_seq
	`,
		event.EventID,
		actor.OrgID,
		actor.OutletID,
		actor.DeviceID,
		actor.StaffID,
		event.LocalSeq,
		event.ClientTS,
		eventType,
		shiftCommandSchemaVersion,
		string(payloadBytes),
	).Scan(&serverSeq); err != nil {
		return fmt.Errorf("insert shift event: %w", err)
	}

	outboxPayload, err := json.Marshal(map[string]any{
		"event_id":       event.EventID,
		"org_id":         actor.OrgID,
		"outlet_id":      actor.OutletID,
		"device_id":      actor.DeviceID,
		"staff_id":       actor.StaffID,
		"local_seq":      event.LocalSeq,
		"server_seq":     serverSeq,
		"client_ts":      event.ClientTS,
		"type":           eventType,
		"schema_version": shiftCommandSchemaVersion,
	})
	if err != nil {
		return fmt.Errorf("marshal shift event outbox payload: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox (org_id, topic, payload)
		VALUES ($1, $2, $3::jsonb)
	`, actor.OrgID, shiftEventTopic(eventType), string(outboxPayload)); err != nil {
		return fmt.Errorf("insert shift event outbox row: %w", err)
	}

	return nil
}

func nextShiftLocalSeq(ctx context.Context, tx pgx.Tx, deviceID string) (int64, error) {
	if _, err := tx.Exec(ctx, `
		SELECT 1
		FROM devices
		WHERE id = $1
		FOR UPDATE
	`, deviceID); err != nil {
		return 0, fmt.Errorf("lock shift command device: %w", err)
	}

	var nextSeq int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(max(local_seq), 0) + 1
		FROM events
		WHERE device_id = $1
	`, deviceID).Scan(&nextSeq); err != nil {
		return 0, fmt.Errorf("allocate shift local_seq: %w", err)
	}
	if nextSeq <= 0 {
		return 0, fmt.Errorf("allocated local_seq is invalid")
	}

	return nextSeq, nil
}

func scanShiftSession(row pgx.Row) (ShiftSession, error) {
	var shift ShiftSession
	var closedAt pgtype.Timestamptz
	var countedCash pgtype.Int8
	var expectedCash pgtype.Int8
	var variance pgtype.Int8
	if err := row.Scan(
		&shift.ID,
		&shift.OrgID,
		&shift.OutletID,
		&shift.StaffID,
		&shift.OpenedAt,
		&closedAt,
		&shift.Status,
		&countedCash,
		&expectedCash,
		&variance,
		&shift.CreatedAt,
		&shift.UpdatedAt,
	); err != nil {
		return ShiftSession{}, err
	}
	shift.ClosedAt = timeFromPG(closedAt)
	shift.CountedCashMinor = int64FromPG(countedCash)
	shift.ExpectedCashMinor = int64FromPG(expectedCash)
	shift.CashVarianceMinor = int64FromPG(variance)

	return shift, nil
}

func timeFromPG(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	instant := value.Time

	return &instant
}

func int64FromPG(value pgtype.Int8) *int64 {
	if !value.Valid {
		return nil
	}
	number := value.Int64

	return &number
}

func shiftEventTopic(eventType string) string {
	return "events." + strings.ToLower(strings.TrimSpace(eventType))
}

func ensureShiftUUID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value != "" {
		return value, nil
	}

	return newShiftUUID()
}

func newShiftUUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16]), nil
}

func decodeShiftJSON(r *http.Request, target any) error {
	defer func() {
		_ = r.Body.Close()
	}()
	return json.NewDecoder(r.Body).Decode(target)
}

func shiftPrincipalsFromRequest(w http.ResponseWriter, r *http.Request) (auth.DevicePrincipal, auth.StaffPrincipal, bool) {
	device, ok := auth.DevicePrincipalFromContext(r.Context())
	if !ok {
		writeShiftError(w, http.StatusUnauthorized, "device authentication required")
		return auth.DevicePrincipal{}, auth.StaffPrincipal{}, false
	}
	staff, ok := auth.StaffPrincipalFromContext(r.Context())
	if !ok {
		writeShiftError(w, http.StatusUnauthorized, "staff session required")
		return auth.DevicePrincipal{}, auth.StaffPrincipal{}, false
	}

	return device, staff, true
}

func writeShiftServiceError(w http.ResponseWriter, err error) {
	message := strings.TrimSpace(err.Error())
	if message == "" {
		message = "invalid shift command"
	}
	writeShiftError(w, http.StatusBadRequest, message)
}

func writeShiftError(w http.ResponseWriter, status int, message string) {
	writeShiftJSON(w, status, map[string]string{"error": message})
}

func writeShiftJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write shift json response", "error", err)
	}
}

func errorsIsNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}
