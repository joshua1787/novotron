package purchasing

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	"novotron/backend/internal/storage"
)

const (
	purchasingOrgID        = "19000000-0000-0000-0000-000000000001"
	purchasingOutletID     = "29000000-0000-0000-0000-000000000001"
	purchasingOwnerID      = "39000000-0000-0000-0000-000000000001"
	purchasingIngredientID = "89000000-0000-0000-0000-000000000001"
)

func TestPurchaseRecordsInvoicePriceHistoryAndStockReceipt(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	adminConn, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if err := adminConn.PingContext(ctx); err != nil {
		t.Skipf("admin database unavailable: %v", err)
	}
	if !purchasingSchemaReady(t, ctx, adminConn) {
		t.Skip("purchasing schema is not migrated")
	}

	cleanupPurchasingFixture(t, ctx, adminConn)
	defer cleanupPurchasingFixture(t, ctx, adminConn)
	seedPurchasingFixture(t, ctx, adminConn)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	now := time.Date(2026, 6, 6, 10, 30, 0, 0, time.UTC)
	service := NewService(database, fakePresigner{})
	service.now = func() time.Time { return now }
	principal := auth.Principal{
		UserID: purchasingOwnerID,
		OrgID:  purchasingOrgID,
		Role:   auth.RoleOwner,
	}

	vendor, err := service.CreateVendor(ctx, principal, CreateVendorRequest{
		Name:  "Fresh Tomato Co",
		GSTIN: "29ABCDE1234F1Z5",
		Phone: "+919999999999",
	})
	if err != nil {
		t.Fatalf("CreateVendor: %v", err)
	}
	if vendor.ID == "" || vendor.Name != "Fresh Tomato Co" {
		t.Fatalf("vendor = %+v, want created vendor", vendor)
	}

	response, err := service.CreatePurchase(ctx, principal, CreatePurchaseRequest{
		OutletID:      purchasingOutletID,
		VendorID:      vendor.ID,
		InvoiceNumber: "INV-42",
		Invoice: &InvoiceUploadRequest{
			Filename:    "Invoice 42.png",
			ContentType: "image/png",
		},
		Lines: []PurchaseLineRequest{{
			IngredientID:   purchasingIngredientID,
			Qty:            "12.5000",
			UnitPriceMinor: 4000,
		}},
	})
	if err != nil {
		t.Fatalf("CreatePurchase: %v", err)
	}
	if response.Upload == nil || response.Upload.Headers["Content-Type"] != "image/png" {
		t.Fatalf("upload = %+v, want image/png presign", response.Upload)
	}
	if !strings.Contains(response.Upload.URL, "/invoice/Invoice_42.png") {
		t.Fatalf("upload URL = %q, want sanitized invoice object key", response.Upload.URL)
	}
	purchase := response.Purchase
	if purchase.ID == "" || purchase.TotalMinor != 50000 || len(purchase.Lines) != 1 {
		t.Fatalf("purchase = %+v, want one line total 50000", purchase)
	}
	if purchase.InvoiceObjectKey == nil || !strings.Contains(*purchase.InvoiceObjectKey, "Invoice_42.png") {
		t.Fatalf("invoice object key = %v, want stored key", purchase.InvoiceObjectKey)
	}

	history, err := service.ListVendorPrices(ctx, principal, PriceHistoryRequest{
		OutletID:     purchasingOutletID,
		VendorID:     vendor.ID,
		IngredientID: purchasingIngredientID,
		Limit:        10,
	})
	if err != nil {
		t.Fatalf("ListVendorPrices: %v", err)
	}
	if len(history.Prices) != 1 {
		t.Fatalf("price history len = %d, want 1", len(history.Prices))
	}
	if history.Prices[0].PurchaseID != purchase.ID || history.Prices[0].UnitPriceMinor != 4000 {
		t.Fatalf("price point = %+v, want purchase price", history.Prices[0])
	}

	assertPurchaseStockReceipt(t, ctx, adminConn, purchase.ID)
}

type fakePresigner struct{}

func (fakePresigner) PresignPutObject(_ context.Context, objectKey string, contentType string, expires time.Duration) (storage.PresignedPutObject, error) {
	return storage.PresignedPutObject{
		URL:       (&url.URL{Scheme: "https", Host: "objects.test", Path: "/" + objectKey}).String(),
		ExpiresAt: time.Now().Add(expires),
		Headers: map[string]string{
			"Content-Type": contentType,
		},
	}, nil
}

func purchasingSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var ready bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.vendor_price_history') IS NOT NULL
			AND to_regclass('public.stock_events') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&ready); err != nil {
		t.Fatalf("check purchasing schema: %v", err)
	}
	return ready
}

func seedPurchasingFixture(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execPurchasingSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name)
		VALUES ($1::uuid, 'Purchasing Test Org')
	`, purchasingOrgID)
	execPurchasingSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1::uuid, $2::uuid, 'Central Outlet', 'MG Road', '29ABCDE1234F1Z5', 'KA')
	`, purchasingOutletID, purchasingOrgID)
	execPurchasingSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash)
		VALUES ($1::uuid, $2::uuid, 'OWNER', 'owner-purchasing@example.test', 'hash')
	`, purchasingOwnerID, purchasingOrgID)
	execPurchasingSQL(t, ctx, conn, `
		INSERT INTO ingredients (id, org_id, name, unit)
		VALUES ($1::uuid, $2::uuid, 'Tomato', 'kg')
	`, purchasingIngredientID, purchasingOrgID)
}

func cleanupPurchasingFixture(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	tables := []string{
		"stock_events",
		"vendor_price_history",
		"purchase_lines",
		"purchases",
		"vendors",
		"ingredients",
		"users",
		"outlets",
	}
	for _, table := range tables {
		execPurchasingSQL(t, ctx, conn, "DELETE FROM "+table+" WHERE org_id = $1::uuid", purchasingOrgID)
	}
	execPurchasingSQL(t, ctx, conn, "DELETE FROM organizations WHERE id = $1::uuid", purchasingOrgID)
}

func assertPurchaseStockReceipt(t *testing.T, ctx context.Context, conn *sql.DB, purchaseID string) {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM stock_events
		WHERE org_id = $1::uuid
		  AND outlet_id = $2::uuid
		  AND ingredient_id = $3::uuid
		  AND type = 'PURCHASE_IN'
		  AND ref = $4
	`, purchasingOrgID, purchasingOutletID, purchasingIngredientID, "purchase:"+purchaseID).Scan(&count); err != nil {
		t.Fatalf("count stock receipts: %v", err)
	}
	if count != 1 {
		t.Fatalf("stock receipt count = %d, want 1", count)
	}
}

func execPurchasingSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec purchasing fixture SQL: %v", err)
	}
}
