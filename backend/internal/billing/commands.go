package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/audit"
	"novotron/backend/internal/billing/tax"
	"novotron/backend/internal/db"
)

const (
	billingCommandSchemaVersion = 1
	qtyMillisPerUnit            = int64(1000)
	maxInt64                    = int64(9223372036854775807)

	billingDiscountAuditAction = "bill.discount_applied"
	billingCancelAuditAction   = "bill.cancelled"
	billingReverseAuditAction  = "bill.reversed"
)

var (
	// ErrDiscountNotPermitted is returned when a staff role exceeds its discount ceiling.
	ErrDiscountNotPermitted = errors.New("DiscountNotPermitted")
	// ErrManagerRequired is returned when a command requires manager-level authority.
	ErrManagerRequired = errors.New("manager role required")
)

// CommandService validates billing commands and emits immutable billing events.
type CommandService struct {
	database *db.DB
}

// NewCommandService creates a billing command service backed by the app database role.
func NewCommandService(database *db.DB) *CommandService {
	return &CommandService{database: database}
}

// CommandActor identifies the device and staff actor issuing a billing command.
type CommandActor struct {
	OrgID    string
	OutletID string
	DeviceID string
	StaffID  string
}

// CommandMeta carries event envelope fields that callers may provide explicitly.
type CommandMeta struct {
	EventID  string
	LocalSeq int64
	ClientTS time.Time
}

// OpenCommand opens a new bill.
type OpenCommand struct {
	CommandMeta
	BillID         string
	BillNumber     string
	ShiftSessionID string
	PlaceOfSupply  string
	GSTINBuyer     string
}

// AddLineCommand adds one menu item line to a bill and computes GST for it.
type AddLineCommand struct {
	CommandMeta
	BillID             string
	LineID             string
	MenuItemID         string
	QtyMillis          int64
	GSTRate            tax.RateBPS
	BuyerPlaceOfSupply string
}

// VoidLineCommand voids an existing bill line.
type VoidLineCommand struct {
	CommandMeta
	BillID string
	LineID string
}

// ApplyDiscountCommand applies an absolute discount amount to a bill.
type ApplyDiscountCommand struct {
	CommandMeta
	BillID        string
	DiscountMinor int64
}

// TakePaymentCommand records payment for the current bill net total.
type TakePaymentCommand struct {
	CommandMeta
	BillID      string
	PaymentID   string
	Mode        string
	AmountMinor int64
	Ref         string
	Settled     bool
}

// CancelCommand cancels a bill by emitting a cancellation event.
type CancelCommand struct {
	CommandMeta
	BillID string
	Reason string
}

// ReverseCommand emits a compensating reversal event for a paid bill.
type ReverseCommand struct {
	CommandMeta
	BillID          string
	OriginalEventID string
	Reason          string
}

// EmittedEvent describes the event row appended for a command.
type EmittedEvent struct {
	EventID   string
	Type      string
	BillID    string
	LocalSeq  int64
	ServerSeq int64
}

type preparedActor struct {
	CommandActor
	Role string
}

type menuItemSnapshot struct {
	ID         string
	Name       string
	PriceMinor int64
	HSNSACCode string
}

type billReversedPayload struct {
	BillID          string `json:"bill_id"`
	OriginalEventID string `json:"original_event_id,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// Open validates and emits BILL_OPENED.
func (s *CommandService) Open(ctx context.Context, actor CommandActor, command OpenCommand) (EmittedEvent, error) {
	var emitted EmittedEvent
	if err := s.withCommandTx(ctx, actor, func(txCtx context.Context, tx pgx.Tx, prepared preparedActor) error {
		billID, err := ensureCommandUUID(command.BillID)
		if err != nil {
			return fmt.Errorf("bill id: %w", err)
		}
		billNumber := strings.TrimSpace(command.BillNumber)
		if billNumber == "" {
			return fmt.Errorf("bill number is required")
		}
		if exists, err := billHasEvents(txCtx, tx, billID); err != nil {
			return err
		} else if exists {
			return fmt.Errorf("bill already exists")
		}
		shiftSessionID := strings.TrimSpace(command.ShiftSessionID)
		if shiftSessionID != "" {
			if err := requireOpenShiftSession(txCtx, tx, prepared, shiftSessionID); err != nil {
				return err
			}
		}

		placeOfSupply := strings.TrimSpace(command.PlaceOfSupply)
		if placeOfSupply == "" {
			outletPlace, err := outletPlaceOfSupply(txCtx, tx, prepared.OrgID, prepared.OutletID)
			if err != nil {
				return err
			}
			placeOfSupply = outletPlace
		}
		payload := billOpenedPayload{
			BillID:         billID,
			BillNumber:     billNumber,
			StaffID:        prepared.StaffID,
			ShiftSessionID: shiftSessionID,
			PlaceOfSupply:  placeOfSupply,
			GSTINBuyer:     strings.TrimSpace(command.GSTINBuyer),
		}
		emitted, err = appendBillingEvent(txCtx, tx, prepared, command.CommandMeta, EventBillOpened, billID, payload)

		return err
	}); err != nil {
		return EmittedEvent{}, err
	}

	return emitted, nil
}

// AddLine validates and emits LINE_ADDED with deterministic GST values.
func (s *CommandService) AddLine(ctx context.Context, actor CommandActor, command AddLineCommand) (EmittedEvent, error) {
	var emitted EmittedEvent
	if err := s.withCommandTx(ctx, actor, func(txCtx context.Context, tx pgx.Tx, prepared preparedActor) error {
		state, err := requireBillState(txCtx, tx, command.BillID)
		if err != nil {
			return err
		}
		if state.Status == "CANCELLED" {
			return fmt.Errorf("cancelled bill cannot be edited")
		}
		if state.Reversed {
			return fmt.Errorf("reversed bill cannot be edited")
		}
		item, err := loadMenuItem(txCtx, tx, prepared.OrgID, prepared.OutletID, command.MenuItemID)
		if err != nil {
			return err
		}
		if command.QtyMillis <= 0 {
			return fmt.Errorf("quantity must be positive")
		}
		if command.GSTRate < 0 {
			return fmt.Errorf("GST rate must be non-negative")
		}
		lineID, err := ensureCommandUUID(command.LineID)
		if err != nil {
			return fmt.Errorf("line id: %w", err)
		}
		taxableMinor, err := computeTaxableMinor(item.PriceMinor, command.QtyMillis)
		if err != nil {
			return err
		}
		lineTax, err := tax.ComputeLine(tax.LineInput{
			TaxableMinor:        taxableMinor,
			GSTRate:             command.GSTRate,
			OutletPlaceOfSupply: state.PlaceOfSupply,
			BuyerPlaceOfSupply:  command.BuyerPlaceOfSupply,
		})
		if err != nil {
			return err
		}
		payload := lineAddedPayload{
			BillID:         state.BillID,
			LineID:         lineID,
			MenuItemID:     item.ID,
			Name:           item.Name,
			Qty:            float64(command.QtyMillis) / float64(qtyMillisPerUnit),
			RateMinor:      item.PriceMinor,
			HSNSACCode:     item.HSNSACCode,
			TaxableMinor:   lineTax.TaxableMinor,
			CGSTRate:       ratePercent(lineTax.CGSTRate),
			CGSTMinor:      lineTax.CGSTMinor,
			SGSTRate:       ratePercent(lineTax.SGSTRate),
			SGSTMinor:      lineTax.SGSTMinor,
			IGSTRate:       ratePercent(lineTax.IGSTRate),
			IGSTMinor:      lineTax.IGSTMinor,
			LineTotalMinor: lineTax.LineTotalMinor,
		}
		emitted, err = appendBillingEvent(txCtx, tx, prepared, command.CommandMeta, EventLineAdded, state.BillID, payload)

		return err
	}); err != nil {
		return EmittedEvent{}, err
	}

	return emitted, nil
}

// VoidLine validates and emits LINE_VOIDED.
func (s *CommandService) VoidLine(ctx context.Context, actor CommandActor, command VoidLineCommand) (EmittedEvent, error) {
	var emitted EmittedEvent
	if err := s.withCommandTx(ctx, actor, func(txCtx context.Context, tx pgx.Tx, prepared preparedActor) error {
		state, err := requireBillState(txCtx, tx, command.BillID)
		if err != nil {
			return err
		}
		if state.Reversed {
			return fmt.Errorf("reversed bill cannot be edited")
		}
		lineID := strings.TrimSpace(command.LineID)
		if lineID == "" {
			return fmt.Errorf("line id is required")
		}
		if _, ok := state.Lines[lineID]; !ok {
			return fmt.Errorf("line does not exist")
		}
		payload := lineVoidedPayload{BillID: state.BillID, LineID: lineID}
		emitted, err = appendBillingEvent(txCtx, tx, prepared, command.CommandMeta, EventLineVoided, state.BillID, payload)

		return err
	}); err != nil {
		return EmittedEvent{}, err
	}

	return emitted, nil
}

// ApplyDiscount validates role ceilings and emits DISCOUNT_APPLIED.
func (s *CommandService) ApplyDiscount(ctx context.Context, actor CommandActor, command ApplyDiscountCommand) (EmittedEvent, error) {
	var emitted EmittedEvent
	if err := s.withCommandTx(ctx, actor, func(txCtx context.Context, tx pgx.Tx, prepared preparedActor) error {
		state, err := requireBillState(txCtx, tx, command.BillID)
		if err != nil {
			return err
		}
		if state.Reversed {
			return fmt.Errorf("reversed bill cannot be edited")
		}
		if command.DiscountMinor < 0 {
			return fmt.Errorf("discount must be non-negative")
		}
		if command.DiscountMinor > state.GrossMinor {
			return fmt.Errorf("discount exceeds gross total")
		}
		if err := enforceDiscountLimit(prepared.Role, state.GrossMinor, command.DiscountMinor); err != nil {
			return err
		}
		payload := discountAppliedPayload{BillID: state.BillID, DiscountMinor: command.DiscountMinor}
		emitted, err = appendBillingEvent(txCtx, tx, prepared, command.CommandMeta, EventDiscountApplied, state.BillID, payload)
		if err != nil {
			return err
		}

		after := state
		after.DiscountMinor = command.DiscountMinor
		recalculateBillTotals(&after)
		return recordBillingAudit(txCtx, tx, prepared, emitted.EventID, billingDiscountAuditAction, state.BillID, billAuditSnapshotFromState(state, nil), billAuditSnapshotFromState(after, nil))
	}); err != nil {
		return EmittedEvent{}, err
	}

	return emitted, nil
}

// TakePayment validates and emits PAYMENT_TAKEN.
func (s *CommandService) TakePayment(ctx context.Context, actor CommandActor, command TakePaymentCommand) (EmittedEvent, error) {
	var emitted EmittedEvent
	if err := s.withCommandTx(ctx, actor, func(txCtx context.Context, tx pgx.Tx, prepared preparedActor) error {
		state, err := requireBillState(txCtx, tx, command.BillID)
		if err != nil {
			return err
		}
		if state.Reversed {
			return fmt.Errorf("reversed bill cannot be paid")
		}
		if state.Status == "PAID" {
			return fmt.Errorf("bill is already paid")
		}
		paymentID, err := ensureCommandUUID(command.PaymentID)
		if err != nil {
			return fmt.Errorf("payment id: %w", err)
		}
		mode := strings.ToUpper(strings.TrimSpace(command.Mode))
		if mode == "" {
			return fmt.Errorf("payment mode is required")
		}
		if command.AmountMinor <= 0 {
			return fmt.Errorf("payment amount must be positive")
		}
		if command.AmountMinor != state.NetMinor {
			return fmt.Errorf("payment amount must equal bill net total")
		}
		payload := paymentTakenPayload{
			BillID:      state.BillID,
			PaymentID:   paymentID,
			Mode:        mode,
			AmountMinor: command.AmountMinor,
			Ref:         strings.TrimSpace(command.Ref),
			Settled:     command.Settled,
		}
		emitted, err = appendBillingEvent(txCtx, tx, prepared, command.CommandMeta, EventPaymentTaken, state.BillID, payload)

		return err
	}); err != nil {
		return EmittedEvent{}, err
	}

	return emitted, nil
}

// Cancel emits BILL_CANCELLED for an existing bill.
func (s *CommandService) Cancel(ctx context.Context, actor CommandActor, command CancelCommand) (EmittedEvent, error) {
	var emitted EmittedEvent
	if err := s.withCommandTx(ctx, actor, func(txCtx context.Context, tx pgx.Tx, prepared preparedActor) error {
		state, err := requireBillState(txCtx, tx, command.BillID)
		if err != nil {
			return err
		}
		if state.Reversed {
			return fmt.Errorf("bill is already reversed")
		}
		if state.Status == "CANCELLED" {
			return fmt.Errorf("bill is already cancelled")
		}
		payload := map[string]string{
			"bill_id": state.BillID,
			"reason":  strings.TrimSpace(command.Reason),
		}
		emitted, err = appendBillingEvent(txCtx, tx, prepared, command.CommandMeta, EventBillCancelled, state.BillID, payload)
		if err != nil {
			return err
		}

		after := state
		after.Status = "CANCELLED"
		return recordBillingAudit(txCtx, tx, prepared, emitted.EventID, billingCancelAuditAction, state.BillID, billAuditSnapshotFromState(state, nil), billAuditSnapshotFromState(after, map[string]any{
			"reason": strings.TrimSpace(command.Reason),
		}))
	}); err != nil {
		return EmittedEvent{}, err
	}

	return emitted, nil
}

// Reverse emits BILL_REVERSED and requires manager-level authority.
func (s *CommandService) Reverse(ctx context.Context, actor CommandActor, command ReverseCommand) (EmittedEvent, error) {
	var emitted EmittedEvent
	if err := s.withCommandTx(ctx, actor, func(txCtx context.Context, tx pgx.Tx, prepared preparedActor) error {
		if !isManagerRole(prepared.Role) {
			return ErrManagerRequired
		}
		state, err := requireBillState(txCtx, tx, command.BillID)
		if err != nil {
			return err
		}
		if state.Reversed {
			return fmt.Errorf("bill is already reversed")
		}
		if state.Status != "PAID" {
			return fmt.Errorf("only paid bills can be reversed")
		}
		originalEventID := strings.TrimSpace(command.OriginalEventID)
		if originalEventID == "" {
			return fmt.Errorf("original event id is required")
		}
		if err := requireOriginalPaymentEvent(txCtx, tx, state.BillID, originalEventID); err != nil {
			return err
		}
		payload := billReversedPayload{
			BillID:          state.BillID,
			OriginalEventID: originalEventID,
			Reason:          strings.TrimSpace(command.Reason),
		}
		emitted, err = appendBillingEvent(txCtx, tx, prepared, command.CommandMeta, EventBillReversed, state.BillID, payload)
		if err != nil {
			return err
		}

		after := state
		after.Status = "CANCELLED"
		after.DiscountMinor = state.GrossMinor
		after.Payments = map[string]paymentProjection{}
		after.Reversed = true
		recalculateBillTotals(&after)
		return recordBillingAudit(txCtx, tx, prepared, emitted.EventID, billingReverseAuditAction, state.BillID, billAuditSnapshotFromState(state, nil), billAuditSnapshotFromState(after, map[string]any{
			"original_event_id": originalEventID,
			"reason":            strings.TrimSpace(command.Reason),
		}))
	}); err != nil {
		return EmittedEvent{}, err
	}

	return emitted, nil
}

func (s *CommandService) withCommandTx(ctx context.Context, actor CommandActor, fn func(context.Context, pgx.Tx, preparedActor) error) error {
	if s == nil || s.database == nil {
		return fmt.Errorf("billing command service is not configured")
	}
	if fn == nil {
		return fmt.Errorf("command transaction function is nil")
	}
	actor = normalizeCommandActor(actor)
	if err := validateCommandActor(actor); err != nil {
		return err
	}

	return s.database.Tx(db.ContextWithTenant(ctx, actor.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		role, err := loadActorRole(txCtx, tx, actor)
		if err != nil {
			return err
		}
		return fn(txCtx, tx, preparedActor{CommandActor: actor, Role: role})
	})
}

func normalizeCommandActor(actor CommandActor) CommandActor {
	return CommandActor{
		OrgID:    strings.TrimSpace(actor.OrgID),
		OutletID: strings.TrimSpace(actor.OutletID),
		DeviceID: strings.TrimSpace(actor.DeviceID),
		StaffID:  strings.TrimSpace(actor.StaffID),
	}
}

func validateCommandActor(actor CommandActor) error {
	if actor.OrgID == "" {
		return fmt.Errorf("org id is required")
	}
	if actor.OutletID == "" {
		return fmt.Errorf("outlet id is required")
	}
	if actor.DeviceID == "" {
		return fmt.Errorf("device id is required")
	}
	if actor.StaffID == "" {
		return fmt.Errorf("staff id is required")
	}

	return nil
}

func loadActorRole(ctx context.Context, tx pgx.Tx, actor CommandActor) (string, error) {
	var role string
	err := tx.QueryRow(ctx, `
		SELECT s.role
		FROM staff s
		JOIN devices d ON d.org_id = s.org_id
		WHERE s.org_id = $1
			AND s.id = $2
			AND s.current_outlet_id = $3
			AND s.status = 'ACTIVE'
			AND d.id = $4
			AND d.outlet_id = $3
			AND d.status = 'ACTIVE'
		LIMIT 1
	`, actor.OrgID, actor.StaffID, actor.OutletID, actor.DeviceID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("active staff/device actor is required")
	}
	if err != nil {
		return "", fmt.Errorf("load actor role: %w", err)
	}

	return strings.ToUpper(strings.TrimSpace(role)), nil
}

func requireBillState(ctx context.Context, tx pgx.Tx, billID string) (billProjection, error) {
	billID = strings.TrimSpace(billID)
	if billID == "" {
		return billProjection{}, fmt.Errorf("bill id is required")
	}
	events, err := loadBillEvents(ctx, tx, billID)
	if err != nil {
		return billProjection{}, err
	}
	if len(events) == 0 {
		return billProjection{}, fmt.Errorf("bill does not exist")
	}
	state, err := foldBillEvents(events)
	if err != nil {
		return billProjection{}, err
	}

	return state, nil
}

func billHasEvents(ctx context.Context, tx pgx.Tx, billID string) (bool, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM events
			WHERE bill_id = $1::uuid
				OR payload->>'bill_id' = $1::text
		)
	`, billID).Scan(&exists); err != nil {
		return false, fmt.Errorf("check existing bill events: %w", err)
	}

	return exists, nil
}

func requireOriginalPaymentEvent(ctx context.Context, tx pgx.Tx, billID string, eventID string) error {
	billID = strings.TrimSpace(billID)
	eventID = strings.TrimSpace(eventID)
	if billID == "" || eventID == "" {
		return fmt.Errorf("bill id and original event id are required")
	}

	var eventType string
	err := tx.QueryRow(ctx, `
		SELECT type
		FROM events
		WHERE event_id = $1::uuid
			AND (
				bill_id = $2::uuid
				OR payload->>'bill_id' = $2::text
			)
		LIMIT 1
	`, eventID, billID).Scan(&eventType)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("original event does not exist")
	}
	if err != nil {
		return fmt.Errorf("load original reversal event: %w", err)
	}
	if strings.ToUpper(strings.TrimSpace(eventType)) != EventPaymentTaken {
		return fmt.Errorf("original event must be PAYMENT_TAKEN")
	}

	return nil
}

func requireOpenShiftSession(ctx context.Context, tx pgx.Tx, actor preparedActor, shiftSessionID string) error {
	shiftSessionID = strings.TrimSpace(shiftSessionID)
	if shiftSessionID == "" {
		return fmt.Errorf("shift session id is required")
	}

	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM shift_sessions
			WHERE org_id = $1
				AND outlet_id = $2
				AND staff_id = $3
				AND id = $4
				AND status = 'OPEN'
				AND closed_at IS NULL
		)
	`, actor.OrgID, actor.OutletID, actor.StaffID, shiftSessionID).Scan(&exists); err != nil {
		return fmt.Errorf("check open shift session: %w", err)
	}
	if !exists {
		return fmt.Errorf("open shift session is required")
	}

	return nil
}

func outletPlaceOfSupply(ctx context.Context, tx pgx.Tx, orgID string, outletID string) (string, error) {
	var placeOfSupply string
	err := tx.QueryRow(ctx, `
		SELECT place_of_supply
		FROM outlets
		WHERE org_id = $1
			AND id = $2
		LIMIT 1
	`, orgID, outletID).Scan(&placeOfSupply)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("outlet does not exist")
	}
	if err != nil {
		return "", fmt.Errorf("load outlet place of supply: %w", err)
	}
	placeOfSupply = strings.TrimSpace(placeOfSupply)
	if placeOfSupply == "" {
		return "", fmt.Errorf("outlet place of supply is required")
	}

	return placeOfSupply, nil
}

func loadMenuItem(ctx context.Context, tx pgx.Tx, orgID string, outletID string, menuItemID string) (menuItemSnapshot, error) {
	menuItemID = strings.TrimSpace(menuItemID)
	if menuItemID == "" {
		return menuItemSnapshot{}, fmt.Errorf("menu item id is required")
	}
	var item menuItemSnapshot
	var outlet sql.NullString
	err := tx.QueryRow(ctx, `
		SELECT id::text, name, price_minor, hsn_sac_code, outlet_id::text
		FROM menu_items
		WHERE org_id = $1
			AND id = $2
			AND active = true
			AND (outlet_id IS NULL OR outlet_id = $3)
		LIMIT 1
	`, orgID, menuItemID, outletID).Scan(&item.ID, &item.Name, &item.PriceMinor, &item.HSNSACCode, &outlet)
	if errors.Is(err, pgx.ErrNoRows) {
		return menuItemSnapshot{}, fmt.Errorf("active menu item does not exist")
	}
	if err != nil {
		return menuItemSnapshot{}, fmt.Errorf("load menu item: %w", err)
	}
	item.Name = strings.TrimSpace(item.Name)
	item.HSNSACCode = strings.TrimSpace(item.HSNSACCode)
	if item.Name == "" || item.HSNSACCode == "" {
		return menuItemSnapshot{}, fmt.Errorf("menu item name and HSN/SAC are required")
	}

	return item, nil
}

func appendBillingEvent(ctx context.Context, tx pgx.Tx, actor preparedActor, meta CommandMeta, eventType string, billID string, payload any) (EmittedEvent, error) {
	eventID, err := ensureCommandUUID(meta.EventID)
	if err != nil {
		return EmittedEvent{}, fmt.Errorf("event id: %w", err)
	}
	localSeq := meta.LocalSeq
	if localSeq < 0 {
		return EmittedEvent{}, fmt.Errorf("local_seq must be non-negative")
	}
	if localSeq == 0 {
		localSeq, err = nextCommandLocalSeq(ctx, tx, actor.DeviceID)
		if err != nil {
			return EmittedEvent{}, err
		}
	}
	clientTS := meta.ClientTS
	if clientTS.IsZero() {
		clientTS = time.Now().UTC()
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return EmittedEvent{}, fmt.Errorf("marshal event payload: %w", err)
	}

	eventType = strings.ToUpper(strings.TrimSpace(eventType))
	var serverSeq int64
	err = tx.QueryRow(ctx, `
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
		eventID,
		actor.OrgID,
		actor.OutletID,
		actor.DeviceID,
		actor.StaffID,
		localSeq,
		clientTS,
		eventType,
		billingCommandSchemaVersion,
		string(payloadBytes),
		billID,
	).Scan(&serverSeq)
	if err != nil {
		return EmittedEvent{}, fmt.Errorf("insert billing event: %w", err)
	}

	outboxPayload, err := billingEventOutboxPayload(actor, eventID, eventType, billID, localSeq, serverSeq, clientTS)
	if err != nil {
		return EmittedEvent{}, err
	}
	if err := enqueueBillingEvent(ctx, tx, actor.OrgID, eventType, billID, outboxPayload); err != nil {
		return EmittedEvent{}, err
	}

	return EmittedEvent{
		EventID:   eventID,
		Type:      eventType,
		BillID:    billID,
		LocalSeq:  localSeq,
		ServerSeq: serverSeq,
	}, nil
}

func nextCommandLocalSeq(ctx context.Context, tx pgx.Tx, deviceID string) (int64, error) {
	if _, err := tx.Exec(ctx, `
		SELECT 1
		FROM devices
		WHERE id = $1
		FOR UPDATE
	`, deviceID); err != nil {
		return 0, fmt.Errorf("lock command device: %w", err)
	}

	var nextSeq int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(max(local_seq), 0) + 1
		FROM events
		WHERE device_id = $1
	`, deviceID).Scan(&nextSeq); err != nil {
		return 0, fmt.Errorf("allocate command local_seq: %w", err)
	}
	if nextSeq <= 0 {
		return 0, fmt.Errorf("allocated local_seq is invalid")
	}

	return nextSeq, nil
}

func billingEventOutboxPayload(actor preparedActor, eventID string, eventType string, billID string, localSeq int64, serverSeq int64, clientTS time.Time) ([]byte, error) {
	payload := map[string]any{
		"event_id":       eventID,
		"org_id":         actor.OrgID,
		"outlet_id":      actor.OutletID,
		"device_id":      actor.DeviceID,
		"staff_id":       actor.StaffID,
		"local_seq":      localSeq,
		"server_seq":     serverSeq,
		"client_ts":      clientTS,
		"type":           eventType,
		"schema_version": billingCommandSchemaVersion,
		"bill_id":        billID,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal billing event outbox payload: %w", err)
	}

	return encoded, nil
}

func enqueueBillingEvent(ctx context.Context, tx pgx.Tx, orgID string, eventType string, billID string, outboxPayload []byte) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox (org_id, topic, payload)
		VALUES ($1, $2, $3::jsonb)
	`, orgID, billingEventTopic(eventType), string(outboxPayload)); err != nil {
		return fmt.Errorf("insert billing event outbox row: %w", err)
	}
	if strings.TrimSpace(billID) == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO jobs (org_id, kind, payload)
		VALUES ($1, $2, $3::jsonb)
	`, orgID, ProjectEventJobKind, string(outboxPayload)); err != nil {
		return fmt.Errorf("enqueue billing projection job: %w", err)
	}

	return nil
}

func computeTaxableMinor(rateMinor int64, qtyMillis int64) (int64, error) {
	if rateMinor < 0 {
		return 0, fmt.Errorf("rate minor must be non-negative")
	}
	if qtyMillis <= 0 {
		return 0, fmt.Errorf("quantity must be positive")
	}
	if rateMinor != 0 && qtyMillis > maxInt64/rateMinor {
		return 0, fmt.Errorf("line taxable value overflow")
	}
	product := rateMinor * qtyMillis
	roundingHalf := qtyMillisPerUnit / 2
	if product > maxInt64-roundingHalf {
		return 0, fmt.Errorf("line taxable value overflow")
	}

	return (product + roundingHalf) / qtyMillisPerUnit, nil
}

func enforceDiscountLimit(role string, grossMinor int64, discountMinor int64) error {
	maxRate := discountMaxRate(role)
	maxDiscount, err := tax.PercentOfMinor(grossMinor, maxRate)
	if err != nil {
		return err
	}
	if discountMinor > maxDiscount {
		return ErrDiscountNotPermitted
	}

	return nil
}

func discountMaxRate(role string) tax.RateBPS {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "OWNER", "ADMIN", "MANAGER":
		return 10000
	case "WAITER":
		return 500
	default:
		return 0
	}
}

func isManagerRole(role string) bool {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "OWNER", "ADMIN", "MANAGER":
		return true
	default:
		return false
	}
}

func recordBillingAudit(ctx context.Context, tx pgx.Tx, actor preparedActor, requestID string, action string, billID string, before any, after any) error {
	return audit.Record(ctx, tx, audit.Event{
		OrgID:         actor.OrgID,
		ActorStaffID:  actor.StaffID,
		ActorDeviceID: actor.DeviceID,
		Action:        action,
		TargetType:    "bill",
		TargetID:      billID,
		Before:        before,
		After:         after,
		RequestID:     requestID,
	})
}

func billAuditSnapshotFromState(state billProjection, extra map[string]any) map[string]any {
	snapshot := map[string]any{
		"bill_id":        state.BillID,
		"status":         state.Status,
		"gross_minor":    state.GrossMinor,
		"discount_minor": state.DiscountMinor,
		"net_minor":      state.NetMinor,
		"reversed":       state.Reversed,
		"line_count":     len(state.Lines),
		"payment_count":  len(state.Payments),
	}
	for key, value := range extra {
		snapshot[key] = value
	}

	return snapshot
}

func ratePercent(rate tax.RateBPS) float64 {
	return float64(rate) / 100
}

func billingEventTopic(eventType string) string {
	return "events." + strings.ToLower(strings.TrimSpace(eventType))
}

func ensureCommandUUID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value != "" {
		return value, nil
	}

	return newCommandUUID()
}

func newCommandUUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16]), nil
}
