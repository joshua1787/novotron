package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
)

const (
	adminDatabaseRole = "novotron_admin"
	dateLayout        = time.DateOnly
	defaultDemoDate   = "2026-06-06"
)

type seedConfig struct {
	DatabaseURL  string
	BusinessDate time.Time
}

type demoIDs struct {
	Org                 string
	Outlet              string
	OwnerUser           string
	ManagerUser         string
	ManagerStaff        string
	CashierStaff        string
	PeerStaff           string
	ManagerStaffHistory string
	CashierStaffHistory string
	PeerStaffHistory    string
	Device              string
	ShiftCashier        string
	ShiftPeer           string
	Digest              string
}

var ids = demoIDs{
	Org:                 "92000000-0000-4000-8000-000000000001",
	Outlet:              "92000000-0000-4000-8000-000000000002",
	OwnerUser:           "92000000-0000-4000-8000-000000000003",
	ManagerUser:         "92000000-0000-4000-8000-000000000004",
	ManagerStaff:        "92000000-0000-4000-8000-000000000005",
	CashierStaff:        "92000000-0000-4000-8000-000000000006",
	PeerStaff:           "92000000-0000-4000-8000-000000000007",
	Device:              "92000000-0000-4000-8000-000000000008",
	ShiftCashier:        "92000000-0000-4000-8000-000000000009",
	ShiftPeer:           "92000000-0000-4000-8000-000000000010",
	Digest:              "92000000-0000-4000-8000-000000000011",
	ManagerStaffHistory: "92000000-0000-4000-8000-000000000012",
	CashierStaffHistory: "92000000-0000-4000-8000-000000000013",
	PeerStaffHistory:    "92000000-0000-4000-8000-000000000014",
}

type staffSeedRow struct {
	ID          string
	HistoryID   string
	Role        string
	DisplayName string
	PINHash     string
}

type billSeedRow struct {
	ID                 string
	LineID             string
	PaymentID          string
	BillNumber         string
	StaffID            string
	ShiftID            string
	MenuItemID         string
	ItemName           string
	Status             string
	PaymentMode        string
	NetMinor           int64
	ValueBefore        int64
	ValueAfter         int64
	EditedAfterPayment bool
	CreatedAt          time.Time
	PaidAt             *time.Time
	CancelledAt        *time.Time
	EditedAt           *time.Time
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "seed-demo: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("seed-demo", flag.ContinueOnError)
	fs.SetOutput(output)

	databaseURL := fs.String("database-url", "", "admin Postgres URL; defaults to DATABASE_URL")
	businessDate := fs.String("business-date", defaultDemoDate, "demo business date in YYYY-MM-DD")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		printUsage(output)
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	dsn := strings.TrimSpace(*databaseURL)
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if dsn == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}
	if err := requireAdminDatabaseRole(dsn); err != nil {
		return err
	}

	parsedDate, err := time.ParseInLocation(dateLayout, strings.TrimSpace(*businessDate), time.UTC)
	if err != nil {
		return fmt.Errorf("parse -business-date: %w", err)
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		_ = db.Close()
	}()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	cfg := seedConfig{
		DatabaseURL:  dsn,
		BusinessDate: parsedDate,
	}
	if err := seedDemo(ctx, db, cfg); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(output, "seeded demo org %s / outlet %s for %s\n", ids.Org, ids.Outlet, parsedDate.Format(dateLayout))
	_, _ = fmt.Fprintln(output, "owner login: owner@demo.novotron.ai")
	_, _ = fmt.Fprintln(output, "staff PINs: manager 1357, cashier 2468, peer 8642")
	return nil
}

func requireAdminDatabaseRole(databaseURL string) error {
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	if cfg.User != adminDatabaseRole {
		return fmt.Errorf("DATABASE_URL must connect as %s, got %q", adminDatabaseRole, cfg.User)
	}

	return nil
}

func seedDemo(ctx context.Context, db *sql.DB, cfg seedConfig) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin seed transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := seedTenant(ctx, tx, cfg.BusinessDate); err != nil {
		return err
	}
	if err := seedCatalog(ctx, tx); err != nil {
		return err
	}
	if err := seedDemoTradingDay(ctx, tx, cfg.BusinessDate); err != nil {
		return err
	}
	if err := seedDemoEvidence(ctx, tx, cfg.BusinessDate); err != nil {
		return err
	}
	if err := seedDemoDigest(ctx, tx, cfg.BusinessDate); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit seed transaction: %w", err)
	}
	return nil
}

func seedTenant(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	passwordHash, err := auth.HashPassword("ChangeMe!Demo-Owner-2026")
	if err != nil {
		return fmt.Errorf("hash demo owner password: %w", err)
	}
	managerPIN, err := auth.HashPIN("1357")
	if err != nil {
		return fmt.Errorf("hash manager PIN: %w", err)
	}
	cashierPIN, err := auth.HashPIN("2468")
	if err != nil {
		return fmt.Errorf("hash cashier PIN: %w", err)
	}
	peerPIN, err := auth.HashPIN("8642")
	if err != nil {
		return fmt.Errorf("hash peer PIN: %w", err)
	}

	createdAt := businessDate.Add(8 * time.Hour)
	if err := exec(ctx, tx, "upsert organization", `
		INSERT INTO organizations (id, name, gstin, created_at)
		VALUES ($1, 'Novotron Demo Foods', '29ABCDE1234F1Z5', $2)
		ON CONFLICT (id) DO UPDATE
		SET name = EXCLUDED.name,
		    gstin = EXCLUDED.gstin
	`, ids.Org, createdAt); err != nil {
		return err
	}
	if err := exec(ctx, tx, "upsert outlet", `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply, created_at)
		VALUES ($1, $2, 'Koramangala Pilot Cafe', 'Demo High Street, Bengaluru', '29ABCDE1234F1Z5', 'KA', $3)
		ON CONFLICT (id) DO UPDATE
		SET name = EXCLUDED.name,
		    address = EXCLUDED.address,
		    gstin = EXCLUDED.gstin,
		    place_of_supply = EXCLUDED.place_of_supply
	`, ids.Outlet, ids.Org, createdAt); err != nil {
		return err
	}
	if err := exec(ctx, tx, "upsert owner user", `
		INSERT INTO users (id, org_id, role, email, phone, password_hash, status, created_at)
		VALUES ($1, $2, 'OWNER', 'owner@demo.novotron.ai', '+919900000001', $3, 'ACTIVE', $4)
		ON CONFLICT (id) DO UPDATE
		SET role = EXCLUDED.role,
		    email = EXCLUDED.email,
		    phone = EXCLUDED.phone,
		    password_hash = EXCLUDED.password_hash,
		    status = EXCLUDED.status
	`, ids.OwnerUser, ids.Org, passwordHash, createdAt); err != nil {
		return err
	}
	if err := exec(ctx, tx, "upsert manager user", `
		INSERT INTO users (id, org_id, role, email, phone, password_hash, status, created_at)
		VALUES ($1, $2, 'MANAGER', 'manager@demo.novotron.ai', '+919900000002', $3, 'ACTIVE', $4)
		ON CONFLICT (id) DO UPDATE
		SET role = EXCLUDED.role,
		    email = EXCLUDED.email,
		    phone = EXCLUDED.phone,
		    password_hash = EXCLUDED.password_hash,
		    status = EXCLUDED.status
	`, ids.ManagerUser, ids.Org, passwordHash, createdAt); err != nil {
		return err
	}
	if err := exec(ctx, tx, "upsert owner outlet access", `
		INSERT INTO user_outlet_access (org_id, user_id, outlet_id, role, created_at)
		VALUES ($1, $2, $3, 'OWNER', $4)
		ON CONFLICT (org_id, user_id, outlet_id) DO UPDATE
		SET role = EXCLUDED.role
	`, ids.Org, ids.OwnerUser, ids.Outlet, createdAt); err != nil {
		return err
	}
	if err := exec(ctx, tx, "upsert manager outlet access", `
		INSERT INTO user_outlet_access (org_id, user_id, outlet_id, role, created_at)
		VALUES ($1, $2, $3, 'MANAGER', $4)
		ON CONFLICT (org_id, user_id, outlet_id) DO UPDATE
		SET role = EXCLUDED.role
	`, ids.Org, ids.ManagerUser, ids.Outlet, createdAt); err != nil {
		return err
	}

	staffRows := []staffSeedRow{
		{ID: ids.ManagerStaff, HistoryID: ids.ManagerStaffHistory, Role: "MANAGER", DisplayName: "Ravi Manager", PINHash: managerPIN},
		{ID: ids.CashierStaff, HistoryID: ids.CashierStaffHistory, Role: "CASHIER", DisplayName: "Anika Cashier", PINHash: cashierPIN},
		{ID: ids.PeerStaff, HistoryID: ids.PeerStaffHistory, Role: "CASHIER", DisplayName: "Mohan Peer", PINHash: peerPIN},
	}
	for _, row := range staffRows {
		if err := exec(ctx, tx, "upsert staff "+row.DisplayName, `
			INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, status, consent_given_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'ACTIVE', $7, $7)
			ON CONFLICT (id) DO UPDATE
			SET current_outlet_id = EXCLUDED.current_outlet_id,
			    role = EXCLUDED.role,
			    display_name = EXCLUDED.display_name,
			    pin_hash = EXCLUDED.pin_hash,
			    status = EXCLUDED.status,
			    consent_given_at = EXCLUDED.consent_given_at
		`, row.ID, ids.Org, ids.Outlet, row.Role, row.DisplayName, row.PINHash, createdAt); err != nil {
			return err
		}
		if err := exec(ctx, tx, "upsert staff history "+row.ID, `
			INSERT INTO staff_outlet_history (id, org_id, staff_id, outlet_id, from_ts)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (id) DO UPDATE
			SET staff_id = EXCLUDED.staff_id,
			    outlet_id = EXCLUDED.outlet_id,
			    from_ts = EXCLUDED.from_ts,
			    to_ts = NULL
		`, row.HistoryID, ids.Org, row.ID, ids.Outlet, createdAt); err != nil {
			return err
		}
	}

	if err := exec(ctx, tx, "upsert demo device", `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status, token_version, paired_at, last_seen_at)
		VALUES ($1, $2, $3, 'demo-ed25519-public-key', 'ACTIVE', 1, $4, $5)
		ON CONFLICT (id) DO UPDATE
		SET outlet_id = EXCLUDED.outlet_id,
		    public_key = EXCLUDED.public_key,
		    status = EXCLUDED.status,
		    token_version = EXCLUDED.token_version,
		    last_seen_at = EXCLUDED.last_seen_at
	`, ids.Device, ids.Org, ids.Outlet, createdAt, businessDate.Add(22*time.Hour)); err != nil {
		return err
	}
	return exec(ctx, tx, "upsert notification settings", `
		INSERT INTO org_notification_settings (org_id, whatsapp_enabled, whatsapp_target, whatsapp_daily_cap, whatsapp_window_cap, whatsapp_window_seconds)
		VALUES ($1, true, '+919900000001', 20, 5, 3600)
		ON CONFLICT (org_id) DO UPDATE
		SET whatsapp_enabled = EXCLUDED.whatsapp_enabled,
		    whatsapp_target = EXCLUDED.whatsapp_target,
		    whatsapp_daily_cap = EXCLUDED.whatsapp_daily_cap,
		    whatsapp_window_cap = EXCLUDED.whatsapp_window_cap,
		    whatsapp_window_seconds = EXCLUDED.whatsapp_window_seconds,
		    updated_at = now()
	`, ids.Org)
}

func seedCatalog(ctx context.Context, tx *sql.Tx) error {
	ingredients := []struct {
		ID   string
		Name string
		Unit string
	}{
		{ID: "92000000-0000-4000-8000-000000000020", Name: "Milk", Unit: "L"},
		{ID: "92000000-0000-4000-8000-000000000021", Name: "Tea Dust", Unit: "kg"},
		{ID: "92000000-0000-4000-8000-000000000022", Name: "Paneer", Unit: "kg"},
		{ID: "92000000-0000-4000-8000-000000000023", Name: "Batter", Unit: "kg"},
	}
	for _, ingredient := range ingredients {
		if err := exec(ctx, tx, "upsert ingredient "+ingredient.Name, `
			INSERT INTO ingredients (id, org_id, name, unit)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (id) DO UPDATE
			SET name = EXCLUDED.name,
			    unit = EXCLUDED.unit
		`, ingredient.ID, ids.Org, ingredient.Name, ingredient.Unit); err != nil {
			return err
		}
	}

	menuItems := []struct {
		ID       string
		Name     string
		Price    int64
		Category string
		HSN      string
	}{
		{ID: "92000000-0000-4000-8000-000000000030", Name: "Masala Chai", Price: 6000, Category: "Beverages", HSN: "996331"},
		{ID: "92000000-0000-4000-8000-000000000031", Name: "Filter Coffee", Price: 7000, Category: "Beverages", HSN: "996331"},
		{ID: "92000000-0000-4000-8000-000000000032", Name: "Paneer Dosa", Price: 18000, Category: "Food", HSN: "996331"},
		{ID: "92000000-0000-4000-8000-000000000033", Name: "Veg Sandwich", Price: 15000, Category: "Food", HSN: "996331"},
	}
	for _, item := range menuItems {
		if err := exec(ctx, tx, "upsert menu item "+item.Name, `
			INSERT INTO menu_items (id, org_id, outlet_id, name, price_minor, category, hsn_sac_code, active)
			VALUES ($1, $2, $3, $4, $5, $6, $7, true)
			ON CONFLICT (id) DO UPDATE
			SET outlet_id = EXCLUDED.outlet_id,
			    name = EXCLUDED.name,
			    price_minor = EXCLUDED.price_minor,
			    category = EXCLUDED.category,
			    hsn_sac_code = EXCLUDED.hsn_sac_code,
			    active = EXCLUDED.active
		`, item.ID, ids.Org, ids.Outlet, item.Name, item.Price, item.Category, item.HSN); err != nil {
			return err
		}
	}

	recipes := []struct {
		MenuItem   string
		Ingredient string
		Qty        string
	}{
		{MenuItem: "92000000-0000-4000-8000-000000000030", Ingredient: "92000000-0000-4000-8000-000000000020", Qty: "0.1200"},
		{MenuItem: "92000000-0000-4000-8000-000000000030", Ingredient: "92000000-0000-4000-8000-000000000021", Qty: "0.0120"},
		{MenuItem: "92000000-0000-4000-8000-000000000032", Ingredient: "92000000-0000-4000-8000-000000000022", Qty: "0.0900"},
		{MenuItem: "92000000-0000-4000-8000-000000000032", Ingredient: "92000000-0000-4000-8000-000000000023", Qty: "0.1800"},
	}
	for _, recipe := range recipes {
		if err := exec(ctx, tx, "upsert recipe "+recipe.MenuItem+"/"+recipe.Ingredient, `
			INSERT INTO recipes (org_id, menu_item_id, ingredient_id, qty_per_unit)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (org_id, menu_item_id, ingredient_id) DO UPDATE
			SET qty_per_unit = EXCLUDED.qty_per_unit
		`, ids.Org, recipe.MenuItem, recipe.Ingredient, recipe.Qty); err != nil {
			return err
		}
	}
	return nil
}

func seedDemoTradingDay(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	if err := seedShifts(ctx, tx, businessDate); err != nil {
		return err
	}
	if err := seedBills(ctx, tx, businessDate); err != nil {
		return err
	}
	if err := seedStockEvents(ctx, tx, businessDate); err != nil {
		return err
	}
	return seedBaselines(ctx, tx, businessDate)
}

func seedShifts(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	shifts := []struct {
		ID           string
		StaffID      string
		OpenedAt     time.Time
		ClosedAt     time.Time
		CountedCash  int64
		ExpectedCash int64
		Variance     int64
	}{
		{
			ID:           ids.ShiftCashier,
			StaffID:      ids.CashierStaff,
			OpenedAt:     businessDate.Add(9 * time.Hour),
			ClosedAt:     businessDate.Add(18 * time.Hour),
			CountedCash:  250000,
			ExpectedCash: 306000,
			Variance:     -56000,
		},
		{
			ID:           ids.ShiftPeer,
			StaffID:      ids.PeerStaff,
			OpenedAt:     businessDate.Add(10 * time.Hour),
			ClosedAt:     businessDate.Add(18 * time.Hour),
			CountedCash:  40000,
			ExpectedCash: 40000,
			Variance:     0,
		},
	}
	for _, shift := range shifts {
		if err := exec(ctx, tx, "upsert shift "+shift.ID, `
			INSERT INTO shift_sessions (
				id, org_id, outlet_id, staff_id, opened_at, closed_at, status,
				counted_cash_minor, expected_cash_minor, cash_variance_minor
			)
			VALUES ($1, $2, $3, $4, $5, $6, 'CLOSED', $7, $8, $9)
			ON CONFLICT (id) DO UPDATE
			SET staff_id = EXCLUDED.staff_id,
			    opened_at = EXCLUDED.opened_at,
			    closed_at = EXCLUDED.closed_at,
			    status = EXCLUDED.status,
			    counted_cash_minor = EXCLUDED.counted_cash_minor,
			    expected_cash_minor = EXCLUDED.expected_cash_minor,
			    cash_variance_minor = EXCLUDED.cash_variance_minor,
			    updated_at = now()
		`, shift.ID, ids.Org, ids.Outlet, shift.StaffID, shift.OpenedAt, shift.ClosedAt, shift.CountedCash, shift.ExpectedCash, shift.Variance); err != nil {
			return err
		}
	}
	return nil
}

func seedBills(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	bills := []billSeedRow{
		paidBill("92000000-0000-4000-8000-000000000101", "D-1001", ids.CashierStaff, ids.ShiftCashier, "Masala Chai", 45000, "CASH", businessDate.Add(10*time.Hour+10*time.Minute)),
		paidBill("92000000-0000-4000-8000-000000000102", "D-1002", ids.CashierStaff, ids.ShiftCashier, "Paneer Dosa", 62000, "CARD", businessDate.Add(10*time.Hour+40*time.Minute)),
		paidBill("92000000-0000-4000-8000-000000000103", "D-1003", ids.CashierStaff, ids.ShiftCashier, "Veg Sandwich", 88000, "UPI", businessDate.Add(11*time.Hour+15*time.Minute)),
		editedPaidBill("92000000-0000-4000-8000-000000000104", "D-1004", ids.CashierStaff, ids.ShiftCashier, "Paneer Dosa", 128000, 152000, "CASH", businessDate.Add(12*time.Hour+25*time.Minute)),
		paidBill("92000000-0000-4000-8000-000000000105", "D-1005", ids.CashierStaff, ids.ShiftCashier, "Filter Coffee", 74000, "CASH", businessDate.Add(13*time.Hour+5*time.Minute)),
		paidBill("92000000-0000-4000-8000-000000000106", "D-1006", ids.CashierStaff, ids.ShiftCashier, "Veg Sandwich", 91000, "CASH", businessDate.Add(14*time.Hour+10*time.Minute)),
		paidBill("92000000-0000-4000-8000-000000000107", "D-1007", ids.PeerStaff, ids.ShiftPeer, "Masala Chai", 56000, "CARD", businessDate.Add(14*time.Hour+45*time.Minute)),
		paidBill("92000000-0000-4000-8000-000000000108", "D-1008", ids.PeerStaff, ids.ShiftPeer, "Paneer Dosa", 116000, "UPI", businessDate.Add(15*time.Hour+35*time.Minute)),
		cancelledBill("92000000-0000-4000-8000-000000000109", "D-1009", ids.CashierStaff, ids.ShiftCashier, "Paneer Dosa", 76000, businessDate.Add(16*time.Hour)),
		cancelledBill("92000000-0000-4000-8000-000000000110", "D-1010", ids.CashierStaff, ids.ShiftCashier, "Veg Sandwich", 64000, businessDate.Add(16*time.Hour+15*time.Minute)),
		cancelledBill("92000000-0000-4000-8000-000000000111", "D-1011", ids.CashierStaff, ids.ShiftCashier, "Filter Coffee", 52000, businessDate.Add(16*time.Hour+30*time.Minute)),
	}
	billIDs := make([]string, 0, len(bills))
	for _, bill := range bills {
		billIDs = append(billIDs, bill.ID)
	}
	if err := deleteUnseededDemoBills(ctx, tx, uuidArrayLiteral(billIDs...)); err != nil {
		return err
	}
	for _, bill := range bills {
		if err := exec(ctx, tx, "upsert bill "+bill.BillNumber, `
			INSERT INTO bills (
				id, org_id, outlet_id, bill_number, staff_id, shift_session_id, status, payment_mode,
				gross_minor, discount_minor, net_minor, value_before_minor, value_after_minor,
				edited_after_payment, place_of_supply, created_at, paid_at, cancelled_at, edited_at, irn_status
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), $9, 0, $9, $10, $11, $12, 'KA', $13, $14, $15, $16, 'NA')
			ON CONFLICT (id) DO UPDATE
			SET bill_number = EXCLUDED.bill_number,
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
			    paid_at = EXCLUDED.paid_at,
			    cancelled_at = EXCLUDED.cancelled_at,
			    edited_at = EXCLUDED.edited_at
		`, bill.ID, ids.Org, ids.Outlet, bill.BillNumber, bill.StaffID, bill.ShiftID, bill.Status, bill.PaymentMode,
			bill.NetMinor, bill.ValueBefore, bill.ValueAfter, bill.EditedAfterPayment, bill.CreatedAt, bill.PaidAt, bill.CancelledAt, bill.EditedAt); err != nil {
			return err
		}
		if err := exec(ctx, tx, "upsert bill line "+bill.LineID, `
			INSERT INTO bill_lines (
				id, bill_id, org_id, menu_item_id, name, qty, rate_minor, hsn_sac_code,
				taxable_minor, cgst_rate, cgst_minor, sgst_rate, sgst_minor, igst_rate, igst_minor, line_total_minor
			)
			VALUES ($1, $2, $3, $4, $5, 1, $6, '996331', $6, 0, 0, 0, 0, 0, 0, $6)
			ON CONFLICT (id) DO UPDATE
			SET menu_item_id = EXCLUDED.menu_item_id,
			    name = EXCLUDED.name,
			    rate_minor = EXCLUDED.rate_minor,
			    taxable_minor = EXCLUDED.taxable_minor,
			    line_total_minor = EXCLUDED.line_total_minor
		`, bill.LineID, bill.ID, ids.Org, bill.MenuItemID, bill.ItemName, bill.NetMinor); err != nil {
			return err
		}
		if bill.PaymentID != "" {
			if err := exec(ctx, tx, "upsert payment "+bill.PaymentID, `
				INSERT INTO payments (id, bill_id, org_id, mode, amount_minor, ref, settled, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, true, $7)
				ON CONFLICT (id) DO UPDATE
				SET mode = EXCLUDED.mode,
				    amount_minor = EXCLUDED.amount_minor,
				    ref = EXCLUDED.ref,
				    settled = EXCLUDED.settled
			`, bill.PaymentID, bill.ID, ids.Org, bill.PaymentMode, bill.NetMinor, "demo-"+bill.BillNumber, bill.CreatedAt.Add(2*time.Minute)); err != nil {
				return err
			}
		}
	}
	return nil
}

func deleteUnseededDemoBills(ctx context.Context, tx *sql.Tx, seededBillIDs string) error {
	if err := exec(ctx, tx, "delete unseeded demo payments", `
		DELETE FROM payments
		WHERE org_id = $1
		  AND bill_id IN (
			SELECT id
			FROM bills
			WHERE org_id = $1
			  AND outlet_id = $2
			  AND NOT (id = ANY($3::uuid[]))
		  )
	`, ids.Org, ids.Outlet, seededBillIDs); err != nil {
		return err
	}
	if err := exec(ctx, tx, "delete unseeded demo bill lines", `
		DELETE FROM bill_lines
		WHERE org_id = $1
		  AND bill_id IN (
			SELECT id
			FROM bills
			WHERE org_id = $1
			  AND outlet_id = $2
			  AND NOT (id = ANY($3::uuid[]))
		  )
	`, ids.Org, ids.Outlet, seededBillIDs); err != nil {
		return err
	}
	return exec(ctx, tx, "delete unseeded demo bills", `
		DELETE FROM bills
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND NOT (id = ANY($3::uuid[]))
	`, ids.Org, ids.Outlet, seededBillIDs)
}

func seedStockEvents(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	events := []struct {
		ID           string
		IngredientID string
		Type         string
		Qty          string
		Ref          string
		CreatedAt    time.Time
	}{
		{ID: "92000000-0000-4000-8000-000000000201", IngredientID: "92000000-0000-4000-8000-000000000020", Type: "PURCHASE_IN", Qty: "45.0000", Ref: "demo morning milk purchase", CreatedAt: businessDate.Add(8 * time.Hour)},
		{ID: "92000000-0000-4000-8000-000000000202", IngredientID: "92000000-0000-4000-8000-000000000021", Type: "PURCHASE_IN", Qty: "6.0000", Ref: "demo morning tea purchase", CreatedAt: businessDate.Add(8*time.Hour + 5*time.Minute)},
		{ID: "92000000-0000-4000-8000-000000000203", IngredientID: "92000000-0000-4000-8000-000000000022", Type: "PURCHASE_IN", Qty: "9.0000", Ref: "demo morning paneer purchase", CreatedAt: businessDate.Add(8*time.Hour + 10*time.Minute)},
		{ID: "92000000-0000-4000-8000-000000000204", IngredientID: "92000000-0000-4000-8000-000000000020", Type: "RECIPE_CONSUMED", Qty: "-19.2000", Ref: "demo POS consumption", CreatedAt: businessDate.Add(18*time.Hour + 10*time.Minute)},
		{ID: "92000000-0000-4000-8000-000000000205", IngredientID: "92000000-0000-4000-8000-000000000022", Type: "STOCKTAKE", Qty: "3.0000", Ref: "demo stocktake gap", CreatedAt: businessDate.Add(21 * time.Hour)},
	}
	eventIDs := make([]string, 0, len(events))
	for _, event := range events {
		eventIDs = append(eventIDs, event.ID)
	}
	if err := exec(ctx, tx, "delete unseeded demo stock events", `
		DELETE FROM stock_events
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND NOT (id = ANY($3::uuid[]))
	`, ids.Org, ids.Outlet, uuidArrayLiteral(eventIDs...)); err != nil {
		return err
	}
	for _, event := range events {
		if err := exec(ctx, tx, "upsert stock event "+event.ID, `
			INSERT INTO stock_events (id, org_id, outlet_id, ingredient_id, type, qty, ref, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (id) DO UPDATE
			SET ingredient_id = EXCLUDED.ingredient_id,
			    type = EXCLUDED.type,
			    qty = EXCLUDED.qty,
			    ref = EXCLUDED.ref,
			    created_at = EXCLUDED.created_at
		`, event.ID, ids.Org, ids.Outlet, event.IngredientID, event.Type, event.Qty, event.Ref, event.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

func seedBaselines(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	baselines := []struct {
		ID         string
		StaffID    string
		Metric     string
		ShiftType  string
		Window     string
		Mean       string
		Stddev     string
		SampleSize int
	}{
		{ID: "92000000-0000-4000-8000-000000000301", StaffID: ids.CashierStaff, Metric: "post_payment_edit_count", ShiftType: "day", Window: "28d", Mean: "0.120000", Stddev: "0.090000", SampleSize: 28},
		{ID: "92000000-0000-4000-8000-000000000302", StaffID: ids.CashierStaff, Metric: "cancellation_count", ShiftType: "day", Window: "28d", Mean: "0.400000", Stddev: "0.250000", SampleSize: 28},
		{ID: "92000000-0000-4000-8000-000000000303", StaffID: ids.CashierStaff, Metric: "cash_share", ShiftType: "day", Window: "28d", Mean: "0.320000", Stddev: "0.080000", SampleSize: 28},
	}
	for _, baseline := range baselines {
		if err := exec(ctx, tx, "upsert baseline "+baseline.Metric, `
			INSERT INTO baselines (id, org_id, outlet_id, staff_id, metric, shift_type, "window", mean, stddev, sample_size, computed_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (id) DO UPDATE
			SET staff_id = EXCLUDED.staff_id,
			    metric = EXCLUDED.metric,
			    shift_type = EXCLUDED.shift_type,
			    "window" = EXCLUDED."window",
			    mean = EXCLUDED.mean,
			    stddev = EXCLUDED.stddev,
			    sample_size = EXCLUDED.sample_size,
			    computed_at = EXCLUDED.computed_at
		`, baseline.ID, ids.Org, ids.Outlet, baseline.StaffID, baseline.Metric, baseline.ShiftType,
			baseline.Window, baseline.Mean, baseline.Stddev, baseline.SampleSize, businessDate.Add(7*time.Hour)); err != nil {
			return err
		}
	}
	return nil
}

func seedDemoEvidence(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	eventIDs := []struct {
		EventID  string
		LocalSeq int64
	}{
		{EventID: "92000000-0000-4000-8000-000000000401", LocalSeq: 401},
		{EventID: "92000000-0000-4000-8000-000000000402", LocalSeq: 402},
		{EventID: "92000000-0000-4000-8000-000000000403", LocalSeq: 403},
	}
	for _, event := range eventIDs {
		if err := exec(ctx, tx, "upsert idempotency key "+event.EventID, `
			INSERT INTO event_idempotency_keys (device_id, local_seq, event_id, org_id)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (device_id, local_seq) DO UPDATE
			SET event_id = EXCLUDED.event_id,
			    org_id = EXCLUDED.org_id
		`, ids.Device, event.LocalSeq, event.EventID, ids.Org); err != nil {
			return err
		}
	}

	alerts, err := buildDemoAlerts(businessDate)
	if err != nil {
		return err
	}
	for _, alert := range alerts {
		if err := exec(ctx, tx, "upsert alert "+alert.RuleKey, `
			INSERT INTO alerts (
				id, org_id, outlet_id, rule_key, severity, staff_id, shift_session_id,
				summary_text, evidence, status, created_at, reviewed_at, reviewed_by, visibility, review_note
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12, $13, 'normal', $14)
			ON CONFLICT (id) DO UPDATE
			SET rule_key = EXCLUDED.rule_key,
			    severity = EXCLUDED.severity,
			    staff_id = EXCLUDED.staff_id,
			    shift_session_id = EXCLUDED.shift_session_id,
			    summary_text = EXCLUDED.summary_text,
			    evidence = EXCLUDED.evidence,
			    status = EXCLUDED.status,
			    created_at = EXCLUDED.created_at,
			    reviewed_at = EXCLUDED.reviewed_at,
			    reviewed_by = EXCLUDED.reviewed_by,
			    visibility = EXCLUDED.visibility,
			    review_note = EXCLUDED.review_note
		`, alert.ID, ids.Org, ids.Outlet, alert.RuleKey, alert.Severity, alert.StaffID, alert.ShiftID,
			alert.Summary, alert.Evidence, alert.Status, alert.CreatedAt, alert.ReviewedAt, alert.ReviewedBy, alert.ReviewNote); err != nil {
			return err
		}
		if alert.EventID != "" {
			if err := exec(ctx, tx, "upsert alert evidence "+alert.ID, `
				INSERT INTO alert_evidence_events (alert_id, org_id, event_id, created_at)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (alert_id, event_id) DO NOTHING
			`, alert.ID, ids.Org, alert.EventID, alert.CreatedAt); err != nil {
				return err
			}
		}
	}

	return seedDemoTask(ctx, tx, businessDate)
}

func seedDemoTask(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	return exec(ctx, tx, "upsert manager task", `
		INSERT INTO tasks (
			id, org_id, outlet_id, alert_id, assignee_staff_id, title, detail,
			status, due_at, created_at, completed_at,
			attachment_object_key, attachment_filename, attachment_content_type
		)
		VALUES (
			$1, $2, $3, $4, $5,
			'Verify paneer stock count',
			'Manager confirmed stocktake mismatch and attached the closing shelf photo.',
			'DONE', $6, $7, $8,
			'demo/evidence/paneer-stock-count.jpg', 'paneer-stock-count.jpg', 'image/jpeg'
		)
		ON CONFLICT (id) DO UPDATE
		SET alert_id = EXCLUDED.alert_id,
		    assignee_staff_id = EXCLUDED.assignee_staff_id,
		    title = EXCLUDED.title,
		    detail = EXCLUDED.detail,
		    status = EXCLUDED.status,
		    due_at = EXCLUDED.due_at,
		    completed_at = EXCLUDED.completed_at,
		    attachment_object_key = EXCLUDED.attachment_object_key,
		    attachment_filename = EXCLUDED.attachment_filename,
		    attachment_content_type = EXCLUDED.attachment_content_type
	`, "92000000-0000-4000-8000-000000000501", ids.Org, ids.Outlet,
		"92000000-0000-4000-8000-000000000503", ids.ManagerStaff,
		businessDate.Add(22*time.Hour), businessDate.Add(18*time.Hour), businessDate.Add(20*time.Hour))
}

func seedDemoDigest(ctx context.Context, tx *sql.Tx, businessDate time.Time) error {
	digestBody, err := marshalJSON(map[string]any{
		"outlet_name":          "Koramangala Pilot Cafe",
		"business_date":        businessDate.Format(dateLayout),
		"net_sales":            660000,
		"bills_count":          8,
		"payment_mix":          map[string]int64{"CARD": 118000, "CASH": 338000, "UPI": 204000},
		"discount_value":       24000,
		"cancellation_value":   192000,
		"post_payment_edits":   1,
		"total_value_at_risk":  272000,
		"manager_tasks_closed": 1,
		"alerts": []map[string]any{
			{
				"alert_id":      "92000000-0000-4000-8000-000000000501",
				"title":         "Post-payment edit",
				"severity":      "HIGH",
				"value_at_risk": 24000,
				"short_reason":  "Paid bill D-1004 was reduced by INR 240.00 after payment.",
				"deep_link":     "/alerts/92000000-0000-4000-8000-000000000501",
			},
			{
				"alert_id":      "92000000-0000-4000-8000-000000000502",
				"title":         "Cancellation spike",
				"severity":      "HIGH",
				"value_at_risk": 192000,
				"short_reason":  "Three late-shift cancellations exceeded the normal day baseline.",
				"deep_link":     "/alerts/92000000-0000-4000-8000-000000000502",
			},
			{
				"alert_id":      "92000000-0000-4000-8000-000000000503",
				"title":         "Stock gap",
				"severity":      "MEDIUM",
				"value_at_risk": 56000,
				"short_reason":  "Paneer closing stock was 3.0 kg below expected recipe consumption.",
				"deep_link":     "/alerts/92000000-0000-4000-8000-000000000503",
			},
		},
	})
	if err != nil {
		return err
	}
	if err := exec(ctx, tx, "upsert daily digest", `
		INSERT INTO daily_digests (id, org_id, outlet_id, business_date, digest)
		VALUES ($1, $2, $3, $4, $5::jsonb)
		ON CONFLICT (org_id, outlet_id, business_date) DO UPDATE
		SET digest = EXCLUDED.digest,
		    updated_at = now()
	`, ids.Digest, ids.Org, ids.Outlet, businessDate.Format(dateLayout), digestBody); err != nil {
		return err
	}

	deliveryPayload, err := marshalJSON(map[string]any{
		"digest_id":     ids.Digest,
		"outlet_id":     ids.Outlet,
		"business_date": businessDate.Format(dateLayout),
		"demo_seed":     true,
	})
	if err != nil {
		return err
	}
	return exec(ctx, tx, "upsert digest notification", `
		INSERT INTO notification_deliveries (
			id, org_id, channel, kind, target, subject, body, payload,
			status, attempts, sent_at, source_digest_id
		)
		VALUES (
			$1, $2, 'EMAIL', 'DIGEST', 'owner@demo.novotron.ai',
			'Novotron daily digest: Koramangala Pilot Cafe ' || $3,
			'Demo digest seeded with post-payment edit, cancellation spike, stock gap, and completed manager task.',
			$4::jsonb, 'SENT', 1, $5, $6
		)
		ON CONFLICT (org_id, channel, source_digest_id)
		WHERE source_digest_id IS NOT NULL
		DO UPDATE
		SET subject = EXCLUDED.subject,
		    body = EXCLUDED.body,
		    payload = EXCLUDED.payload,
		    status = EXCLUDED.status,
		    attempts = EXCLUDED.attempts,
		    sent_at = EXCLUDED.sent_at,
		    updated_at = now()
	`, "92000000-0000-4000-8000-000000000601", ids.Org,
		businessDate.Format(dateLayout), deliveryPayload, businessDate.Add(22*time.Hour), ids.Digest)
}

type demoAlert struct {
	ID         string
	RuleKey    string
	Severity   string
	StaffID    string
	ShiftID    string
	Summary    string
	Evidence   string
	Status     string
	CreatedAt  time.Time
	ReviewedAt *time.Time
	ReviewedBy *string
	ReviewNote *string
	EventID    string
}

func buildDemoAlerts(businessDate time.Time) ([]demoAlert, error) {
	reviewedAt := businessDate.Add(18*time.Hour + 35*time.Minute)
	reviewedBy := ids.OwnerUser
	reviewNote := "Owner marked useful and assigned stock verification to the manager."

	postPaymentEvidence, err := marshalJSON(map[string]any{
		"bill_id":               "92000000-0000-4000-8000-000000000104",
		"bill_number":           "D-1004",
		"staff_id":              ids.CashierStaff,
		"value_before_minor":    152000,
		"value_after_minor":     128000,
		"value_at_risk_minor":   24000,
		"post_payment_edits":    1,
		"baseline_mean":         0.12,
		"baseline_stddev":       0.09,
		"short_reason":          "Paid bill D-1004 was reduced by INR 240.00 after payment.",
		"linked_event_id":       "92000000-0000-4000-8000-000000000401",
		"manager_followup_task": "92000000-0000-4000-8000-000000000501",
	})
	if err != nil {
		return nil, err
	}
	cancellationEvidence, err := marshalJSON(map[string]any{
		"staff_id":            ids.CashierStaff,
		"cancellation_count":  3,
		"cancellation_value":  192000,
		"value_at_risk_minor": 192000,
		"baseline_mean":       0.40,
		"baseline_stddev":     0.25,
		"absolute_floor":      3,
		"short_reason":        "Three late-shift cancellations exceeded the normal day baseline.",
		"linked_event_id":     "92000000-0000-4000-8000-000000000402",
		"cancelled_bill_nums": []string{"D-1009", "D-1010", "D-1011"},
	})
	if err != nil {
		return nil, err
	}
	stockEvidence, err := marshalJSON(map[string]any{
		"ingredient":           "Paneer",
		"expected_closing_qty": 6.0,
		"actual_closing_qty":   3.0,
		"variance_qty":         -3.0,
		"value_at_risk_minor":  56000,
		"short_reason":         "Paneer closing stock was 3.0 kg below expected recipe consumption.",
		"linked_event_id":      "92000000-0000-4000-8000-000000000403",
		"task_id":              "92000000-0000-4000-8000-000000000501",
	})
	if err != nil {
		return nil, err
	}

	return []demoAlert{
		{
			ID:        "92000000-0000-4000-8000-000000000501",
			RuleKey:   "post_payment_edit",
			Severity:  "HIGH",
			StaffID:   ids.CashierStaff,
			ShiftID:   ids.ShiftCashier,
			Summary:   "Paid bill D-1004 was reduced by INR 240.00 after payment.",
			Evidence:  postPaymentEvidence,
			Status:    "NEEDS_FOLLOWUP",
			CreatedAt: businessDate.Add(12*time.Hour + 40*time.Minute),
			EventID:   "92000000-0000-4000-8000-000000000401",
		},
		{
			ID:        "92000000-0000-4000-8000-000000000502",
			RuleKey:   "cancellation_spike",
			Severity:  "HIGH",
			StaffID:   ids.CashierStaff,
			ShiftID:   ids.ShiftCashier,
			Summary:   "Three late-shift cancellations exceeded the normal day baseline.",
			Evidence:  cancellationEvidence,
			Status:    "NEW",
			CreatedAt: businessDate.Add(16*time.Hour + 45*time.Minute),
			EventID:   "92000000-0000-4000-8000-000000000402",
		},
		{
			ID:         "92000000-0000-4000-8000-000000000503",
			RuleKey:    "stock_gap",
			Severity:   "MEDIUM",
			StaffID:    ids.ManagerStaff,
			ShiftID:    ids.ShiftCashier,
			Summary:    "Paneer closing stock was 3.0 kg below expected recipe consumption.",
			Evidence:   stockEvidence,
			Status:     "USEFUL",
			CreatedAt:  businessDate.Add(18*time.Hour + 20*time.Minute),
			ReviewedAt: &reviewedAt,
			ReviewedBy: &reviewedBy,
			ReviewNote: &reviewNote,
			EventID:    "92000000-0000-4000-8000-000000000403",
		},
	}, nil
}

func paidBill(id, number, staffID, shiftID, itemName string, netMinor int64, paymentMode string, createdAt time.Time) billSeedRow {
	paidAt := createdAt.Add(2 * time.Minute)
	return billSeed(id, number, staffID, shiftID, itemName, "PAID", paymentMode, netMinor, netMinor, netMinor, false, createdAt, &paidAt, nil, nil)
}

func editedPaidBill(id, number, staffID, shiftID, itemName string, netMinor, valueBefore int64, paymentMode string, createdAt time.Time) billSeedRow {
	paidAt := createdAt.Add(2 * time.Minute)
	editedAt := createdAt.Add(10 * time.Minute)
	return billSeed(id, number, staffID, shiftID, itemName, "PAID", paymentMode, netMinor, valueBefore, netMinor, true, createdAt, &paidAt, nil, &editedAt)
}

func cancelledBill(id, number, staffID, shiftID, itemName string, netMinor int64, createdAt time.Time) billSeedRow {
	cancelledAt := createdAt.Add(5 * time.Minute)
	return billSeed(id, number, staffID, shiftID, itemName, "CANCELLED", "", netMinor, netMinor, 0, false, createdAt, nil, &cancelledAt, nil)
}

func billSeed(id, number, staffID, shiftID, itemName, status, paymentMode string, netMinor, valueBefore, valueAfter int64, edited bool, createdAt time.Time, paidAt, cancelledAt, editedAt *time.Time) billSeedRow {
	lineID := strings.Replace(id, "0000000001", "0000000007", 1)
	paymentID := ""
	if paymentMode != "" {
		paymentID = strings.Replace(id, "0000000001", "0000000008", 1)
	}
	return billSeedRow{
		ID:                 id,
		LineID:             lineID,
		PaymentID:          paymentID,
		BillNumber:         number,
		StaffID:            staffID,
		ShiftID:            shiftID,
		MenuItemID:         menuItemID(itemName),
		ItemName:           itemName,
		Status:             status,
		PaymentMode:        paymentMode,
		NetMinor:           netMinor,
		ValueBefore:        valueBefore,
		ValueAfter:         valueAfter,
		EditedAfterPayment: edited,
		CreatedAt:          createdAt,
		PaidAt:             paidAt,
		CancelledAt:        cancelledAt,
		EditedAt:           editedAt,
	}
}

func menuItemID(name string) string {
	switch name {
	case "Masala Chai":
		return "92000000-0000-4000-8000-000000000030"
	case "Filter Coffee":
		return "92000000-0000-4000-8000-000000000031"
	case "Paneer Dosa":
		return "92000000-0000-4000-8000-000000000032"
	default:
		return "92000000-0000-4000-8000-000000000033"
	}
}

func uuidArrayLiteral(values ...string) string {
	return "{" + strings.Join(values, ",") + "}"
}

func marshalJSON(value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("marshal seed json: %w", err)
	}
	return string(body), nil
}

func exec(ctx context.Context, tx *sql.Tx, label string, query string, args ...any) error {
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	return nil
}

func printUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, "usage: seed-demo [-database-url DATABASE_URL] [-business-date YYYY-MM-DD]")
}
