package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

const (
	defaultAlertListLimit = 50
	maxAlertListLimit     = 200
)

var (
	// ErrAlertNotFound means the alert is absent or hidden by tenant RLS.
	ErrAlertNotFound = errors.New("alert not found")
	// ErrInvalidAlertQuery means a list/detail filter cannot be executed safely.
	ErrInvalidAlertQuery = errors.New("invalid alert query")
)

// QueryService reads tenant-scoped owner alert projections and source evidence.
type QueryService struct {
	database *db.DB
}

// NewQueryService creates an alert read API service backed by the app database role.
func NewQueryService(database *db.DB) *QueryService {
	return &QueryService{database: database}
}

// ListAlertsRequest filters GET /v1/alerts.
type ListAlertsRequest struct {
	OutletID    string
	RuleKey     string
	Status      string
	CreatedFrom time.Time
	CreatedTo   time.Time
	Limit       int
}

// AlertListResponse is returned by GET /v1/alerts.
type AlertListResponse struct {
	Alerts []AlertSummary `json:"alerts"`
	Limit  int            `json:"limit"`
}

// AlertSummary is the owner-facing alert projection returned by read APIs.
type AlertSummary struct {
	ID             string          `json:"id"`
	OutletID       string          `json:"outlet_id"`
	RuleKey        string          `json:"rule_key"`
	Severity       string          `json:"severity"`
	StaffID        *string         `json:"staff_id,omitempty"`
	ShiftSessionID *string         `json:"shift_session_id,omitempty"`
	SummaryText    string          `json:"summary_text"`
	Evidence       json.RawMessage `json:"evidence"`
	Numbers        AlertNumbers    `json:"numbers"`
	Status         string          `json:"status"`
	Visibility     string          `json:"visibility"`
	CreatedAt      time.Time       `json:"created_at"`
	ReviewedAt     *time.Time      `json:"reviewed_at,omitempty"`
	ReviewedBy     *string         `json:"reviewed_by,omitempty"`
	ReviewNote     *string         `json:"review_note,omitempty"`
}

// AlertNumbers exposes the numeric evidence the owner cockpit charts.
type AlertNumbers struct {
	Counts   map[string]float64 `json:"counts,omitempty"`
	Baseline map[string]float64 `json:"baseline,omitempty"`
}

// AlertDetail is returned by GET /v1/alerts/{id}.
type AlertDetail struct {
	AlertSummary
	EvidenceEvents []AlertEvidenceEventView `json:"evidence_events"`
}

// AlertEvidenceEventView describes one immutable source event linked to an alert.
type AlertEvidenceEventView struct {
	EventID       string          `json:"event_id"`
	OutletID      string          `json:"outlet_id"`
	DeviceID      string          `json:"device_id"`
	StaffID       *string         `json:"staff_id,omitempty"`
	BillID        *string         `json:"bill_id,omitempty"`
	LocalSeq      int64           `json:"local_seq"`
	ServerSeq     int64           `json:"server_seq"`
	ClientTS      time.Time       `json:"client_ts"`
	ServerSeqTS   time.Time       `json:"server_seq_ts"`
	Type          string          `json:"type"`
	SchemaVersion int             `json:"schema_version"`
	Payload       json.RawMessage `json:"payload"`
}

// ListAlerts returns tenant-visible alert summaries for the supplied filters.
func (s *QueryService) ListAlerts(ctx context.Context, request ListAlertsRequest) (AlertListResponse, error) {
	if s == nil || s.database == nil {
		return AlertListResponse{}, fmt.Errorf("alert query service is not configured")
	}
	normalized, err := normalizeListAlertsRequest(request)
	if err != nil {
		return AlertListResponse{}, err
	}

	response := AlertListResponse{
		Alerts: []AlertSummary{},
		Limit:  normalized.Limit,
	}
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		alerts, err := queryAlertSummaries(txCtx, tx, normalized)
		if err != nil {
			return err
		}
		response.Alerts = alerts

		return nil
	})
	if err != nil {
		return AlertListResponse{}, err
	}

	return response, nil
}

// GetAlert returns one tenant-visible alert with linked immutable source events.
func (s *QueryService) GetAlert(ctx context.Context, alertID string) (AlertDetail, error) {
	if s == nil || s.database == nil {
		return AlertDetail{}, fmt.Errorf("alert query service is not configured")
	}
	normalizedAlertID, err := requireAlertQueryUUID(alertID)
	if err != nil {
		return AlertDetail{}, fmt.Errorf("%w: alert id", ErrInvalidAlertQuery)
	}

	var detail AlertDetail
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		summary, err := queryAlertSummary(txCtx, tx, normalizedAlertID)
		if err != nil {
			return err
		}
		events, err := queryAlertEvidenceEvents(txCtx, tx, normalizedAlertID)
		if err != nil {
			return err
		}
		detail = AlertDetail{
			AlertSummary:   summary,
			EvidenceEvents: events,
		}

		return nil
	})
	if err != nil {
		return AlertDetail{}, err
	}

	return detail, nil
}

// HandleListAlerts processes GET /v1/alerts.
func (s *QueryService) HandleListAlerts(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
		writeAlertError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	request, err := parseListAlertsRequest(r)
	if err != nil {
		writeAlertError(w, http.StatusBadRequest, err.Error())
		return
	}
	response, err := s.ListAlerts(r.Context(), request)
	if err != nil {
		writeAlertReadError(w, err)
		return
	}

	writeAlertJSON(w, http.StatusOK, response)
}

// HandleGetAlert processes GET /v1/alerts/{id}.
func (s *QueryService) HandleGetAlert(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
		writeAlertError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	detail, err := s.GetAlert(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeAlertReadError(w, err)
		return
	}

	writeAlertJSON(w, http.StatusOK, detail)
}

func parseListAlertsRequest(r *http.Request) (ListAlertsRequest, error) {
	values := r.URL.Query()
	request := ListAlertsRequest{
		OutletID: strings.TrimSpace(values.Get("outlet_id")),
		RuleKey:  strings.TrimSpace(firstNonEmptyAlertQuery(values.Get("rule_key"), values.Get("rule"))),
		Status:   strings.TrimSpace(values.Get("status")),
	}

	if rawFrom := firstNonEmptyAlertQuery(values.Get("created_from"), values.Get("from"), values.Get("date_from")); rawFrom != "" {
		createdFrom, err := parseAlertQueryTime(rawFrom)
		if err != nil {
			return ListAlertsRequest{}, fmt.Errorf("created_from must be RFC3339 or YYYY-MM-DD")
		}
		request.CreatedFrom = createdFrom
	}
	if rawTo := firstNonEmptyAlertQuery(values.Get("created_to"), values.Get("to"), values.Get("date_to")); rawTo != "" {
		createdTo, err := parseAlertQueryTime(rawTo)
		if err != nil {
			return ListAlertsRequest{}, fmt.Errorf("created_to must be RFC3339 or YYYY-MM-DD")
		}
		request.CreatedTo = createdTo
	}
	if rawDate := strings.TrimSpace(values.Get("date")); rawDate != "" {
		day, err := time.Parse(time.DateOnly, rawDate)
		if err != nil {
			return ListAlertsRequest{}, fmt.Errorf("date must be YYYY-MM-DD")
		}
		request.CreatedFrom = day
		request.CreatedTo = day.AddDate(0, 0, 1)
	}
	if rawLimit := strings.TrimSpace(values.Get("limit")); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil {
			return ListAlertsRequest{}, fmt.Errorf("limit must be an integer")
		}
		request.Limit = limit
	}

	return request, nil
}

func normalizeListAlertsRequest(request ListAlertsRequest) (ListAlertsRequest, error) {
	var err error
	if request.OutletID != "" {
		request.OutletID, err = requireAlertQueryUUID(request.OutletID)
		if err != nil {
			return ListAlertsRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidAlertQuery)
		}
	}

	request.RuleKey = strings.TrimSpace(request.RuleKey)
	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))
	switch request.Status {
	case "", "NEW", "USEFUL", "FALSE_ALARM", "RESOLVED", "NEEDS_FOLLOWUP":
	default:
		return ListAlertsRequest{}, fmt.Errorf("%w: status", ErrInvalidAlertQuery)
	}
	if !request.CreatedFrom.IsZero() && !request.CreatedTo.IsZero() && request.CreatedFrom.After(request.CreatedTo) {
		return ListAlertsRequest{}, fmt.Errorf("%w: created_from after created_to", ErrInvalidAlertQuery)
	}
	if request.Limit == 0 {
		request.Limit = defaultAlertListLimit
	}
	if request.Limit < 0 || request.Limit > maxAlertListLimit {
		return ListAlertsRequest{}, fmt.Errorf("%w: limit", ErrInvalidAlertQuery)
	}

	return request, nil
}

func queryAlertSummaries(ctx context.Context, tx pgx.Tx, request ListAlertsRequest) ([]AlertSummary, error) {
	where := []string{"TRUE"}
	args := []any{}
	addFilter := func(condition string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(condition, len(args)))
	}

	if request.OutletID != "" {
		addFilter("outlet_id = $%d::uuid", request.OutletID)
	}
	if request.RuleKey != "" {
		addFilter("rule_key = $%d", request.RuleKey)
	}
	if request.Status != "" {
		addFilter("status = $%d", request.Status)
	}
	if !request.CreatedFrom.IsZero() {
		addFilter("created_at >= $%d", request.CreatedFrom)
	}
	if !request.CreatedTo.IsZero() {
		addFilter("created_at < $%d", request.CreatedTo)
	}

	args = append(args, request.Limit)
	query := fmt.Sprintf(`
		SELECT
			id::text,
			outlet_id::text,
			rule_key,
			severity,
			staff_id::text,
			shift_session_id::text,
			summary_text,
			evidence,
			status,
			visibility,
			created_at,
			reviewed_at,
			reviewed_by::text,
			review_note
		FROM alerts
		WHERE %s
		ORDER BY
			CASE lower(severity)
				WHEN 'critical' THEN 5
				WHEN 'high' THEN 4
				WHEN 'medium' THEN 3
				WHEN 'low' THEN 2
				ELSE 1
			END DESC,
			created_at DESC,
			id DESC
		LIMIT $%d
	`, strings.Join(where, " AND "), len(args))

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list alerts: %w", err)
	}
	defer rows.Close()

	alerts := []AlertSummary{}
	for rows.Next() {
		alert, err := scanAlertSummary(rows)
		if err != nil {
			return nil, err
		}
		alerts = append(alerts, alert)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list alert rows: %w", err)
	}

	return alerts, nil
}

func queryAlertSummary(ctx context.Context, tx pgx.Tx, alertID string) (AlertSummary, error) {
	row := tx.QueryRow(ctx, `
		SELECT
			id::text,
			outlet_id::text,
			rule_key,
			severity,
			staff_id::text,
			shift_session_id::text,
			summary_text,
			evidence,
			status,
			visibility,
			created_at,
			reviewed_at,
			reviewed_by::text,
			review_note
		FROM alerts
		WHERE id = $1::uuid
	`, alertID)

	alert, err := scanAlertSummary(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AlertSummary{}, ErrAlertNotFound
		}

		return AlertSummary{}, err
	}

	return alert, nil
}

func queryAlertEvidenceEvents(ctx context.Context, tx pgx.Tx, alertID string) ([]AlertEvidenceEventView, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			e.event_id::text,
			e.outlet_id::text,
			e.device_id::text,
			e.staff_id::text,
			e.bill_id::text,
			e.local_seq,
			e.server_seq,
			e.client_ts,
			e.server_seq_ts,
			e.type,
			e.schema_version,
			e.payload
		FROM alert_evidence_events ae
		JOIN events e
		  ON e.org_id = ae.org_id
		 AND e.event_id = ae.event_id
		WHERE ae.alert_id = $1::uuid
		ORDER BY e.server_seq ASC, e.local_seq ASC
	`, alertID)
	if err != nil {
		return nil, fmt.Errorf("list alert evidence events: %w", err)
	}
	defer rows.Close()

	events := []AlertEvidenceEventView{}
	for rows.Next() {
		var event AlertEvidenceEventView
		var staffID pgtype.Text
		var billID pgtype.Text
		if err := rows.Scan(
			&event.EventID,
			&event.OutletID,
			&event.DeviceID,
			&staffID,
			&billID,
			&event.LocalSeq,
			&event.ServerSeq,
			&event.ClientTS,
			&event.ServerSeqTS,
			&event.Type,
			&event.SchemaVersion,
			&event.Payload,
		); err != nil {
			return nil, fmt.Errorf("scan alert evidence event: %w", err)
		}
		event.StaffID = alertTextPtr(staffID)
		event.BillID = alertTextPtr(billID)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list alert evidence event rows: %w", err)
	}

	return events, nil
}

type alertSummaryScanner interface {
	Scan(dest ...any) error
}

func scanAlertSummary(scanner alertSummaryScanner) (AlertSummary, error) {
	var alert AlertSummary
	var staffID pgtype.Text
	var shiftSessionID pgtype.Text
	var summaryText pgtype.Text
	var reviewedAt pgtype.Timestamptz
	var reviewedBy pgtype.Text
	var reviewNote pgtype.Text

	if err := scanner.Scan(
		&alert.ID,
		&alert.OutletID,
		&alert.RuleKey,
		&alert.Severity,
		&staffID,
		&shiftSessionID,
		&summaryText,
		&alert.Evidence,
		&alert.Status,
		&alert.Visibility,
		&alert.CreatedAt,
		&reviewedAt,
		&reviewedBy,
		&reviewNote,
	); err != nil {
		return AlertSummary{}, fmt.Errorf("scan alert summary: %w", err)
	}

	alert.StaffID = alertTextPtr(staffID)
	alert.ShiftSessionID = alertTextPtr(shiftSessionID)
	if summaryText.Valid {
		alert.SummaryText = summaryText.String
	}
	alert.ReviewedAt = alertTimePtr(reviewedAt)
	alert.ReviewedBy = alertTextPtr(reviewedBy)
	alert.ReviewNote = alertTextPtr(reviewNote)
	alert.Numbers = extractAlertNumbers(alert.Evidence)

	return alert, nil
}

func extractAlertNumbers(evidence json.RawMessage) AlertNumbers {
	var object map[string]any
	if len(evidence) == 0 || json.Unmarshal(evidence, &object) != nil {
		return AlertNumbers{}
	}

	return AlertNumbers{
		Counts:   numericMap(object["counts"]),
		Baseline: numericMap(object["baseline"]),
	}
}

func numericMap(value any) map[string]float64 {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}

	numbers := map[string]float64{}
	for key, raw := range object {
		switch number := raw.(type) {
		case float64:
			numbers[key] = number
		case int:
			numbers[key] = float64(number)
		case int64:
			numbers[key] = float64(number)
		case json.Number:
			if parsed, err := number.Float64(); err == nil {
				numbers[key] = parsed
			}
		}
	}
	if len(numbers) == 0 {
		return nil
	}

	return numbers
}

func parseAlertQueryTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if len(value) == len(time.DateOnly) {
		parsed, err := time.Parse(time.DateOnly, value)
		if err != nil {
			return time.Time{}, err
		}

		return parsed, nil
	}

	return time.Parse(time.RFC3339, value)
}

func requireAlertQueryUUID(value string) (string, error) {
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
			if !isAlertLowerHex(char) {
				return "", fmt.Errorf("uuid hex")
			}
		}
	}

	return value, nil
}

func isAlertLowerHex(char rune) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f'
}

func firstNonEmptyAlertQuery(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}

	return ""
}

func alertTextPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	text := value.String

	return &text
}

func alertTimePtr(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	instant := value.Time

	return &instant
}

func writeAlertReadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrAlertNotFound):
		writeAlertError(w, http.StatusNotFound, "alert not found")
	case errors.Is(err, ErrInvalidAlertQuery):
		writeAlertError(w, http.StatusBadRequest, "invalid alert query")
	default:
		writeAlertError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeAlertError(w http.ResponseWriter, status int, message string) {
	writeAlertJSON(w, status, map[string]string{"error": message})
}

func writeAlertJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write alert json response", "error", err)
	}
}
