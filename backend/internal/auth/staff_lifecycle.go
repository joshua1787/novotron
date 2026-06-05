package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/audit"
	"novotron/backend/internal/db"
	httplog "novotron/backend/internal/httpx/log"
)

const (
	inactiveStaffStatus = "INACTIVE"

	staffCreatedAuditAction     = "staff.created"
	staffDeactivatedAuditAction = "staff.deactivated"
	staffReactivatedAuditAction = "staff.reactivated"
	staffTransferredAuditAction = "staff.transferred"
)

var (
	// ErrStaffNotFound means the staff member is absent or hidden by tenant RLS.
	ErrStaffNotFound = errors.New("staff not found")
	// ErrInvalidStaffRequest means the staff lifecycle request is invalid.
	ErrInvalidStaffRequest = errors.New("invalid staff request")
)

// StaffMember is a stable staff identity. The ID is never recycled or keyed from display name.
type StaffMember struct {
	ID              string     `json:"id"`
	CurrentOutletID *string    `json:"current_outlet_id,omitempty"`
	Role            string     `json:"role"`
	DisplayName     string     `json:"display_name"`
	Status          string     `json:"status"`
	ConsentGivenAt  *time.Time `json:"consent_given_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// StaffOutletHistory records where a staff member was assigned over time.
type StaffOutletHistory struct {
	ID       string     `json:"id"`
	OutletID string     `json:"outlet_id"`
	FromTS   time.Time  `json:"from_ts"`
	ToTS     *time.Time `json:"to_ts,omitempty"`
}

// StaffLifecycleResponse returns staff state with assignment history.
type StaffLifecycleResponse struct {
	Staff   StaffMember          `json:"staff"`
	History []StaffOutletHistory `json:"history"`
}

type createStaffRequest struct {
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	PIN         string `json:"pin"`
	OutletID    string `json:"outlet_id"`
}

type transferStaffRequest struct {
	OutletID string `json:"outlet_id"`
}

type reactivateStaffRequest struct {
	OutletID    string  `json:"outlet_id"`
	DisplayName *string `json:"display_name"`
	Role        *string `json:"role"`
	PIN         *string `json:"pin"`
}

// HandleCreateStaff processes POST /v1/staff.
func (s *Service) HandleCreateStaff(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request createStaffRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	response, err := s.CreateStaff(r.Context(), principal, staffRequestID(r), request)
	if err != nil {
		writeStaffLifecycleError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, response)
}

// HandleGetStaff processes GET /v1/staff/{id}.
func (s *Service) HandleGetStaff(w http.ResponseWriter, r *http.Request) {
	response, err := s.GetStaff(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeStaffLifecycleError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// HandleDeactivateStaff processes POST /v1/staff/{id}/deactivate.
func (s *Service) HandleDeactivateStaff(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	response, err := s.DeactivateStaff(r.Context(), principal, staffRequestID(r), chi.URLParam(r, "id"))
	if err != nil {
		writeStaffLifecycleError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// HandleReactivateStaff processes POST /v1/staff/{id}/reactivate.
func (s *Service) HandleReactivateStaff(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request reactivateStaffRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	response, err := s.ReactivateStaff(r.Context(), principal, staffRequestID(r), chi.URLParam(r, "id"), request)
	if err != nil {
		writeStaffLifecycleError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// HandleTransferStaff processes POST /v1/staff/{id}/transfer.
func (s *Service) HandleTransferStaff(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request transferStaffRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	response, err := s.TransferStaff(r.Context(), principal, staffRequestID(r), chi.URLParam(r, "id"), request)
	if err != nil {
		writeStaffLifecycleError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// CreateStaff creates a stable staff identity and opens its first outlet assignment.
func (s *Service) CreateStaff(ctx context.Context, principal Principal, requestID string, request createStaffRequest) (StaffLifecycleResponse, error) {
	if err := s.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	if err := principal.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	normalized, err := normalizeCreateStaff(request)
	if err != nil {
		return StaffLifecycleResponse{}, err
	}
	pinHash, err := HashPIN(normalized.PIN)
	if err != nil {
		return StaffLifecycleResponse{}, fmt.Errorf("hash staff PIN: %w", err)
	}

	now := s.currentTime()
	var response StaffLifecycleResponse
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		if err := ensureStaffOutletVisible(txCtx, tx, normalized.OutletID); err != nil {
			return err
		}

		staff, err := insertStaff(txCtx, tx, principal.OrgID, normalized, pinHash, now)
		if err != nil {
			return err
		}
		if err := insertStaffOutletHistory(txCtx, tx, principal.OrgID, staff.ID, normalized.OutletID, now); err != nil {
			return err
		}

		response, err = queryStaffLifecycle(txCtx, tx, staff.ID)
		if err != nil {
			return err
		}
		return recordStaffAudit(txCtx, tx, principal, requestID, staffCreatedAuditAction, staff.ID, nil, response.Staff, map[string]any{
			"history": response.History,
		})
	})
	if err != nil {
		return StaffLifecycleResponse{}, err
	}

	return response, nil
}

// GetStaff returns a tenant-visible staff identity with outlet assignment history.
func (s *Service) GetStaff(ctx context.Context, staffID string) (StaffLifecycleResponse, error) {
	if err := s.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	staffID, err := requireStaffUUID(staffID)
	if err != nil {
		return StaffLifecycleResponse{}, fmt.Errorf("%w: staff_id", ErrInvalidStaffRequest)
	}

	var response StaffLifecycleResponse
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		var err error
		response, err = queryStaffLifecycle(txCtx, tx, staffID)
		return err
	})
	if err != nil {
		return StaffLifecycleResponse{}, err
	}

	return response, nil
}

// DeactivateStaff marks a staff identity inactive and closes its current outlet assignment.
func (s *Service) DeactivateStaff(ctx context.Context, principal Principal, requestID string, staffID string) (StaffLifecycleResponse, error) {
	if err := s.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	if err := principal.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	staffID, err := requireStaffUUID(staffID)
	if err != nil {
		return StaffLifecycleResponse{}, fmt.Errorf("%w: staff_id", ErrInvalidStaffRequest)
	}

	var response StaffLifecycleResponse
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		before, err := queryStaffLifecycleForUpdate(txCtx, tx, staffID)
		if err != nil {
			return err
		}
		if before.Staff.Status == inactiveStaffStatus {
			response = before
			return nil
		}

		closeAt, err := closeCurrentStaffOutletHistory(txCtx, tx, principal.OrgID, staffID, s.currentTime())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(txCtx, `
			UPDATE staff
			SET status = $2,
				current_outlet_id = NULL
			WHERE id = $1
		`, staffID, inactiveStaffStatus); err != nil {
			return fmt.Errorf("deactivate staff: %w", err)
		}

		response, err = queryStaffLifecycle(txCtx, tx, staffID)
		if err != nil {
			return err
		}
		return recordStaffAudit(txCtx, tx, principal, requestID, staffDeactivatedAuditAction, staffID, before.Staff, response.Staff, map[string]any{
			"closed_at": closeAt,
			"history":   response.History,
		})
	})
	if err != nil {
		return StaffLifecycleResponse{}, err
	}

	return response, nil
}

// ReactivateStaff reuses the same staff ID and opens a new outlet assignment.
func (s *Service) ReactivateStaff(ctx context.Context, principal Principal, requestID string, staffID string, request reactivateStaffRequest) (StaffLifecycleResponse, error) {
	if err := s.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	if err := principal.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	staffID, err := requireStaffUUID(staffID)
	if err != nil {
		return StaffLifecycleResponse{}, fmt.Errorf("%w: staff_id", ErrInvalidStaffRequest)
	}
	normalized, err := normalizeReactivateStaff(request)
	if err != nil {
		return StaffLifecycleResponse{}, err
	}
	pinHash := ""
	if normalized.PIN != nil {
		pinHash, err = HashPIN(*normalized.PIN)
		if err != nil {
			return StaffLifecycleResponse{}, fmt.Errorf("hash staff PIN: %w", err)
		}
	}

	var response StaffLifecycleResponse
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		before, err := queryStaffLifecycleForUpdate(txCtx, tx, staffID)
		if err != nil {
			return err
		}
		if err := ensureStaffOutletVisible(txCtx, tx, normalized.OutletID); err != nil {
			return err
		}
		if before.Staff.Status == activeStaffStatus && before.Staff.CurrentOutletID != nil {
			return ErrInvalidStaffRequest
		}

		displayName := before.Staff.DisplayName
		if normalized.DisplayName != nil {
			displayName = *normalized.DisplayName
		}
		role := before.Staff.Role
		if normalized.Role != nil {
			role = *normalized.Role
		}

		if _, err := tx.Exec(txCtx, `
			UPDATE staff
			SET status = $2,
				current_outlet_id = $3,
				display_name = $4,
				role = $5,
				pin_hash = CASE WHEN NULLIF($6, '') IS NULL THEN pin_hash ELSE $6 END
			WHERE id = $1
		`, staffID, activeStaffStatus, normalized.OutletID, displayName, role, pinHash); err != nil {
			return fmt.Errorf("reactivate staff: %w", err)
		}
		reactivatedAt := nextHistoryBoundary(before.History, s.currentTime())
		if err := insertStaffOutletHistory(txCtx, tx, principal.OrgID, staffID, normalized.OutletID, reactivatedAt); err != nil {
			return err
		}

		response, err = queryStaffLifecycle(txCtx, tx, staffID)
		if err != nil {
			return err
		}
		return recordStaffAudit(txCtx, tx, principal, requestID, staffReactivatedAuditAction, staffID, before.Staff, response.Staff, map[string]any{
			"history": response.History,
		})
	})
	if err != nil {
		return StaffLifecycleResponse{}, err
	}

	return response, nil
}

// TransferStaff moves an active staff member to another outlet and updates history.
func (s *Service) TransferStaff(ctx context.Context, principal Principal, requestID string, staffID string, request transferStaffRequest) (StaffLifecycleResponse, error) {
	if err := s.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	if err := principal.validate(); err != nil {
		return StaffLifecycleResponse{}, err
	}
	staffID, err := requireStaffUUID(staffID)
	if err != nil {
		return StaffLifecycleResponse{}, fmt.Errorf("%w: staff_id", ErrInvalidStaffRequest)
	}
	outletID, err := requireStaffUUID(request.OutletID)
	if err != nil {
		return StaffLifecycleResponse{}, fmt.Errorf("%w: outlet_id", ErrInvalidStaffRequest)
	}

	var response StaffLifecycleResponse
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		before, err := queryStaffLifecycleForUpdate(txCtx, tx, staffID)
		if err != nil {
			return err
		}
		if before.Staff.Status != activeStaffStatus || before.Staff.CurrentOutletID == nil {
			return ErrInvalidStaffRequest
		}
		fromOutletID := *before.Staff.CurrentOutletID
		if fromOutletID == outletID {
			return ErrInvalidStaffRequest
		}
		if err := ensureStaffOutletVisible(txCtx, tx, outletID); err != nil {
			return err
		}

		transferAt, err := closeCurrentStaffOutletHistory(txCtx, tx, principal.OrgID, staffID, s.currentTime())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(txCtx, `
			UPDATE staff
			SET current_outlet_id = $2
			WHERE id = $1
		`, staffID, outletID); err != nil {
			return fmt.Errorf("transfer staff: %w", err)
		}
		if err := insertStaffOutletHistory(txCtx, tx, principal.OrgID, staffID, outletID, transferAt); err != nil {
			return err
		}

		response, err = queryStaffLifecycle(txCtx, tx, staffID)
		if err != nil {
			return err
		}
		return recordStaffAudit(txCtx, tx, principal, requestID, staffTransferredAuditAction, staffID, before.Staff, response.Staff, map[string]any{
			"from_outlet_id": fromOutletID,
			"to_outlet_id":   outletID,
			"transferred_at": transferAt,
			"history":        response.History,
		})
	})
	if err != nil {
		return StaffLifecycleResponse{}, err
	}

	return response, nil
}

func normalizeCreateStaff(request createStaffRequest) (createStaffRequest, error) {
	displayName, err := normalizeStaffDisplayName(request.DisplayName)
	if err != nil {
		return createStaffRequest{}, err
	}
	role, err := normalizeStaffRole(request.Role)
	if err != nil {
		return createStaffRequest{}, err
	}
	pin, err := normalizeStaffPIN(request.PIN)
	if err != nil {
		return createStaffRequest{}, err
	}
	outletID, err := requireStaffUUID(request.OutletID)
	if err != nil {
		return createStaffRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidStaffRequest)
	}

	return createStaffRequest{
		DisplayName: displayName,
		Role:        role,
		PIN:         pin,
		OutletID:    outletID,
	}, nil
}

func normalizeReactivateStaff(request reactivateStaffRequest) (reactivateStaffRequest, error) {
	outletID, err := requireStaffUUID(request.OutletID)
	if err != nil {
		return reactivateStaffRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidStaffRequest)
	}
	normalized := reactivateStaffRequest{OutletID: outletID}
	if request.DisplayName != nil {
		displayName, err := normalizeStaffDisplayName(*request.DisplayName)
		if err != nil {
			return reactivateStaffRequest{}, err
		}
		normalized.DisplayName = &displayName
	}
	if request.Role != nil {
		role, err := normalizeStaffRole(*request.Role)
		if err != nil {
			return reactivateStaffRequest{}, err
		}
		normalized.Role = &role
	}
	if request.PIN != nil {
		pin, err := normalizeStaffPIN(*request.PIN)
		if err != nil {
			return reactivateStaffRequest{}, err
		}
		normalized.PIN = &pin
	}

	return normalized, nil
}

func normalizeStaffDisplayName(value string) (string, error) {
	value = strings.Join(strings.Fields(value), " ")
	if value == "" || len(value) > 120 {
		return "", fmt.Errorf("%w: display_name", ErrInvalidStaffRequest)
	}

	return value, nil
}

func normalizeStaffRole(value string) (string, error) {
	value = strings.ToUpper(strings.TrimSpace(value))
	switch value {
	case "WAITER", "CASHIER", "MANAGER", "CHEF":
		return value, nil
	default:
		return "", fmt.Errorf("%w: role", ErrInvalidStaffRequest)
	}
}

func normalizeStaffPIN(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) < 4 || len(value) > 8 {
		return "", fmt.Errorf("%w: pin", ErrInvalidStaffRequest)
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return "", fmt.Errorf("%w: pin", ErrInvalidStaffRequest)
		}
	}

	return value, nil
}

func insertStaff(ctx context.Context, tx pgx.Tx, orgID string, request createStaffRequest, pinHash string, now time.Time) (StaffMember, error) {
	row := tx.QueryRow(ctx, `
		INSERT INTO staff (
			org_id,
			current_outlet_id,
			role,
			display_name,
			pin_hash,
			status,
			consent_given_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id::text, current_outlet_id::text, role, display_name, status, consent_given_at, created_at
	`, orgID, request.OutletID, request.Role, request.DisplayName, pinHash, activeStaffStatus, now)

	return scanStaffMember(row)
}

func queryStaffLifecycle(ctx context.Context, tx pgx.Tx, staffID string) (StaffLifecycleResponse, error) {
	staff, err := queryStaffMember(ctx, tx, staffID, false)
	if err != nil {
		return StaffLifecycleResponse{}, err
	}
	history, err := queryStaffOutletHistory(ctx, tx, staffID)
	if err != nil {
		return StaffLifecycleResponse{}, err
	}

	return StaffLifecycleResponse{
		Staff:   staff,
		History: history,
	}, nil
}

func queryStaffLifecycleForUpdate(ctx context.Context, tx pgx.Tx, staffID string) (StaffLifecycleResponse, error) {
	staff, err := queryStaffMember(ctx, tx, staffID, true)
	if err != nil {
		return StaffLifecycleResponse{}, err
	}
	history, err := queryStaffOutletHistory(ctx, tx, staffID)
	if err != nil {
		return StaffLifecycleResponse{}, err
	}

	return StaffLifecycleResponse{
		Staff:   staff,
		History: history,
	}, nil
}

func queryStaffMember(ctx context.Context, tx pgx.Tx, staffID string, forUpdate bool) (StaffMember, error) {
	sql := `
		SELECT id::text,
			current_outlet_id::text,
			role,
			display_name,
			status,
			consent_given_at,
			created_at
		FROM staff
		WHERE id = $1`
	if forUpdate {
		sql += ` FOR UPDATE`
	}

	staff, err := scanStaffMember(tx.QueryRow(ctx, sql, staffID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StaffMember{}, ErrStaffNotFound
		}
		return StaffMember{}, err
	}

	return staff, nil
}

func queryStaffOutletHistory(ctx context.Context, tx pgx.Tx, staffID string) ([]StaffOutletHistory, error) {
	rows, err := tx.Query(ctx, `
		SELECT id::text, outlet_id::text, from_ts, to_ts
		FROM staff_outlet_history
		WHERE staff_id = $1
		ORDER BY from_ts, id
	`, staffID)
	if err != nil {
		return nil, fmt.Errorf("query staff outlet history: %w", err)
	}
	defer rows.Close()

	history := []StaffOutletHistory{}
	for rows.Next() {
		record, err := scanStaffOutletHistory(rows)
		if err != nil {
			return nil, err
		}
		history = append(history, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query staff outlet history rows: %w", err)
	}

	return history, nil
}

func closeCurrentStaffOutletHistory(ctx context.Context, tx pgx.Tx, orgID string, staffID string, now time.Time) (time.Time, error) {
	var openFrom time.Time
	err := tx.QueryRow(ctx, `
		SELECT from_ts
		FROM staff_outlet_history
		WHERE org_id = $1
		  AND staff_id = $2
		  AND to_ts IS NULL
		ORDER BY from_ts DESC
		LIMIT 1
		FOR UPDATE
	`, orgID, staffID).Scan(&openFrom)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return now, nil
		}
		return time.Time{}, fmt.Errorf("load open staff outlet history: %w", err)
	}
	closeAt := now
	if !closeAt.After(openFrom) {
		closeAt = openFrom.Add(time.Millisecond)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE staff_outlet_history
		SET to_ts = $3
		WHERE org_id = $1
		  AND staff_id = $2
		  AND to_ts IS NULL
	`, orgID, staffID, closeAt); err != nil {
		return time.Time{}, fmt.Errorf("close staff outlet history: %w", err)
	}

	return closeAt, nil
}

func insertStaffOutletHistory(ctx context.Context, tx pgx.Tx, orgID string, staffID string, outletID string, fromTS time.Time) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO staff_outlet_history (org_id, staff_id, outlet_id, from_ts)
		VALUES ($1, $2, $3, $4)
	`, orgID, staffID, outletID, fromTS); err != nil {
		return fmt.Errorf("insert staff outlet history: %w", err)
	}

	return nil
}

func ensureStaffOutletVisible(ctx context.Context, tx pgx.Tx, outletID string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM outlets
			WHERE id = $1
		)
	`, outletID).Scan(&exists); err != nil {
		return fmt.Errorf("check outlet visibility: %w", err)
	}
	if !exists {
		return fmt.Errorf("%w: outlet_id", ErrInvalidStaffRequest)
	}

	return nil
}

func nextHistoryBoundary(history []StaffOutletHistory, now time.Time) time.Time {
	next := now
	for _, record := range history {
		if record.ToTS != nil && !next.After(*record.ToTS) {
			next = record.ToTS.Add(time.Millisecond)
		}
		if !next.After(record.FromTS) {
			next = record.FromTS.Add(time.Millisecond)
		}
	}

	return next
}

func recordStaffAudit(ctx context.Context, tx pgx.Tx, principal Principal, requestID string, action string, staffID string, before any, after any, extra map[string]any) error {
	afterObject := map[string]any{"staff": after}
	for key, value := range extra {
		afterObject[key] = value
	}
	beforeObject := map[string]any{}
	if before != nil {
		beforeObject["staff"] = before
	}

	return audit.Record(ctx, tx, audit.Event{
		OrgID:       principal.OrgID,
		ActorUserID: principal.UserID,
		Action:      action,
		TargetType:  "staff",
		TargetID:    staffID,
		Before:      beforeObject,
		After:       afterObject,
		RequestID:   requestID,
	})
}

func scanStaffMember(row interface {
	Scan(dest ...any) error
}) (StaffMember, error) {
	var staff StaffMember
	var currentOutletID pgtype.Text
	var consentGivenAt pgtype.Timestamptz
	if err := row.Scan(
		&staff.ID,
		&currentOutletID,
		&staff.Role,
		&staff.DisplayName,
		&staff.Status,
		&consentGivenAt,
		&staff.CreatedAt,
	); err != nil {
		return StaffMember{}, err
	}
	staff.CurrentOutletID = textPtr(currentOutletID)
	staff.ConsentGivenAt = timePtr(consentGivenAt)

	return staff, nil
}

func scanStaffOutletHistory(row interface {
	Scan(dest ...any) error
}) (StaffOutletHistory, error) {
	var history StaffOutletHistory
	var toTS pgtype.Timestamptz
	if err := row.Scan(
		&history.ID,
		&history.OutletID,
		&history.FromTS,
		&toTS,
	); err != nil {
		return StaffOutletHistory{}, fmt.Errorf("scan staff outlet history: %w", err)
	}
	history.ToTS = timePtr(toTS)

	return history, nil
}

func requireStaffUUID(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) != 36 {
		return "", fmt.Errorf("uuid length")
	}
	for index, char := range value {
		switch index {
		case 8, 13, 18, 23:
			if char != '-' {
				return "", fmt.Errorf("uuid hyphen")
			}
		default:
			if !isStaffUUIDHex(char) {
				return "", fmt.Errorf("uuid hex")
			}
		}
	}

	return value, nil
}

func isStaffUUIDHex(char rune) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f'
}

func textPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	text := value.String

	return &text
}

func timePtr(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time

	return &t
}

func staffRequestID(r *http.Request) string {
	requestID := httplog.RequestIDFromContext(r.Context())
	if strings.TrimSpace(requestID) != "" {
		return requestID
	}
	requestID = strings.TrimSpace(r.Header.Get(httplog.RequestIDHeader))
	if requestID != "" {
		return requestID
	}

	return "staff-request"
}

func writeStaffLifecycleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrStaffNotFound):
		writeError(w, http.StatusNotFound, "staff not found")
	case errors.Is(err, ErrInvalidStaffRequest):
		writeError(w, http.StatusBadRequest, "invalid staff request")
	default:
		slog.Default().Error("staff lifecycle service failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}
