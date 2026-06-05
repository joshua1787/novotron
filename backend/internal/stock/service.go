package stock

import (
	"context"
	"database/sql"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/db"
)

const (
	EventPurchaseIn     = "PURCHASE_IN"
	EventRecipeConsumed = "RECIPE_CONSUMED"
	EventWastage        = "WASTAGE"
	EventManualAdjust   = "MANUAL_ADJUST"
	EventStocktake      = "STOCKTAKE"
)

// Service records stock movements and derives recipe consumption from paid bills.
type Service struct {
	database *db.DB
}

// NewService creates a stock service backed by the app database role.
func NewService(database *db.DB) *Service {
	return &Service{database: database}
}

// Event describes a persisted stock event row.
type Event struct {
	ID           string
	OrgID        string
	OutletID     string
	IngredientID string
	Type         string
	Qty          string
	Ref          string
	ServerSeq    int64
	CreatedAt    time.Time
}

// RecordCommand is a validated manual stock movement command.
type RecordCommand struct {
	OrgID        string
	OutletID     string
	IngredientID string
	Type         string
	Qty          string
	Ref          string
	CreatedAt    time.Time
}

// RecordPurchaseIn stores a PURCHASE_IN event.
func (s *Service) RecordPurchaseIn(ctx context.Context, command RecordCommand) (Event, error) {
	command.Type = EventPurchaseIn
	return s.Record(ctx, command)
}

// RecordWastage stores a WASTAGE event.
func (s *Service) RecordWastage(ctx context.Context, command RecordCommand) (Event, error) {
	command.Type = EventWastage
	return s.Record(ctx, command)
}

// RecordManualAdjust stores a signed MANUAL_ADJUST event.
func (s *Service) RecordManualAdjust(ctx context.Context, command RecordCommand) (Event, error) {
	command.Type = EventManualAdjust
	return s.Record(ctx, command)
}

// RecordStocktake stores a STOCKTAKE event.
func (s *Service) RecordStocktake(ctx context.Context, command RecordCommand) (Event, error) {
	command.Type = EventStocktake
	return s.Record(ctx, command)
}

// Record stores one manual stock event. RECIPE_CONSUMED is derived from bills and is rejected here.
func (s *Service) Record(ctx context.Context, command RecordCommand) (Event, error) {
	if s == nil || s.database == nil {
		return Event{}, fmt.Errorf("stock service is not configured")
	}
	normalized, err := normalizeRecordCommand(command)
	if err != nil {
		return Event{}, err
	}

	var event Event
	if err := s.database.Tx(db.ContextWithTenant(ctx, normalized.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		persisted, err := insertManualEvent(txCtx, tx, normalized)
		if err != nil {
			return err
		}
		event = persisted
		return nil
	}); err != nil {
		return Event{}, err
	}

	return event, nil
}

// DeriveRecipeConsumedForPaidBill writes RECIPE_CONSUMED rows for a paid bill's recipe math.
func (s *Service) DeriveRecipeConsumedForPaidBill(ctx context.Context, orgID string, billID string) ([]Event, error) {
	orgID = strings.TrimSpace(orgID)
	billID = strings.TrimSpace(billID)
	if s == nil || s.database == nil {
		return nil, fmt.Errorf("stock service is not configured")
	}
	if orgID == "" {
		return nil, fmt.Errorf("org ID is required")
	}
	if billID == "" {
		return nil, fmt.Errorf("bill ID is required")
	}

	var events []Event
	if err := s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		var err error
		events, err = DeriveRecipeConsumedForPaidBillInTx(txCtx, tx, orgID, billID)
		return err
	}); err != nil {
		return nil, err
	}

	return events, nil
}

// DeriveRecipeConsumedForPaidBillInTx writes bill-derived stock rows inside an existing tenant tx.
func DeriveRecipeConsumedForPaidBillInTx(ctx context.Context, tx pgx.Tx, orgID string, billID string) ([]Event, error) {
	orgID = strings.TrimSpace(orgID)
	billID = strings.TrimSpace(billID)
	if tx == nil {
		return nil, fmt.Errorf("transaction is required")
	}
	if orgID == "" {
		return nil, fmt.Errorf("org ID is required")
	}
	if billID == "" {
		return nil, fmt.Errorf("bill ID is required")
	}

	var status string
	if err := tx.QueryRow(ctx, `
		SELECT status
		FROM bills
		WHERE org_id = $1::uuid
			AND id = $2::uuid
	`, orgID, billID).Scan(&status); err != nil {
		if err == pgx.ErrNoRows {
			return nil, fmt.Errorf("bill not found")
		}
		return nil, fmt.Errorf("load bill status: %w", err)
	}
	if status != "PAID" {
		return nil, fmt.Errorf("bill must be PAID to derive recipe consumption")
	}

	rows, err := tx.Query(ctx, `
		WITH consumption AS (
			SELECT
				b.org_id,
				b.outlet_id,
				r.ingredient_id,
				SUM(bl.qty * r.qty_per_unit)::numeric(14, 4) AS qty,
				('bill:' || b.id::text || ':ingredient:' || r.ingredient_id::text) AS ref
			FROM bills b
			JOIN bill_lines bl
				ON bl.org_id = b.org_id
				AND bl.bill_id = b.id
			JOIN recipes r
				ON r.org_id = bl.org_id
				AND r.menu_item_id = bl.menu_item_id
			WHERE b.org_id = $1::uuid
				AND b.id = $2::uuid
				AND b.status = 'PAID'
			GROUP BY b.org_id, b.outlet_id, r.ingredient_id, b.id
			HAVING SUM(bl.qty * r.qty_per_unit) <> 0
		),
		upserted AS (
			INSERT INTO stock_events (
				org_id,
				outlet_id,
				ingredient_id,
				type,
				qty,
				ref
			)
			SELECT
				org_id,
				outlet_id,
				ingredient_id,
				$3,
				qty,
				ref
			FROM consumption
			ON CONFLICT (org_id, type, ingredient_id, ref) WHERE ref IS NOT NULL
			DO UPDATE SET
				outlet_id = EXCLUDED.outlet_id,
				qty = EXCLUDED.qty
			RETURNING
				id::text,
				org_id::text,
				outlet_id::text,
				ingredient_id::text,
				type,
				qty::text,
				ref,
				server_seq,
				created_at
		)
		SELECT
			id,
			org_id,
			outlet_id,
			ingredient_id,
			type,
			qty,
			ref,
			server_seq,
			created_at
		FROM upserted
		ORDER BY ingredient_id
	`, orgID, billID, EventRecipeConsumed)
	if err != nil {
		return nil, fmt.Errorf("derive recipe consumption: %w", err)
	}
	defer rows.Close()

	events := []Event{}
	for rows.Next() {
		event, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recipe consumption events: %w", err)
	}

	return events, nil
}

func normalizeRecordCommand(command RecordCommand) (RecordCommand, error) {
	command.OrgID = strings.TrimSpace(command.OrgID)
	command.OutletID = strings.TrimSpace(command.OutletID)
	command.IngredientID = strings.TrimSpace(command.IngredientID)
	command.Type = strings.ToUpper(strings.TrimSpace(command.Type))
	command.Qty = strings.TrimSpace(command.Qty)
	command.Ref = strings.TrimSpace(command.Ref)

	if command.OrgID == "" {
		return RecordCommand{}, fmt.Errorf("org ID is required")
	}
	if command.OutletID == "" {
		return RecordCommand{}, fmt.Errorf("outlet ID is required")
	}
	if command.IngredientID == "" {
		return RecordCommand{}, fmt.Errorf("ingredient ID is required")
	}
	if !isManualEventType(command.Type) {
		return RecordCommand{}, fmt.Errorf("unsupported manual stock event type %q", command.Type)
	}
	if err := validateQty(command.Type, command.Qty); err != nil {
		return RecordCommand{}, err
	}

	return command, nil
}

func insertManualEvent(ctx context.Context, tx pgx.Tx, command RecordCommand) (Event, error) {
	if command.CreatedAt.IsZero() {
		return queryManualEvent(ctx, tx, `
			INSERT INTO stock_events (
				org_id,
				outlet_id,
				ingredient_id,
				type,
				qty,
				ref
			)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::numeric, NULLIF($6, ''))
			RETURNING
				id::text,
				org_id::text,
				outlet_id::text,
				ingredient_id::text,
				type,
				qty::text,
				ref,
				server_seq,
				created_at
		`, command)
	}

	return queryManualEvent(ctx, tx, `
		INSERT INTO stock_events (
			org_id,
			outlet_id,
			ingredient_id,
			type,
			qty,
			ref,
			created_at
		)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::numeric, NULLIF($6, ''), $7)
		RETURNING
			id::text,
			org_id::text,
			outlet_id::text,
			ingredient_id::text,
			type,
			qty::text,
			ref,
			server_seq,
			created_at
	`, command)
}

func queryManualEvent(ctx context.Context, tx pgx.Tx, query string, command RecordCommand) (Event, error) {
	args := []any{
		command.OrgID,
		command.OutletID,
		command.IngredientID,
		command.Type,
		command.Qty,
		command.Ref,
	}
	if !command.CreatedAt.IsZero() {
		args = append(args, command.CreatedAt)
	}

	event, err := scanEvent(tx.QueryRow(ctx, query, args...))
	if err != nil {
		return Event{}, fmt.Errorf("insert stock event: %w", err)
	}

	return event, nil
}

type eventScanner interface {
	Scan(dest ...any) error
}

func scanEvent(scanner eventScanner) (Event, error) {
	var event Event
	var ref sql.NullString
	if err := scanner.Scan(
		&event.ID,
		&event.OrgID,
		&event.OutletID,
		&event.IngredientID,
		&event.Type,
		&event.Qty,
		&ref,
		&event.ServerSeq,
		&event.CreatedAt,
	); err != nil {
		return Event{}, err
	}
	if ref.Valid {
		event.Ref = ref.String
	}

	return event, nil
}

func isManualEventType(eventType string) bool {
	switch eventType {
	case EventPurchaseIn, EventWastage, EventManualAdjust, EventStocktake:
		return true
	default:
		return false
	}
}

func validateQty(eventType string, qty string) error {
	if qty == "" {
		return fmt.Errorf("quantity is required")
	}
	value, ok := new(big.Rat).SetString(qty)
	if !ok {
		return fmt.Errorf("quantity must be numeric")
	}

	switch eventType {
	case EventManualAdjust:
		if value.Sign() == 0 {
			return fmt.Errorf("manual adjustment quantity cannot be zero")
		}
	default:
		if value.Sign() <= 0 {
			return fmt.Errorf("quantity must be positive")
		}
	}

	return nil
}
