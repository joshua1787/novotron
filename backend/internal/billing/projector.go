package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/db"
	"novotron/backend/internal/stock"
)

const (
	EventBillOpened      = "BILL_OPENED"
	EventLineAdded       = "LINE_ADDED"
	EventLineVoided      = "LINE_VOIDED"
	EventDiscountApplied = "DISCOUNT_APPLIED"
	EventPaymentTaken    = "PAYMENT_TAKEN"
	EventBillCancelled   = "BILL_CANCELLED"
	EventBillReversed    = "BILL_REVERSED"

	// ProjectEventJobKind is the worker job kind used to rebuild a bill from a sync event.
	ProjectEventJobKind = "billing.project_event"
	// PostPaymentEditTopic is the outbox signal emitted when a paid bill is changed.
	PostPaymentEditTopic = "post_payment_edit"
)

// Projector rebuilds the mutable bill read model from immutable event rows.
type Projector struct {
	database     *db.DB
	paidBillHook PaidBillHook
}

// NewProjector creates a bill projector backed by the app database role.
func NewProjector(database *db.DB) *Projector {
	return &Projector{database: database}
}

// PaidBillProjection is the minimal paid-bill context emitted to downstream
// compliance and operations hooks after the projection is durable.
type PaidBillProjection struct {
	BillID     string
	OrgID      string
	OutletID   string
	StaffID    string
	BillNumber string
	NetMinor   int64
	PaidAt     time.Time
}

// PaidBillHook is invoked inside the projection transaction after a bill is paid.
type PaidBillHook func(context.Context, pgx.Tx, PaidBillProjection) error

// NewProjectorWithPaidBillHook creates a projector that can enqueue downstream
// paid-bill work without coupling billing to that package.
func NewProjectorWithPaidBillHook(database *db.DB, hook PaidBillHook) *Projector {
	return &Projector{database: database, paidBillHook: hook}
}

// ProjectOutboxEvent consumes the sync event outbox payload and rebuilds its bill.
func (p *Projector) ProjectOutboxEvent(ctx context.Context, payload json.RawMessage) error {
	if p == nil || p.database == nil {
		return fmt.Errorf("billing projector is not configured")
	}

	var message struct {
		EventID string `json:"event_id"`
		OrgID   string `json:"org_id"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode bill projection outbox payload: %w", err)
	}
	message.EventID = strings.TrimSpace(message.EventID)
	message.OrgID = strings.TrimSpace(message.OrgID)
	if message.EventID == "" || message.OrgID == "" {
		return fmt.Errorf("event_id and org_id are required")
	}

	var billID string
	if err := p.database.Tx(db.ContextWithTenant(ctx, message.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(txCtx, `
			SELECT COALESCE(bill_id::text, payload->>'bill_id', '')
			FROM events
			WHERE event_id = $1::uuid
			LIMIT 1
		`, message.EventID).Scan(&billID)
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if strings.TrimSpace(billID) == "" {
		return nil
	}

	return p.ProjectBill(ctx, message.OrgID, billID)
}

// ProjectBill folds all events for one bill and rewrites the materialized bill rows.
func (p *Projector) ProjectBill(ctx context.Context, orgID string, billID string) error {
	orgID = strings.TrimSpace(orgID)
	billID = strings.TrimSpace(billID)
	if p == nil || p.database == nil {
		return fmt.Errorf("billing projector is not configured")
	}
	if orgID == "" {
		return fmt.Errorf("org ID is required")
	}
	if billID == "" {
		return fmt.Errorf("bill ID is required")
	}

	return p.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		events, err := loadBillEvents(txCtx, tx, billID)
		if err != nil {
			return err
		}
		state, err := foldBillEvents(events)
		if err != nil {
			return err
		}
		return replaceBillProjectionWithHook(txCtx, tx, state, p.paidBillHook)
	})
}

type eventRow struct {
	EventID   string
	OrgID     string
	OutletID  string
	StaffID   sql.NullString
	ServerSeq int64
	ClientTS  time.Time
	Type      string
	Payload   json.RawMessage
	BillID    sql.NullString
}

type billProjection struct {
	BillID           string
	OrgID            string
	OutletID         string
	StaffID          string
	ShiftSessionID   sql.NullString
	BillNumber       string
	Status           string
	PaymentMode      sql.NullString
	GrossMinor       int64
	DiscountMinor    int64
	NetMinor         int64
	ValueBeforeMinor int64
	ValueAfterMinor  int64
	EditedAfterPay   bool
	Reversed         bool
	PlaceOfSupply    string
	GSTINBuyer       sql.NullString
	CreatedAt        time.Time
	PaidAt           sql.NullTime
	CancelledAt      sql.NullTime
	EditedAt         sql.NullTime
	Lines            map[string]billLineProjection
	Payments         map[string]paymentProjection
	EditSignals      []postPaymentEditSignal
}

type billLineProjection struct {
	LineID         string
	MenuItemID     string
	Name           string
	Qty            float64
	RateMinor      int64
	HSNSACCode     string
	TaxableMinor   int64
	CGSTRate       float64
	CGSTMinor      int64
	SGSTRate       float64
	SGSTMinor      int64
	IGSTRate       float64
	IGSTMinor      int64
	LineTotalMinor int64
}

type paymentProjection struct {
	PaymentID   string
	Mode        string
	AmountMinor int64
	Ref         sql.NullString
	Settled     bool
	CreatedAt   time.Time
}

type postPaymentEditSignal struct {
	EventID          string
	OrgID            string
	OutletID         string
	StaffID          string
	BillID           string
	EventType        string
	ServerSeq        int64
	ValueBeforeMinor int64
	ValueAfterMinor  int64
	EditedAt         time.Time
}

func loadBillEvents(ctx context.Context, tx pgx.Tx, billID string) ([]eventRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			event_id::text,
			org_id::text,
			outlet_id::text,
			staff_id::text,
			server_seq,
			client_ts,
			type,
			payload,
			bill_id::text
	FROM events
	WHERE bill_id = $1::uuid
		OR payload->>'bill_id' = $1::text
	ORDER BY server_seq ASC
	`, billID)
	if err != nil {
		return nil, fmt.Errorf("query bill events: %w", err)
	}
	defer rows.Close()

	events := []eventRow{}
	for rows.Next() {
		var event eventRow
		var payload []byte
		if err := rows.Scan(
			&event.EventID,
			&event.OrgID,
			&event.OutletID,
			&event.StaffID,
			&event.ServerSeq,
			&event.ClientTS,
			&event.Type,
			&payload,
			&event.BillID,
		); err != nil {
			return nil, fmt.Errorf("scan bill event: %w", err)
		}
		event.Type = strings.ToUpper(strings.TrimSpace(event.Type))
		event.Payload = append(json.RawMessage(nil), payload...)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bill events: %w", err)
	}

	return events, nil
}

func foldBillEvents(events []eventRow) (billProjection, error) {
	if len(events) == 0 {
		return billProjection{}, fmt.Errorf("bill has no events")
	}

	state := billProjection{
		Status:   "DRAFT",
		Lines:    map[string]billLineProjection{},
		Payments: map[string]paymentProjection{},
	}
	for _, event := range events {
		wasPaidMutation := state.Status == "PAID" && isPostPaymentEditEvent(event.Type)
		valueBefore := state.NetMinor
		if err := applyBillEvent(&state, event); err != nil {
			return billProjection{}, fmt.Errorf("apply event %s seq %d: %w", event.EventID, event.ServerSeq, err)
		}
		recalculateBillTotals(&state)
		if wasPaidMutation {
			recordPostPaymentEdit(&state, event, valueBefore)
		}
	}
	if state.BillID == "" {
		return billProjection{}, fmt.Errorf("BILL_OPENED event is required")
	}
	if state.StaffID == "" {
		return billProjection{}, fmt.Errorf("bill staff_id is required")
	}
	if state.BillNumber == "" {
		return billProjection{}, fmt.Errorf("bill_number is required")
	}
	if state.PlaceOfSupply == "" {
		return billProjection{}, fmt.Errorf("place_of_supply is required")
	}
	if state.DiscountMinor > state.GrossMinor {
		return billProjection{}, fmt.Errorf("discount exceeds gross total")
	}

	return state, nil
}

func applyBillEvent(state *billProjection, event eventRow) error {
	switch event.Type {
	case EventBillOpened:
		var payload billOpenedPayload
		if err := decodePayload(event.Payload, &payload); err != nil {
			return err
		}
		state.BillID = firstNonEmpty(payload.BillID, nullableString(event.BillID))
		state.OrgID = event.OrgID
		state.OutletID = event.OutletID
		state.StaffID = firstNonEmpty(payload.StaffID, nullableString(event.StaffID))
		state.ShiftSessionID = nullableFromString(payload.ShiftSessionID)
		state.BillNumber = strings.TrimSpace(payload.BillNumber)
		state.PlaceOfSupply = strings.TrimSpace(payload.PlaceOfSupply)
		state.GSTINBuyer = nullableFromString(payload.GSTINBuyer)
		state.CreatedAt = event.ClientTS
	case EventLineAdded:
		var payload lineAddedPayload
		if err := decodePayload(event.Payload, &payload); err != nil {
			return err
		}
		line := billLineProjection{
			LineID:         strings.TrimSpace(payload.LineID),
			MenuItemID:     strings.TrimSpace(payload.MenuItemID),
			Name:           strings.TrimSpace(payload.Name),
			Qty:            payload.Qty,
			RateMinor:      payload.RateMinor,
			HSNSACCode:     strings.TrimSpace(payload.HSNSACCode),
			TaxableMinor:   payload.TaxableMinor,
			CGSTRate:       payload.CGSTRate,
			CGSTMinor:      payload.CGSTMinor,
			SGSTRate:       payload.SGSTRate,
			SGSTMinor:      payload.SGSTMinor,
			IGSTRate:       payload.IGSTRate,
			IGSTMinor:      payload.IGSTMinor,
			LineTotalMinor: payload.LineTotalMinor,
		}
		if err := validateLineProjection(line); err != nil {
			return err
		}
		state.Lines[line.LineID] = line
	case EventLineVoided:
		var payload lineVoidedPayload
		if err := decodePayload(event.Payload, &payload); err != nil {
			return err
		}
		delete(state.Lines, strings.TrimSpace(payload.LineID))
	case EventDiscountApplied:
		var payload discountAppliedPayload
		if err := decodePayload(event.Payload, &payload); err != nil {
			return err
		}
		state.DiscountMinor = payload.DiscountMinor
	case EventPaymentTaken:
		var payload paymentTakenPayload
		if err := decodePayload(event.Payload, &payload); err != nil {
			return err
		}
		payment := paymentProjection{
			PaymentID:   strings.TrimSpace(payload.PaymentID),
			Mode:        strings.TrimSpace(payload.Mode),
			AmountMinor: payload.AmountMinor,
			Ref:         nullableFromString(payload.Ref),
			Settled:     payload.Settled,
			CreatedAt:   event.ClientTS,
		}
		if payment.PaymentID == "" || payment.Mode == "" {
			return fmt.Errorf("payment_id and mode are required")
		}
		if payment.AmountMinor < 0 {
			return fmt.Errorf("payment amount must be non-negative")
		}
		state.Payments[payment.PaymentID] = payment
		state.Status = "PAID"
		state.PaidAt = sql.NullTime{Time: event.ClientTS, Valid: true}
	case EventBillCancelled:
		state.Status = "CANCELLED"
		state.CancelledAt = sql.NullTime{Time: event.ClientTS, Valid: true}
	case EventBillReversed:
		var payload billReversedPayload
		if err := decodePayload(event.Payload, &payload); err != nil {
			return err
		}
		if firstNonEmpty(payload.BillID, nullableString(event.BillID)) != state.BillID {
			return fmt.Errorf("reversal bill_id does not match opened bill")
		}
		if strings.TrimSpace(payload.OriginalEventID) == "" {
			return fmt.Errorf("reversal original_event_id is required")
		}
		state.Status = "CANCELLED"
		state.CancelledAt = sql.NullTime{Time: event.ClientTS, Valid: true}
		state.DiscountMinor = state.GrossMinor
		state.Payments = map[string]paymentProjection{}
		state.Reversed = true
	default:
		return fmt.Errorf("unsupported bill event type %q", event.Type)
	}

	return nil
}

type billOpenedPayload struct {
	BillID         string `json:"bill_id"`
	BillNumber     string `json:"bill_number"`
	StaffID        string `json:"staff_id,omitempty"`
	ShiftSessionID string `json:"shift_session_id,omitempty"`
	PlaceOfSupply  string `json:"place_of_supply"`
	GSTINBuyer     string `json:"gstin_buyer,omitempty"`
}

type lineAddedPayload struct {
	BillID         string  `json:"bill_id"`
	LineID         string  `json:"line_id"`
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

type lineVoidedPayload struct {
	BillID string `json:"bill_id"`
	LineID string `json:"line_id"`
}

type discountAppliedPayload struct {
	BillID        string `json:"bill_id"`
	DiscountMinor int64  `json:"discount_minor"`
}

type paymentTakenPayload struct {
	BillID      string `json:"bill_id"`
	PaymentID   string `json:"payment_id"`
	Mode        string `json:"mode"`
	AmountMinor int64  `json:"amount_minor"`
	Ref         string `json:"ref,omitempty"`
	Settled     bool   `json:"settled"`
}

func decodePayload(payload json.RawMessage, target any) error {
	if err := json.Unmarshal(payload, target); err != nil {
		return fmt.Errorf("decode payload: %w", err)
	}

	return nil
}

func validateLineProjection(line billLineProjection) error {
	if line.LineID == "" || line.MenuItemID == "" || line.Name == "" || line.HSNSACCode == "" {
		return fmt.Errorf("line_id, menu_item_id, name, and hsn_sac_code are required")
	}
	if line.Qty <= 0 {
		return fmt.Errorf("line qty must be positive")
	}
	if line.RateMinor < 0 || line.TaxableMinor < 0 || line.LineTotalMinor < 0 {
		return fmt.Errorf("line money values must be non-negative")
	}
	if line.CGSTMinor < 0 || line.SGSTMinor < 0 || line.IGSTMinor < 0 {
		return fmt.Errorf("line tax values must be non-negative")
	}
	if line.LineTotalMinor != line.TaxableMinor+line.CGSTMinor+line.SGSTMinor+line.IGSTMinor {
		return fmt.Errorf("line total does not reconcile")
	}

	return nil
}

func recalculateBillTotals(state *billProjection) {
	var gross int64
	for _, line := range state.Lines {
		gross += line.LineTotalMinor
	}
	state.GrossMinor = gross
	state.NetMinor = state.GrossMinor - state.DiscountMinor

	paymentModes := map[string]struct{}{}
	for _, payment := range state.Payments {
		if payment.Mode != "" {
			paymentModes[payment.Mode] = struct{}{}
		}
	}
	switch len(paymentModes) {
	case 0:
		state.PaymentMode = sql.NullString{}
	case 1:
		for mode := range paymentModes {
			state.PaymentMode = sql.NullString{String: mode, Valid: true}
		}
	default:
		state.PaymentMode = sql.NullString{String: "SPLIT", Valid: true}
	}
}

func isPostPaymentEditEvent(eventType string) bool {
	switch eventType {
	case EventLineAdded, EventLineVoided, EventDiscountApplied, EventBillCancelled:
		return true
	default:
		return false
	}
}

func recordPostPaymentEdit(state *billProjection, event eventRow, valueBefore int64) {
	if !state.EditedAfterPay {
		state.ValueBeforeMinor = valueBefore
	}
	state.EditedAfterPay = true
	state.ValueAfterMinor = state.NetMinor
	state.EditedAt = sql.NullTime{Time: event.ClientTS, Valid: true}
	state.EditSignals = append(state.EditSignals, postPaymentEditSignal{
		EventID:          event.EventID,
		OrgID:            state.OrgID,
		OutletID:         state.OutletID,
		StaffID:          state.StaffID,
		BillID:           state.BillID,
		EventType:        event.Type,
		ServerSeq:        event.ServerSeq,
		ValueBeforeMinor: valueBefore,
		ValueAfterMinor:  state.NetMinor,
		EditedAt:         event.ClientTS,
	})
}

func replaceBillProjection(ctx context.Context, tx pgx.Tx, state billProjection) error {
	return replaceBillProjectionWithHook(ctx, tx, state, nil)
}

func replaceBillProjectionWithHook(ctx context.Context, tx pgx.Tx, state billProjection, hook PaidBillHook) error {
	if _, err := tx.Exec(ctx, `DELETE FROM payments WHERE bill_id = $1`, state.BillID); err != nil {
		return fmt.Errorf("clear projected payments: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM bill_lines WHERE bill_id = $1`, state.BillID); err != nil {
		return fmt.Errorf("clear projected bill lines: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO bills (
			id,
			org_id,
			outlet_id,
			bill_number,
			staff_id,
			shift_session_id,
			status,
			payment_mode,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			edited_after_payment,
			place_of_supply,
			gstin_buyer,
			created_at,
			paid_at,
			cancelled_at,
			edited_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
		ON CONFLICT (id) DO UPDATE SET
			bill_number = EXCLUDED.bill_number,
			staff_id = EXCLUDED.staff_id,
			shift_session_id = EXCLUDED.shift_session_id,
			status = EXCLUDED.status,
			payment_mode = EXCLUDED.payment_mode,
			gross_minor = EXCLUDED.gross_minor,
			discount_minor = EXCLUDED.discount_minor,
			net_minor = EXCLUDED.net_minor,
			value_before_minor = EXCLUDED.value_before_minor,
			value_after_minor = EXCLUDED.value_after_minor,
			edited_after_payment = EXCLUDED.edited_after_payment,
			place_of_supply = EXCLUDED.place_of_supply,
			gstin_buyer = EXCLUDED.gstin_buyer,
			paid_at = EXCLUDED.paid_at,
			cancelled_at = EXCLUDED.cancelled_at,
			edited_at = EXCLUDED.edited_at
	`, state.BillID, state.OrgID, state.OutletID, state.BillNumber, state.StaffID, state.ShiftSessionID, state.Status, state.PaymentMode, state.GrossMinor, state.DiscountMinor, state.NetMinor, state.ValueBeforeMinor, state.ValueAfterMinor, state.EditedAfterPay, state.PlaceOfSupply, state.GSTINBuyer, state.CreatedAt, state.PaidAt, state.CancelledAt, state.EditedAt); err != nil {
		return fmt.Errorf("upsert projected bill: %w", err)
	}

	for _, line := range state.Lines {
		if _, err := tx.Exec(ctx, `
			INSERT INTO bill_lines (
				id,
				bill_id,
				org_id,
				menu_item_id,
				name,
				qty,
				rate_minor,
				hsn_sac_code,
				taxable_minor,
				cgst_rate,
				cgst_minor,
				sgst_rate,
				sgst_minor,
				igst_rate,
				igst_minor,
				line_total_minor
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		`, line.LineID, state.BillID, state.OrgID, line.MenuItemID, line.Name, line.Qty, line.RateMinor, line.HSNSACCode, line.TaxableMinor, line.CGSTRate, line.CGSTMinor, line.SGSTRate, line.SGSTMinor, line.IGSTRate, line.IGSTMinor, line.LineTotalMinor); err != nil {
			return fmt.Errorf("insert projected bill line: %w", err)
		}
	}

	for _, payment := range state.Payments {
		if _, err := tx.Exec(ctx, `
			INSERT INTO payments (id, bill_id, org_id, mode, amount_minor, ref, settled, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, payment.PaymentID, state.BillID, state.OrgID, payment.Mode, payment.AmountMinor, payment.Ref, payment.Settled, payment.CreatedAt); err != nil {
			return fmt.Errorf("insert projected payment: %w", err)
		}
	}

	if err := emitPostPaymentEditSignals(ctx, tx, state.EditSignals); err != nil {
		return err
	}
	if state.Status == "PAID" {
		if _, err := stock.DeriveRecipeConsumedForPaidBillInTx(ctx, tx, state.OrgID, state.BillID); err != nil {
			return fmt.Errorf("derive recipe stock consumption: %w", err)
		}
		if hook != nil {
			if err := hook(ctx, tx, PaidBillProjection{
				BillID:     state.BillID,
				OrgID:      state.OrgID,
				OutletID:   state.OutletID,
				StaffID:    state.StaffID,
				BillNumber: state.BillNumber,
				NetMinor:   state.NetMinor,
				PaidAt:     state.PaidAt.Time,
			}); err != nil {
				return err
			}
		}
	}

	return nil
}

func emitPostPaymentEditSignals(ctx context.Context, tx pgx.Tx, signals []postPaymentEditSignal) error {
	for _, signal := range signals {
		payload, err := json.Marshal(map[string]any{
			"signal":             PostPaymentEditTopic,
			"event_id":           signal.EventID,
			"org_id":             signal.OrgID,
			"outlet_id":          signal.OutletID,
			"staff_id":           signal.StaffID,
			"bill_id":            signal.BillID,
			"event_type":         signal.EventType,
			"server_seq":         signal.ServerSeq,
			"value_before_minor": signal.ValueBeforeMinor,
			"value_after_minor":  signal.ValueAfterMinor,
			"edited_at":          signal.EditedAt,
		})
		if err != nil {
			return fmt.Errorf("marshal post-payment edit signal: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO outbox (org_id, topic, payload)
			SELECT $1, $2, $3::jsonb
			WHERE NOT EXISTS (
				SELECT 1
				FROM outbox
				WHERE org_id = $1
					AND topic = $2
					AND payload->>'event_id' = $4
			)
		`, signal.OrgID, PostPaymentEditTopic, string(payload), signal.EventID); err != nil {
			return fmt.Errorf("emit post-payment edit signal: %w", err)
		}
	}

	return nil
}

func nullableString(value sql.NullString) string {
	if !value.Valid {
		return ""
	}

	return strings.TrimSpace(value.String)
}

func nullableFromString(value string) sql.NullString {
	value = strings.TrimSpace(value)
	if value == "" {
		return sql.NullString{}
	}

	return sql.NullString{String: value, Valid: true}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}

	return ""
}
