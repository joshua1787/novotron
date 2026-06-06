// Package dpdp owns consent evidence, data export, erasure, and retention controls.
package dpdp

import (
	"context"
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

	"novotron/backend/internal/audit"
	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	httplog "novotron/backend/internal/httpx/log"
)

const (
	// RetentionJobKind is the worker job kind for scheduled DPDP anonymization.
	RetentionJobKind = "dpdp.retention_anonymize"

	activeStaffStatus   = "ACTIVE"
	inactiveStaffStatus = "INACTIVE"

	defaultRetentionDays = 365

	staffPIIErasedAuditAction          = "dpdp.staff_pii_erased"
	retentionStaffPIIErasedAuditAction = "dpdp.retention_staff_pii_erased"
	defaultEraseReason                 = "owner-requested DPDP erasure"
	retentionEraseReason               = "DPDP retention period elapsed"
	retentionRequestID                 = "dpdp-retention-job"
)

var (
	// ErrStaffNotFound means the staff row is absent or hidden by tenant RLS.
	ErrStaffNotFound = errors.New("staff not found")
	// ErrInvalidRequest means the DPDP command cannot be executed safely.
	ErrInvalidRequest = errors.New("invalid dpdp request")
)

// Service implements DPDP export, erasure, and retention workflows.
type Service struct {
	database      *db.DB
	retentionDays int
	now           func() time.Time
}

// NewService creates a DPDP service backed by the application database role.
func NewService(database *db.DB, retentionDays int) *Service {
	if retentionDays <= 0 {
		retentionDays = defaultRetentionDays
	}

	return &Service{
		database:      database,
		retentionDays: retentionDays,
		now:           time.Now,
	}
}

// StaffPIIExport is the tenant-scoped staff PII bundle returned for DPDP export.
type StaffPIIExport struct {
	ID                string               `json:"id"`
	OrgID             string               `json:"org_id"`
	CurrentOutletID   *string              `json:"current_outlet_id,omitempty"`
	Role              string               `json:"role"`
	DisplayName       string               `json:"display_name"`
	Status            string               `json:"status"`
	ConsentGivenAt    *time.Time           `json:"consent_given_at,omitempty"`
	PIIErasedAt       *time.Time           `json:"pii_erased_at,omitempty"`
	PIIErasureReason  *string              `json:"pii_erasure_reason,omitempty"`
	CreatedAt         time.Time            `json:"created_at"`
	OutletAssignments []StaffOutletHistory `json:"outlet_assignments"`
}

// StaffOutletHistory is an outlet assignment retained as operational evidence.
type StaffOutletHistory struct {
	ID       string     `json:"id"`
	OutletID string     `json:"outlet_id"`
	FromTS   time.Time  `json:"from_ts"`
	ToTS     *time.Time `json:"to_ts,omitempty"`
}

// RetentionResult reports what a retention job anonymized.
type RetentionResult struct {
	OrgID          string   `json:"org_id"`
	ErasedStaffIDs []string `json:"erased_staff_ids"`
	Count          int      `json:"count"`
}

type eraseStaffPIIRequest struct {
	Reason string `json:"reason"`
}

type retentionPayload struct {
	OrgID       string `json:"org_id"`
	ReferenceTS string `json:"reference_ts"`
}

// HandleExportStaffPII processes GET /v1/staff/{id}/dpdp-export.
func (s *Service) HandleExportStaffPII(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	export, err := s.ExportStaffPII(r.Context(), principal, chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, export)
}

// HandleEraseStaffPII processes POST /v1/staff/{id}/erase-pii.
func (s *Service) HandleEraseStaffPII(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request eraseStaffPIIRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &request); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	export, err := s.EraseStaffPII(r.Context(), principal, chi.URLParam(r, "id"), request.Reason, requestID(r))
	if err != nil {
		writeServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, export)
}

// ExportStaffPII returns the tenant-visible staff PII bundle.
func (s *Service) ExportStaffPII(ctx context.Context, principal auth.Principal, staffID string) (StaffPIIExport, error) {
	if err := s.validate(); err != nil {
		return StaffPIIExport{}, err
	}
	if err := validatePrincipal(principal); err != nil {
		return StaffPIIExport{}, err
	}
	staffID, err := requireUUID(staffID)
	if err != nil {
		return StaffPIIExport{}, fmt.Errorf("%w: staff_id", ErrInvalidRequest)
	}

	var export StaffPIIExport
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		staff, err := queryStaffPII(txCtx, tx, staffID, false)
		if err != nil {
			return err
		}
		history, err := queryStaffOutletHistory(txCtx, tx, staffID)
		if err != nil {
			return err
		}
		staff.OutletAssignments = history
		export = staff
		return nil
	})
	if err != nil {
		return StaffPIIExport{}, err
	}

	return export, nil
}

// EraseStaffPII anonymizes staff personal data in place while preserving stable IDs.
func (s *Service) EraseStaffPII(ctx context.Context, principal auth.Principal, staffID string, reason string, reqID string) (StaffPIIExport, error) {
	if err := s.validate(); err != nil {
		return StaffPIIExport{}, err
	}
	if err := validatePrincipal(principal); err != nil {
		return StaffPIIExport{}, err
	}
	staffID, err := requireUUID(staffID)
	if err != nil {
		return StaffPIIExport{}, fmt.Errorf("%w: staff_id", ErrInvalidRequest)
	}
	reason = normalizeReason(reason, defaultEraseReason)
	reqID = normalizeRequestID(reqID)

	var export StaffPIIExport
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		before, after, changed, err := s.eraseStaffPIIInTx(txCtx, tx, principal.OrgID, staffID, reason)
		if err != nil {
			return err
		}
		export = after
		if !changed {
			return nil
		}

		return audit.Record(txCtx, tx, audit.Event{
			OrgID:       principal.OrgID,
			ActorUserID: principal.UserID,
			Action:      staffPIIErasedAuditAction,
			TargetType:  "staff",
			TargetID:    staffID,
			Before:      map[string]any{"staff": before},
			After:       map[string]any{"staff": after},
			RequestID:   reqID,
		})
	})
	if err != nil {
		return StaffPIIExport{}, err
	}

	return export, nil
}

// HandleRetentionJob anonymizes inactive staff after the configured PII retention window.
func (s *Service) HandleRetentionJob(ctx context.Context, payload []byte) error {
	_, err := s.runRetentionJob(ctx, payload)
	return err
}

func (s *Service) runRetentionJob(ctx context.Context, payload []byte) (RetentionResult, error) {
	if err := s.validate(); err != nil {
		return RetentionResult{}, err
	}

	message, err := decodeRetentionPayload(payload)
	if err != nil {
		return RetentionResult{}, err
	}
	orgID, err := requireUUID(message.OrgID)
	if err != nil {
		return RetentionResult{}, fmt.Errorf("%w: org_id", ErrInvalidRequest)
	}
	reference, err := s.retentionReferenceTime(message.ReferenceTS)
	if err != nil {
		return RetentionResult{}, err
	}
	cutoff := reference.AddDate(0, 0, -s.retentionDays)

	result := RetentionResult{
		OrgID:          orgID,
		ErasedStaffIDs: []string{},
	}
	err = s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		candidates, err := queryRetentionCandidates(txCtx, tx, orgID, cutoff)
		if err != nil {
			return err
		}
		for _, staffID := range candidates {
			before, after, changed, err := s.eraseStaffPIIInTx(txCtx, tx, orgID, staffID, retentionEraseReason)
			if err != nil {
				return err
			}
			if !changed {
				continue
			}
			if err := audit.Record(txCtx, tx, audit.Event{
				OrgID:      orgID,
				Action:     retentionStaffPIIErasedAuditAction,
				TargetType: "staff",
				TargetID:   staffID,
				Before:     map[string]any{"staff": before},
				After:      map[string]any{"staff": after},
				RequestID:  retentionRequestID,
			}); err != nil {
				return err
			}
			result.ErasedStaffIDs = append(result.ErasedStaffIDs, staffID)
		}
		result.Count = len(result.ErasedStaffIDs)
		return nil
	})
	if err != nil {
		return RetentionResult{}, err
	}

	return result, nil
}

func (s *Service) eraseStaffPIIInTx(ctx context.Context, tx pgx.Tx, orgID string, staffID string, reason string) (StaffPIIExport, StaffPIIExport, bool, error) {
	before, err := queryStaffPII(ctx, tx, staffID, true)
	if err != nil {
		return StaffPIIExport{}, StaffPIIExport{}, false, err
	}
	beforeHistory, err := queryStaffOutletHistory(ctx, tx, staffID)
	if err != nil {
		return StaffPIIExport{}, StaffPIIExport{}, false, err
	}
	before.OutletAssignments = beforeHistory
	if before.PIIErasedAt != nil {
		return before, before, false, nil
	}

	now := s.currentTime()
	if err := closeOpenStaffOutletHistory(ctx, tx, orgID, staffID, now); err != nil {
		return StaffPIIExport{}, StaffPIIExport{}, false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE staff
		SET display_name = $2,
			pin_hash = $3,
			current_outlet_id = NULL,
			status = $4,
			pii_erased_at = $5,
			pii_erasure_reason = $6
		WHERE id = $1
	`, staffID, anonymizedDisplayName(staffID), "dpdp-erased:"+staffID, inactiveStaffStatus, now, reason); err != nil {
		return StaffPIIExport{}, StaffPIIExport{}, false, fmt.Errorf("erase staff pii: %w", err)
	}

	after, err := queryStaffPII(ctx, tx, staffID, false)
	if err != nil {
		return StaffPIIExport{}, StaffPIIExport{}, false, err
	}
	afterHistory, err := queryStaffOutletHistory(ctx, tx, staffID)
	if err != nil {
		return StaffPIIExport{}, StaffPIIExport{}, false, err
	}
	after.OutletAssignments = afterHistory

	return before, after, true, nil
}

func (s *Service) validate() error {
	if s == nil || s.database == nil || s.database.Pool() == nil {
		return fmt.Errorf("dpdp service is not configured")
	}
	if s.retentionDays <= 0 {
		return fmt.Errorf("dpdp retention days must be positive")
	}

	return nil
}

func (s *Service) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}

	return time.Now().UTC()
}

func (s *Service) retentionReferenceTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return s.currentTime(), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: reference_ts", ErrInvalidRequest)
	}

	return parsed.UTC(), nil
}

func queryStaffPII(ctx context.Context, tx pgx.Tx, staffID string, forUpdate bool) (StaffPIIExport, error) {
	sql := `
		SELECT id::text,
			org_id::text,
			current_outlet_id::text,
			role,
			display_name,
			status,
			consent_given_at,
			pii_erased_at,
			pii_erasure_reason,
			created_at
		FROM staff
		WHERE id = $1`
	if forUpdate {
		sql += ` FOR UPDATE`
	}

	staff, err := scanStaffPII(tx.QueryRow(ctx, sql, staffID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StaffPIIExport{}, ErrStaffNotFound
		}
		return StaffPIIExport{}, fmt.Errorf("query staff pii: %w", err)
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

func queryRetentionCandidates(ctx context.Context, tx pgx.Tx, orgID string, cutoff time.Time) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT s.id::text
		FROM staff s
		WHERE s.org_id = $1
		  AND s.status = $2
		  AND s.pii_erased_at IS NULL
		  AND COALESCE((
			  SELECT max(h.to_ts)
			  FROM staff_outlet_history h
			  WHERE h.org_id = s.org_id
			    AND h.staff_id = s.id
			    AND h.to_ts IS NOT NULL
		  ), s.created_at) < $3
		ORDER BY s.id
		FOR UPDATE SKIP LOCKED
	`, orgID, inactiveStaffStatus, cutoff)
	if err != nil {
		return nil, fmt.Errorf("query dpdp retention candidates: %w", err)
	}
	defer rows.Close()

	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan dpdp retention candidate: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate dpdp retention candidates: %w", err)
	}

	return ids, nil
}

func closeOpenStaffOutletHistory(ctx context.Context, tx pgx.Tx, orgID string, staffID string, now time.Time) error {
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
			return nil
		}
		return fmt.Errorf("load open staff outlet history: %w", err)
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
		return fmt.Errorf("close staff outlet history: %w", err)
	}

	return nil
}

func scanStaffPII(row interface {
	Scan(dest ...any) error
}) (StaffPIIExport, error) {
	var staff StaffPIIExport
	var currentOutletID pgtype.Text
	var consentGivenAt pgtype.Timestamptz
	var piiErasedAt pgtype.Timestamptz
	var piiErasureReason pgtype.Text
	if err := row.Scan(
		&staff.ID,
		&staff.OrgID,
		&currentOutletID,
		&staff.Role,
		&staff.DisplayName,
		&staff.Status,
		&consentGivenAt,
		&piiErasedAt,
		&piiErasureReason,
		&staff.CreatedAt,
	); err != nil {
		return StaffPIIExport{}, err
	}
	staff.CurrentOutletID = textPtr(currentOutletID)
	staff.ConsentGivenAt = timePtr(consentGivenAt)
	staff.PIIErasedAt = timePtr(piiErasedAt)
	staff.PIIErasureReason = textPtr(piiErasureReason)
	staff.OutletAssignments = []StaffOutletHistory{}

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

func decodeRetentionPayload(payload []byte) (retentionPayload, error) {
	var message retentionPayload
	if len(payload) == 0 {
		return retentionPayload{}, fmt.Errorf("%w: payload", ErrInvalidRequest)
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return retentionPayload{}, fmt.Errorf("%w: payload", ErrInvalidRequest)
	}
	message.OrgID = strings.TrimSpace(message.OrgID)
	message.ReferenceTS = strings.TrimSpace(message.ReferenceTS)
	if message.OrgID == "" {
		return retentionPayload{}, fmt.Errorf("%w: org_id", ErrInvalidRequest)
	}

	return message, nil
}

func validatePrincipal(principal auth.Principal) error {
	if _, err := requireUUID(principal.UserID); err != nil {
		return fmt.Errorf("%w: user_id", ErrInvalidRequest)
	}
	if _, err := requireUUID(principal.OrgID); err != nil {
		return fmt.Errorf("%w: org_id", ErrInvalidRequest)
	}
	if strings.TrimSpace(principal.Role) == "" {
		return fmt.Errorf("%w: role", ErrInvalidRequest)
	}

	return nil
}

func requireUUID(value string) (string, error) {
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
			if !isUUIDHex(char) {
				return "", fmt.Errorf("uuid hex")
			}
		}
	}

	return value, nil
}

func isUUIDHex(char rune) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f'
}

func anonymizedDisplayName(staffID string) string {
	prefix := strings.ReplaceAll(staffID, "-", "")
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}

	return "Anonymized Staff " + prefix
}

func normalizeReason(value string, fallback string) string {
	value = strings.Join(strings.Fields(value), " ")
	if value == "" {
		return fallback
	}
	if len(value) > 500 {
		value = value[:500]
	}

	return value
}

func normalizeRequestID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "dpdp-request"
	}

	return value
}

func requestID(r *http.Request) string {
	requestID := httplog.RequestIDFromContext(r.Context())
	if strings.TrimSpace(requestID) != "" {
		return requestID
	}
	requestID = strings.TrimSpace(r.Header.Get(httplog.RequestIDHeader))
	if requestID != "" {
		return requestID
	}

	return "dpdp-request"
}

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}

	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write dpdp response", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrStaffNotFound):
		writeError(w, http.StatusNotFound, "staff not found")
	case errors.Is(err, ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, "invalid dpdp request")
	default:
		slog.Default().Error("dpdp service failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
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
