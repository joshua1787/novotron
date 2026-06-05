package digest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

func TestDigestEndpointMatchesLegacyStructureAndSnapshots(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
	if !digestSchemaReady(t, ctx, adminConn) {
		t.Skip("digest schema is not migrated")
	}

	fixture := seedDigestFixture(t, ctx, adminConn)
	defer cleanupDigestFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	tokenService := newDigestTokenService(t)
	router := digestTestRouter(appDB, tokenService)
	ownerToken := issueDigestToken(t, tokenService, fixture.OrgID, auth.RoleOwner)

	rec := getDigest(t, router, ownerToken, "/v1/digest?date=2026-06-05", http.StatusOK)
	var response DigestResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode digest response: %v", err)
	}

	if response.OutletName != "Digest Outlet" {
		t.Fatalf("outlet_name = %q, want Digest Outlet", response.OutletName)
	}
	if response.BusinessDate != "2026-06-05" {
		t.Fatalf("business_date = %q, want 2026-06-05", response.BusinessDate)
	}
	if response.NetSales != 9360 || response.BillsCount != 10 {
		t.Fatalf("sales = %d bills = %d, want 9360 and 10", response.NetSales, response.BillsCount)
	}
	assertPaymentMix(t, response.PaymentMix, map[string]int64{
		"card":  1600,
		"cash":  2810,
		"other": 1000,
		"upi":   3950,
	})
	if response.DiscountValue != 1190 {
		t.Fatalf("discount_value = %d, want 1190", response.DiscountValue)
	}
	if response.CancellationValue != 2900 {
		t.Fatalf("cancellation_value = %d, want 2900", response.CancellationValue)
	}
	if response.PostPaymentEdits != 1 {
		t.Fatalf("post_payment_edits = %d, want 1", response.PostPaymentEdits)
	}
	if response.TotalValueAtRisk != 1690 {
		t.Fatalf("total_value_at_risk = %d, want 1690", response.TotalValueAtRisk)
	}
	if len(response.Alerts) != 2 {
		t.Fatalf("alerts = %d, want 2", len(response.Alerts))
	}
	if response.Alerts[0].Title != "Large post-pay edit" || response.Alerts[0].ValueAtRisk != 1234 {
		t.Fatalf("first alert = %+v, want titled high-risk alert", response.Alerts[0])
	}
	if !strings.HasPrefix(response.Alerts[0].DeepLink, "/alerts/") {
		t.Fatalf("deep_link = %q, want /alerts/<id>", response.Alerts[0].DeepLink)
	}

	managerToken := issueDigestToken(t, tokenService, fixture.OrgID, auth.RoleManager)
	getDigest(t, router, managerToken, "/v1/digest?date=2026-06-05", http.StatusForbidden)

	service := NewService(appDB)
	payload, err := json.Marshal(SnapshotPayload{
		OrgID:    fixture.OrgID,
		OutletID: fixture.OutletID,
		Date:     "2026-06-05",
	})
	if err != nil {
		t.Fatalf("marshal snapshot payload: %v", err)
	}
	if err := service.HandleSnapshotJob(ctx, payload); err != nil {
		t.Fatalf("HandleSnapshotJob: %v", err)
	}
	snapshot := loadDigestSnapshot(t, ctx, adminConn, fixture.OrgID, fixture.OutletID, "2026-06-05")
	if snapshot.NetSales != 9360 || snapshot.TotalValueAtRisk != 1690 {
		t.Fatalf("snapshot = %+v, want digest totals", snapshot)
	}
}

func TestNormalizeBuildRequestValidatesDateAndOutlet(t *testing.T) {
	if _, err := normalizeBuildRequest(BuildRequest{Date: "2026-06-05", OutletID: randomDigestTestUUID(t)}); err != nil {
		t.Fatalf("normalize valid request: %v", err)
	}
	if _, err := normalizeBuildRequest(BuildRequest{}); err == nil {
		t.Fatal("missing date accepted")
	}
	if _, err := normalizeBuildRequest(BuildRequest{Date: "06-05-2026"}); err == nil {
		t.Fatal("invalid date accepted")
	}
	if _, err := normalizeBuildRequest(BuildRequest{Date: "2026-06-05", OutletID: "bad"}); err == nil {
		t.Fatal("invalid outlet accepted")
	}
}

func TestDigestAlertValueAtRiskExtractsLegacyFields(t *testing.T) {
	tests := []struct {
		name     string
		evidence json.RawMessage
		want     int64
	}{
		{name: "minor", evidence: json.RawMessage(`{"value_at_risk_minor":123450}`), want: 1235},
		{name: "estimated_minor", evidence: json.RawMessage(`{"estimated_value_at_risk_minor":123400}`), want: 1234},
		{name: "rupees", evidence: json.RawMessage(`{"value_at_risk":77.6}`), want: 78},
		{name: "legacy_estimated", evidence: json.RawMessage(`{"estimated_value_at_risk":42}`), want: 42},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := digestAlertValueAtRisk(tt.evidence); got != tt.want {
				t.Fatalf("digestAlertValueAtRisk() = %d, want %d", got, tt.want)
			}
		})
	}
}

type digestFixture struct {
	OrgID    string
	OutletID string
	StaffID  string
}

func digestTestRouter(database *db.DB, tokenService *auth.TokenService) http.Handler {
	router := chi.NewRouter()
	service := NewService(database)
	router.Group(func(r chi.Router) {
		r.Use(auth.AuthMiddleware(tokenService))
		r.Use(auth.RequireOwner)
		r.Get("/v1/digest", service.HandleGetDigest)
	})

	return router
}

func getDigest(t *testing.T, handler http.Handler, token string, path string, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s status = %d, want %d; body=%s", path, rec.Code, wantStatus, rec.Body.String())
	}

	return rec
}

func digestSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.daily_digests') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check digest schema state: %v", err)
	}

	return migrated
}

func seedDigestFixture(t *testing.T, ctx context.Context, conn *sql.DB) digestFixture {
	t.Helper()

	fixture := digestFixture{
		OrgID:    randomDigestTestUUID(t),
		OutletID: randomDigestTestUUID(t),
		StaffID:  randomDigestTestUUID(t),
	}

	execDigestSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Digest Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execDigestSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Digest Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execDigestSQL(t, ctx, conn, `
		INSERT INTO staff (
			id,
			org_id,
			current_outlet_id,
			role,
			display_name,
			pin_hash,
			status,
			consent_given_at
		)
		VALUES ($1, $2, $3, 'CASHIER', 'Digest Cashier', 'hashed-pin', 'ACTIVE', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)

	createdAt := "2026-06-05 12:00:00+00"
	paidBills := []struct {
		number   string
		mode     string
		net      int64
		discount int64
		edited   bool
	}{
		{number: "D-001", mode: "upi", net: 195000, discount: 10000, edited: true},
		{number: "D-002", mode: "upi", net: 200000, discount: 10000},
		{number: "D-003", mode: "cash", net: 141000, discount: 9000},
		{number: "D-004", mode: "cash", net: 140000, discount: 10000},
		{number: "D-005", mode: "card", net: 80000, discount: 20000},
		{number: "D-006", mode: "card", net: 80000, discount: 20000},
		{number: "D-007", mode: "", net: 40000, discount: 10000},
		{number: "D-008", mode: "", net: 30000, discount: 10000},
		{number: "D-009", mode: "", net: 20000, discount: 10000},
		{number: "D-010", mode: "", net: 10000, discount: 10000},
	}
	for _, bill := range paidBills {
		execDigestSQL(t, ctx, conn, `
			INSERT INTO bills (
				org_id,
				outlet_id,
				bill_number,
				staff_id,
				status,
				payment_mode,
				gross_minor,
				discount_minor,
				net_minor,
				value_before_minor,
				value_after_minor,
				edited_after_payment,
				place_of_supply,
				created_at,
				paid_at
			)
			VALUES ($1, $2, $3, $4, 'PAID', NULLIF($5, ''), $6, $7, $8, $8, $8, $9, 'KA', $10, $10)
		`, fixture.OrgID, fixture.OutletID, bill.number, fixture.StaffID, bill.mode, bill.net+bill.discount, bill.discount, bill.net, bill.edited, createdAt)
	}
	execDigestSQL(t, ctx, conn, `
		INSERT INTO bills (
			org_id,
			outlet_id,
			bill_number,
			staff_id,
			status,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			place_of_supply,
			created_at,
			cancelled_at
		)
		VALUES ($1, $2, 'D-CANCEL', $3, 'CANCELLED', 290000, 0, 290000, 290000, 0, 'KA', $4, $4)
	`, fixture.OrgID, fixture.OutletID, fixture.StaffID, createdAt)

	execDigestSQL(t, ctx, conn, `
		INSERT INTO alerts (
			org_id,
			outlet_id,
			rule_key,
			severity,
			staff_id,
			summary_text,
			evidence,
			created_at
		)
		VALUES
			($1, $2, 'post_payment_edit', 'high', $3, 'Bill changed after payment.', '{"title":"Large post-pay edit","value_at_risk_minor":123400}'::jsonb, '2026-06-05 13:00:00+00'),
			($1, $2, 'vendor_price_drift', 'medium', $3, 'Ingredient price moved above average.', '{"estimated_value_at_risk":456}'::jsonb, '2026-06-05 14:00:00+00')
	`, fixture.OrgID, fixture.OutletID, fixture.StaffID)

	return fixture
}

func loadDigestSnapshot(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, outletID string, date string) DigestResponse {
	t.Helper()

	var body []byte
	if err := conn.QueryRowContext(ctx, `
		SELECT digest
		FROM daily_digests
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND business_date = $3::date
	`, orgID, outletID, date).Scan(&body); err != nil {
		t.Fatalf("load digest snapshot: %v", err)
	}

	var response DigestResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode digest snapshot: %v", err)
	}

	return response
}

func cleanupDigestFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM daily_digests WHERE org_id = $1`,
		`DELETE FROM alerts WHERE org_id = $1`,
		`DELETE FROM bills WHERE org_id = $1`,
		`DELETE FROM staff WHERE org_id = $1`,
		`DELETE FROM outlets WHERE org_id = $1`,
		`DELETE FROM organizations WHERE id = $1`,
	} {
		if _, err := conn.ExecContext(ctx, query, orgID); err != nil {
			t.Fatalf("cleanup digest fixture: %v", err)
		}
	}
}

func execDigestSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec digest SQL: %v", err)
	}
}

func assertPaymentMix(t *testing.T, got map[string]int64, want map[string]int64) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("payment_mix = %+v, want %+v", got, want)
	}
	for key, wantValue := range want {
		if got[key] != wantValue {
			t.Fatalf("payment_mix[%s] = %d, want %d; all=%+v", key, got[key], wantValue, got)
		}
	}
}

func newDigestTokenService(t *testing.T) *auth.TokenService {
	t.Helper()

	service, err := auth.NewTokenService(strings.Repeat("b", 32))
	if err != nil {
		t.Fatalf("NewTokenService: %v", err)
	}

	return service
}

func issueDigestToken(t *testing.T, service *auth.TokenService, orgID string, role string) string {
	t.Helper()

	token, err := service.IssueAccessToken(auth.Principal{
		UserID: randomDigestTestUUID(t),
		OrgID:  orgID,
		Role:   role,
	})
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	return token
}

func randomDigestTestUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
