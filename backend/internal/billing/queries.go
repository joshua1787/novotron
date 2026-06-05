package billing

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
	defaultBillListLimit = 50
	maxBillListLimit     = 200
)

var (
	// ErrBillNotFound means the bill is absent or hidden by tenant RLS.
	ErrBillNotFound = errors.New("bill not found")
	// ErrInvalidBillQuery means a list/detail filter cannot be executed safely.
	ErrInvalidBillQuery = errors.New("invalid bill query")
)

// QueryService reads tenant-scoped billing projections and their event timeline.
type QueryService struct {
	database *db.DB
}

// NewQueryService creates a bill read API service backed by the app database role.
func NewQueryService(database *db.DB) *QueryService {
	return &QueryService{database: database}
}

// ListBillsRequest filters GET /v1/bills.
type ListBillsRequest struct {
	OutletID    string
	StaffID     string
	Status      string
	CreatedFrom time.Time
	CreatedTo   time.Time
	Limit       int
}

// BillListResponse is returned by GET /v1/bills.
type BillListResponse struct {
	Bills []BillSummary `json:"bills"`
	Limit int           `json:"limit"`
}

// BillSummary is the materialized bill projection returned by read APIs.
type BillSummary struct {
	ID                 string     `json:"id"`
	OutletID           string     `json:"outlet_id"`
	BillNumber         string     `json:"bill_number"`
	StaffID            string     `json:"staff_id"`
	ShiftSessionID     *string    `json:"shift_session_id,omitempty"`
	Status             string     `json:"status"`
	PaymentMode        *string    `json:"payment_mode,omitempty"`
	GrossMinor         int64      `json:"gross_minor"`
	DiscountMinor      int64      `json:"discount_minor"`
	NetMinor           int64      `json:"net_minor"`
	ValueBeforeMinor   int64      `json:"value_before_minor"`
	ValueAfterMinor    int64      `json:"value_after_minor"`
	EditedAfterPayment bool       `json:"edited_after_payment"`
	GSTINBuyer         *string    `json:"gstin_buyer,omitempty"`
	PlaceOfSupply      string     `json:"place_of_supply"`
	IRN                *string    `json:"irn,omitempty"`
	IRNQR              *string    `json:"irn_qr,omitempty"`
	IRNStatus          string     `json:"irn_status"`
	CreatedAt          time.Time  `json:"created_at"`
	PaidAt             *time.Time `json:"paid_at,omitempty"`
	CancelledAt        *time.Time `json:"cancelled_at,omitempty"`
	EditedAt           *time.Time `json:"edited_at,omitempty"`
}

// BillDetail is returned by GET /v1/bills/{id}.
type BillDetail struct {
	BillSummary
	Lines    []BillLineView  `json:"lines"`
	Payments []PaymentView   `json:"payments"`
	Events   []BillEventView `json:"events"`
}

// BillLineView describes one projected bill line.
type BillLineView struct {
	ID             string  `json:"id"`
	MenuItemID     string  `json:"menu_item_id"`
	Name           string  `json:"name"`
	Qty            float64 `json:"qty"`
	RateMinor      int64   `json:"rate_minor"`
	HSNSACCode     string  `json:"hsn_sac_code"`
	TaxableMinor   int64   `json:"taxable_minor"`
	CGSTRate       float64 `json:"cgst_rate"`
	CGSTMinor      int64   `json:"cgst_minor"`
	SGSTRate       float64 `json:"sgst_rate"`
	SGSTMinor      int64   `json:"sgst_minor"`
	IGSTRate       float64 `json:"igst_rate"`
	IGSTMinor      int64   `json:"igst_minor"`
	LineTotalMinor int64   `json:"line_total_minor"`
}

// PaymentView describes one projected payment.
type PaymentView struct {
	ID          string    `json:"id"`
	Mode        string    `json:"mode"`
	AmountMinor int64     `json:"amount_minor"`
	Ref         *string   `json:"ref,omitempty"`
	Settled     bool      `json:"settled"`
	CreatedAt   time.Time `json:"created_at"`
}

// BillEventView describes one immutable timeline event for a bill.
type BillEventView struct {
	EventID       string          `json:"event_id"`
	OutletID      string          `json:"outlet_id"`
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

// ListBills returns tenant-visible bill summaries for the supplied filters.
func (s *QueryService) ListBills(ctx context.Context, request ListBillsRequest) (BillListResponse, error) {
	if s == nil || s.database == nil {
		return BillListResponse{}, fmt.Errorf("billing query service is not configured")
	}
	normalized, err := normalizeListBillsRequest(request)
	if err != nil {
		return BillListResponse{}, err
	}

	response := BillListResponse{
		Bills: []BillSummary{},
		Limit: normalized.Limit,
	}
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		bills, err := queryBillSummaries(txCtx, tx, normalized)
		if err != nil {
			return err
		}
		response.Bills = bills

		return nil
	})
	if err != nil {
		return BillListResponse{}, err
	}

	return response, nil
}

// GetBill returns one tenant-visible bill with projected lines, payments, and events.
func (s *QueryService) GetBill(ctx context.Context, billID string) (BillDetail, error) {
	if s == nil || s.database == nil {
		return BillDetail{}, fmt.Errorf("billing query service is not configured")
	}
	normalizedBillID, err := requireQueryUUID(billID)
	if err != nil {
		return BillDetail{}, fmt.Errorf("%w: bill id", ErrInvalidBillQuery)
	}

	var detail BillDetail
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		summary, err := queryBillSummary(txCtx, tx, normalizedBillID)
		if err != nil {
			return err
		}
		lines, err := queryBillLines(txCtx, tx, normalizedBillID)
		if err != nil {
			return err
		}
		payments, err := queryBillPayments(txCtx, tx, normalizedBillID)
		if err != nil {
			return err
		}
		events, err := queryBillTimeline(txCtx, tx, normalizedBillID)
		if err != nil {
			return err
		}

		detail = BillDetail{
			BillSummary: summary,
			Lines:       lines,
			Payments:    payments,
			Events:      events,
		}

		return nil
	})
	if err != nil {
		return BillDetail{}, err
	}

	return detail, nil
}

// HandleListBills processes GET /v1/bills.
func (s *QueryService) HandleListBills(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
		writeBillingError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	request, err := parseListBillsRequest(r)
	if err != nil {
		writeBillingError(w, http.StatusBadRequest, err.Error())
		return
	}
	response, err := s.ListBills(r.Context(), request)
	if err != nil {
		writeBillReadError(w, err)
		return
	}

	writeBillingJSON(w, http.StatusOK, response)
}

// HandleGetBill processes GET /v1/bills/{id}.
func (s *QueryService) HandleGetBill(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
		writeBillingError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	detail, err := s.GetBill(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeBillReadError(w, err)
		return
	}

	writeBillingJSON(w, http.StatusOK, detail)
}

func parseListBillsRequest(r *http.Request) (ListBillsRequest, error) {
	values := r.URL.Query()
	request := ListBillsRequest{
		OutletID: strings.TrimSpace(values.Get("outlet_id")),
		StaffID:  strings.TrimSpace(values.Get("staff_id")),
		Status:   strings.TrimSpace(values.Get("status")),
	}

	if rawFrom := firstNonEmpty(values.Get("created_from"), values.Get("from")); rawFrom != "" {
		createdFrom, err := parseQueryTime(rawFrom)
		if err != nil {
			return ListBillsRequest{}, fmt.Errorf("created_from must be RFC3339 or YYYY-MM-DD")
		}
		request.CreatedFrom = createdFrom
	}
	if rawTo := firstNonEmpty(values.Get("created_to"), values.Get("to")); rawTo != "" {
		createdTo, err := parseQueryTime(rawTo)
		if err != nil {
			return ListBillsRequest{}, fmt.Errorf("created_to must be RFC3339 or YYYY-MM-DD")
		}
		request.CreatedTo = createdTo
	}
	if rawLimit := strings.TrimSpace(values.Get("limit")); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil {
			return ListBillsRequest{}, fmt.Errorf("limit must be an integer")
		}
		request.Limit = limit
	}

	return request, nil
}

func normalizeListBillsRequest(request ListBillsRequest) (ListBillsRequest, error) {
	var err error
	if request.OutletID != "" {
		request.OutletID, err = requireQueryUUID(request.OutletID)
		if err != nil {
			return ListBillsRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidBillQuery)
		}
	}
	if request.StaffID != "" {
		request.StaffID, err = requireQueryUUID(request.StaffID)
		if err != nil {
			return ListBillsRequest{}, fmt.Errorf("%w: staff_id", ErrInvalidBillQuery)
		}
	}

	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))
	switch request.Status {
	case "", "DRAFT", "PAID", "CANCELLED":
	default:
		return ListBillsRequest{}, fmt.Errorf("%w: status", ErrInvalidBillQuery)
	}
	if !request.CreatedFrom.IsZero() && !request.CreatedTo.IsZero() && request.CreatedFrom.After(request.CreatedTo) {
		return ListBillsRequest{}, fmt.Errorf("%w: created_from after created_to", ErrInvalidBillQuery)
	}
	if request.Limit == 0 {
		request.Limit = defaultBillListLimit
	}
	if request.Limit < 0 || request.Limit > maxBillListLimit {
		return ListBillsRequest{}, fmt.Errorf("%w: limit", ErrInvalidBillQuery)
	}

	return request, nil
}

func queryBillSummaries(ctx context.Context, tx pgx.Tx, request ListBillsRequest) ([]BillSummary, error) {
	where := []string{"TRUE"}
	args := []any{}
	addFilter := func(condition string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(condition, len(args)))
	}

	if request.OutletID != "" {
		addFilter("outlet_id = $%d", request.OutletID)
	}
	if request.StaffID != "" {
		addFilter("staff_id = $%d", request.StaffID)
	}
	if request.Status != "" {
		addFilter("status = $%d", request.Status)
	}
	if !request.CreatedFrom.IsZero() {
		addFilter("created_at >= $%d", request.CreatedFrom)
	}
	if !request.CreatedTo.IsZero() {
		addFilter("created_at <= $%d", request.CreatedTo)
	}

	args = append(args, request.Limit)
	query := fmt.Sprintf(`
		SELECT
			id::text,
			outlet_id::text,
			bill_number,
			staff_id::text,
			shift_session_id::text,
			status,
			payment_mode,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			edited_after_payment,
			gstin_buyer,
			place_of_supply,
			irn,
			irn_qr,
			irn_status,
			created_at,
			paid_at,
			cancelled_at,
			edited_at
		FROM bills
		WHERE %s
		ORDER BY created_at DESC, id DESC
		LIMIT $%d
	`, strings.Join(where, " AND "), len(args))

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list bills: %w", err)
	}
	defer rows.Close()

	bills := []BillSummary{}
	for rows.Next() {
		bill, err := scanBillSummary(rows)
		if err != nil {
			return nil, err
		}
		bills = append(bills, bill)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list bill rows: %w", err)
	}

	return bills, nil
}

func queryBillSummary(ctx context.Context, tx pgx.Tx, billID string) (BillSummary, error) {
	row := tx.QueryRow(ctx, `
		SELECT
			id::text,
			outlet_id::text,
			bill_number,
			staff_id::text,
			shift_session_id::text,
			status,
			payment_mode,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			edited_after_payment,
			gstin_buyer,
			place_of_supply,
			irn,
			irn_qr,
			irn_status,
			created_at,
			paid_at,
			cancelled_at,
			edited_at
		FROM bills
		WHERE id = $1
	`, billID)

	bill, err := scanBillSummary(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BillSummary{}, ErrBillNotFound
		}

		return BillSummary{}, err
	}

	return bill, nil
}

func queryBillLines(ctx context.Context, tx pgx.Tx, billID string) ([]BillLineView, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			id::text,
			menu_item_id::text,
			name,
			qty::float8,
			rate_minor,
			hsn_sac_code,
			taxable_minor,
			cgst_rate::float8,
			cgst_minor,
			sgst_rate::float8,
			sgst_minor,
			igst_rate::float8,
			igst_minor,
			line_total_minor
		FROM bill_lines
		WHERE bill_id = $1
		ORDER BY id
	`, billID)
	if err != nil {
		return nil, fmt.Errorf("list bill lines: %w", err)
	}
	defer rows.Close()

	lines := []BillLineView{}
	for rows.Next() {
		var line BillLineView
		if err := rows.Scan(
			&line.ID,
			&line.MenuItemID,
			&line.Name,
			&line.Qty,
			&line.RateMinor,
			&line.HSNSACCode,
			&line.TaxableMinor,
			&line.CGSTRate,
			&line.CGSTMinor,
			&line.SGSTRate,
			&line.SGSTMinor,
			&line.IGSTRate,
			&line.IGSTMinor,
			&line.LineTotalMinor,
		); err != nil {
			return nil, fmt.Errorf("scan bill line: %w", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list bill line rows: %w", err)
	}

	return lines, nil
}

func queryBillPayments(ctx context.Context, tx pgx.Tx, billID string) ([]PaymentView, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			id::text,
			mode,
			amount_minor,
			ref,
			settled,
			created_at
		FROM payments
		WHERE bill_id = $1
		ORDER BY created_at, id
	`, billID)
	if err != nil {
		return nil, fmt.Errorf("list bill payments: %w", err)
	}
	defer rows.Close()

	payments := []PaymentView{}
	for rows.Next() {
		var payment PaymentView
		var ref pgtype.Text
		if err := rows.Scan(
			&payment.ID,
			&payment.Mode,
			&payment.AmountMinor,
			&ref,
			&payment.Settled,
			&payment.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan bill payment: %w", err)
		}
		payment.Ref = textPtr(ref)
		payments = append(payments, payment)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list bill payment rows: %w", err)
	}

	return payments, nil
}

func queryBillTimeline(ctx context.Context, tx pgx.Tx, billID string) ([]BillEventView, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			event_id::text,
			outlet_id::text,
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
		WHERE bill_id = $1
		ORDER BY server_seq, local_seq
	`, billID)
	if err != nil {
		return nil, fmt.Errorf("list bill timeline: %w", err)
	}
	defer rows.Close()

	events := []BillEventView{}
	for rows.Next() {
		var event BillEventView
		var staffID pgtype.Text
		if err := rows.Scan(
			&event.EventID,
			&event.OutletID,
			&event.DeviceID,
			&staffID,
			&event.LocalSeq,
			&event.ServerSeq,
			&event.ClientTS,
			&event.ServerSeqTS,
			&event.Type,
			&event.SchemaVersion,
			&event.Payload,
		); err != nil {
			return nil, fmt.Errorf("scan bill timeline event: %w", err)
		}
		event.StaffID = textPtr(staffID)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list bill timeline rows: %w", err)
	}

	return events, nil
}

type billSummaryScanner interface {
	Scan(dest ...any) error
}

func scanBillSummary(scanner billSummaryScanner) (BillSummary, error) {
	var bill BillSummary
	var shiftSessionID pgtype.Text
	var paymentMode pgtype.Text
	var gstinBuyer pgtype.Text
	var irn pgtype.Text
	var irnQR pgtype.Text
	var paidAt pgtype.Timestamptz
	var cancelledAt pgtype.Timestamptz
	var editedAt pgtype.Timestamptz

	if err := scanner.Scan(
		&bill.ID,
		&bill.OutletID,
		&bill.BillNumber,
		&bill.StaffID,
		&shiftSessionID,
		&bill.Status,
		&paymentMode,
		&bill.GrossMinor,
		&bill.DiscountMinor,
		&bill.NetMinor,
		&bill.ValueBeforeMinor,
		&bill.ValueAfterMinor,
		&bill.EditedAfterPayment,
		&gstinBuyer,
		&bill.PlaceOfSupply,
		&irn,
		&irnQR,
		&bill.IRNStatus,
		&bill.CreatedAt,
		&paidAt,
		&cancelledAt,
		&editedAt,
	); err != nil {
		return BillSummary{}, fmt.Errorf("scan bill summary: %w", err)
	}

	bill.PaymentMode = textPtr(paymentMode)
	bill.ShiftSessionID = textPtr(shiftSessionID)
	bill.GSTINBuyer = textPtr(gstinBuyer)
	bill.IRN = textPtr(irn)
	bill.IRNQR = textPtr(irnQR)
	bill.PaidAt = timePtr(paidAt)
	bill.CancelledAt = timePtr(cancelledAt)
	bill.EditedAt = timePtr(editedAt)

	return bill, nil
}

func parseQueryTime(value string) (time.Time, error) {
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

func requireQueryUUID(value string) (string, error) {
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
			if !isLowerHex(char) {
				return "", fmt.Errorf("uuid hex")
			}
		}
	}

	return value, nil
}

func isLowerHex(char rune) bool {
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
	instant := value.Time

	return &instant
}

func writeBillReadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrBillNotFound):
		writeBillingError(w, http.StatusNotFound, "bill not found")
	case errors.Is(err, ErrInvalidBillQuery):
		writeBillingError(w, http.StatusBadRequest, "invalid bill query")
	default:
		writeBillingError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeBillingError(w http.ResponseWriter, status int, message string) {
	writeBillingJSON(w, status, map[string]string{"error": message})
}

func writeBillingJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write billing json response", "error", err)
	}
}
