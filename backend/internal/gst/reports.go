package gst

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	"novotron/backend/internal/storage"
)

const (
	reportTypeGSTR1  = "GSTR1"
	reportTypeGSTR3B = "GSTR3B"

	gstReportJSONContentType = "application/json"
	gstReportCSVContentType  = "text/csv"
)

var (
	// ErrReportInvalid means a GST report request is malformed.
	ErrReportInvalid = errors.New("invalid gst report request")
	// ErrReportNotFound means the requested outlet is absent or hidden by tenant RLS.
	ErrReportNotFound = errors.New("gst report scope not found")
)

// ReportService generates period GST returns and writes export artifacts.
type ReportService struct {
	database *db.DB
	writer   storage.ObjectWriter
	now      func() time.Time
}

// NewReportService creates a GST report service backed by app DB and object storage.
func NewReportService(database *db.DB, writer storage.ObjectWriter) *ReportService {
	return &ReportService{
		database: database,
		writer:   writer,
		now:      time.Now,
	}
}

func (s *ReportService) currentTime() time.Time {
	if s == nil || s.now == nil {
		return time.Now()
	}

	return s.now()
}

// ReportRequest selects one outlet and calendar month.
type ReportRequest struct {
	OutletID string `json:"outlet_id"`
	Month    string `json:"month"`
}

// ReportExportResponse describes a completed pair of GSTR exports.
type ReportExportResponse struct {
	OrgID       string         `json:"org_id"`
	OutletID    string         `json:"outlet_id"`
	PeriodMonth string         `json:"period_month"`
	GeneratedAt time.Time      `json:"generated_at"`
	Totals      ReportTotals   `json:"totals"`
	Reports     []ReportObject `json:"reports"`
	ReconcileOK bool           `json:"reconcile_ok"`
}

// ReportObject points to one report's JSON and CSV artifacts.
type ReportObject struct {
	ID         string               `json:"id"`
	ReportType string               `json:"report_type"`
	JSON       storage.StoredObject `json:"json"`
	CSV        storage.StoredObject `json:"csv"`
	StoredAt   time.Time            `json:"stored_at"`
}

// ReportTotals is the tax and bill-control summary for a return period.
type ReportTotals struct {
	BillCount             int   `json:"bill_count"`
	TaxableMinor          int64 `json:"taxable_minor"`
	CGSTMinor             int64 `json:"cgst_minor"`
	SGSTMinor             int64 `json:"sgst_minor"`
	IGSTMinor             int64 `json:"igst_minor"`
	TaxMinor              int64 `json:"tax_minor"`
	GrossMinor            int64 `json:"gross_minor"`
	DiscountMinor         int64 `json:"discount_minor"`
	NetMinor              int64 `json:"net_minor"`
	LineTotalMinor        int64 `json:"line_total_minor"`
	GrossLineDeltaMinor   int64 `json:"gross_line_delta_minor"`
	NetDiscountDeltaMinor int64 `json:"net_discount_delta_minor"`
}

// Generate creates GSTR-1 and GSTR-3B JSON/CSV exports for one outlet-month.
func (s *ReportService) Generate(ctx context.Context, principal auth.Principal, request ReportRequest) (ReportExportResponse, error) {
	if s == nil || s.database == nil {
		return ReportExportResponse{}, fmt.Errorf("gst report service is not configured")
	}
	if s.writer == nil {
		return ReportExportResponse{}, fmt.Errorf("gst report object writer is not configured")
	}
	orgID := strings.TrimSpace(principal.OrgID)
	outletID := strings.TrimSpace(request.OutletID)
	if orgID == "" {
		return ReportExportResponse{}, fmt.Errorf("%w: org_id", ErrReportInvalid)
	}
	if outletID == "" {
		return ReportExportResponse{}, fmt.Errorf("%w: outlet_id", ErrReportInvalid)
	}
	periodStart, periodEnd, periodLabel, err := parseReportMonth(request.Month)
	if err != nil {
		return ReportExportResponse{}, err
	}

	generatedAt := s.currentTime()
	var invoices []reportInvoice
	err = s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		if err := ensureReportOutlet(txCtx, tx, outletID); err != nil {
			return err
		}
		loaded, err := queryReportInvoices(txCtx, tx, outletID, periodStart, periodEnd)
		if err != nil {
			return err
		}
		invoices = loaded
		return nil
	})
	if err != nil {
		return ReportExportResponse{}, err
	}

	totals := totalReportInvoices(invoices)
	gstr1 := gstr1Export{
		ReportType:  reportTypeGSTR1,
		OrgID:       orgID,
		OutletID:    outletID,
		PeriodMonth: periodLabel,
		GeneratedAt: generatedAt,
		Totals:      totals,
		Invoices:    invoices,
		ReconcileOK: totals.reconcileOK(),
	}
	gstr3b := gstr3bExport{
		ReportType:             reportTypeGSTR3B,
		OrgID:                  orgID,
		OutletID:               outletID,
		PeriodMonth:            periodLabel,
		GeneratedAt:            generatedAt,
		OutwardTaxableSupplies: totals,
		ReconcileOK:            totals.reconcileOK(),
	}

	objects, err := s.writeReportObjects(ctx, orgID, outletID, periodLabel, generatedAt, gstr1, gstr3b)
	if err != nil {
		return ReportExportResponse{}, err
	}
	if err := s.recordReportObjects(ctx, orgID, outletID, periodStart, generatedAt, totals, objects); err != nil {
		return ReportExportResponse{}, err
	}

	return ReportExportResponse{
		OrgID:       orgID,
		OutletID:    outletID,
		PeriodMonth: periodLabel,
		GeneratedAt: generatedAt,
		Totals:      totals,
		Reports: []ReportObject{
			objects[reportTypeGSTR1],
			objects[reportTypeGSTR3B],
		},
		ReconcileOK: totals.reconcileOK(),
	}, nil
}

// HandleGenerateReport processes POST /v1/gst/reports.
func (s *ReportService) HandleGenerateReport(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeReportError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request ReportRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeReportError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	response, err := s.Generate(r.Context(), principal, request)
	if err != nil {
		writeReportServiceError(w, err)
		return
	}

	writeReportJSON(w, http.StatusCreated, response)
}

type reportInvoice struct {
	BillID         string    `json:"bill_id"`
	BillNumber     string    `json:"bill_number"`
	GSTINBuyer     string    `json:"gstin_buyer,omitempty"`
	PlaceOfSupply  string    `json:"place_of_supply"`
	PaidAt         time.Time `json:"paid_at"`
	TaxableMinor   int64     `json:"taxable_minor"`
	CGSTMinor      int64     `json:"cgst_minor"`
	SGSTMinor      int64     `json:"sgst_minor"`
	IGSTMinor      int64     `json:"igst_minor"`
	TaxMinor       int64     `json:"tax_minor"`
	GrossMinor     int64     `json:"gross_minor"`
	DiscountMinor  int64     `json:"discount_minor"`
	NetMinor       int64     `json:"net_minor"`
	LineTotalMinor int64     `json:"line_total_minor"`
}

type gstr1Export struct {
	ReportType  string          `json:"report_type"`
	OrgID       string          `json:"org_id"`
	OutletID    string          `json:"outlet_id"`
	PeriodMonth string          `json:"period_month"`
	GeneratedAt time.Time       `json:"generated_at"`
	Totals      ReportTotals    `json:"totals"`
	Invoices    []reportInvoice `json:"invoices"`
	ReconcileOK bool            `json:"reconcile_ok"`
}

type gstr3bExport struct {
	ReportType             string       `json:"report_type"`
	OrgID                  string       `json:"org_id"`
	OutletID               string       `json:"outlet_id"`
	PeriodMonth            string       `json:"period_month"`
	GeneratedAt            time.Time    `json:"generated_at"`
	OutwardTaxableSupplies ReportTotals `json:"outward_taxable_supplies"`
	ReconcileOK            bool         `json:"reconcile_ok"`
}

func parseReportMonth(value string) (time.Time, time.Time, string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, time.Time{}, "", fmt.Errorf("%w: month", ErrReportInvalid)
	}
	start, err := time.Parse("2006-01", value)
	if err != nil {
		return time.Time{}, time.Time{}, "", fmt.Errorf("%w: month must be YYYY-MM", ErrReportInvalid)
	}

	return start, start.AddDate(0, 1, 0), start.Format("2006-01"), nil
}

func ensureReportOutlet(ctx context.Context, tx pgx.Tx, outletID string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM outlets
			WHERE id = $1::uuid
		)
	`, outletID).Scan(&exists); err != nil {
		return fmt.Errorf("check GST report outlet: %w", err)
	}
	if !exists {
		return ErrReportNotFound
	}

	return nil
}

func queryReportInvoices(ctx context.Context, tx pgx.Tx, outletID string, periodStart time.Time, periodEnd time.Time) ([]reportInvoice, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			b.id::text,
			b.bill_number,
			COALESCE(b.gstin_buyer, ''),
			b.place_of_supply,
			b.paid_at,
			b.gross_minor,
			b.discount_minor,
			b.net_minor,
			COALESCE(SUM(bl.taxable_minor), 0)::bigint,
			COALESCE(SUM(bl.cgst_minor), 0)::bigint,
			COALESCE(SUM(bl.sgst_minor), 0)::bigint,
			COALESCE(SUM(bl.igst_minor), 0)::bigint,
			COALESCE(SUM(bl.line_total_minor), 0)::bigint
		FROM bills b
		LEFT JOIN bill_lines bl
			ON bl.org_id = b.org_id
			AND bl.bill_id = b.id
		WHERE b.outlet_id = $1::uuid
		  AND b.status = 'PAID'
		  AND b.paid_at >= $2
		  AND b.paid_at < $3
		GROUP BY
			b.id,
			b.bill_number,
			b.gstin_buyer,
			b.place_of_supply,
			b.paid_at,
			b.gross_minor,
			b.discount_minor,
			b.net_minor
		ORDER BY b.paid_at, b.bill_number, b.id
	`, outletID, periodStart, periodEnd)
	if err != nil {
		return nil, fmt.Errorf("query GST report bills: %w", err)
	}
	defer rows.Close()

	invoices := []reportInvoice{}
	for rows.Next() {
		var invoice reportInvoice
		if err := rows.Scan(
			&invoice.BillID,
			&invoice.BillNumber,
			&invoice.GSTINBuyer,
			&invoice.PlaceOfSupply,
			&invoice.PaidAt,
			&invoice.GrossMinor,
			&invoice.DiscountMinor,
			&invoice.NetMinor,
			&invoice.TaxableMinor,
			&invoice.CGSTMinor,
			&invoice.SGSTMinor,
			&invoice.IGSTMinor,
			&invoice.LineTotalMinor,
		); err != nil {
			return nil, fmt.Errorf("scan GST report bill: %w", err)
		}
		invoice.TaxMinor = invoice.CGSTMinor + invoice.SGSTMinor + invoice.IGSTMinor
		invoices = append(invoices, invoice)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read GST report bills: %w", err)
	}

	return invoices, nil
}

func totalReportInvoices(invoices []reportInvoice) ReportTotals {
	totals := ReportTotals{BillCount: len(invoices)}
	for _, invoice := range invoices {
		totals.TaxableMinor += invoice.TaxableMinor
		totals.CGSTMinor += invoice.CGSTMinor
		totals.SGSTMinor += invoice.SGSTMinor
		totals.IGSTMinor += invoice.IGSTMinor
		totals.GrossMinor += invoice.GrossMinor
		totals.DiscountMinor += invoice.DiscountMinor
		totals.NetMinor += invoice.NetMinor
		totals.LineTotalMinor += invoice.LineTotalMinor
	}
	totals.TaxMinor = totals.CGSTMinor + totals.SGSTMinor + totals.IGSTMinor
	totals.GrossLineDeltaMinor = totals.GrossMinor - totals.LineTotalMinor
	totals.NetDiscountDeltaMinor = totals.NetMinor - (totals.GrossMinor - totals.DiscountMinor)

	return totals
}

func (t ReportTotals) reconcileOK() bool {
	return t.GrossLineDeltaMinor == 0 && t.NetDiscountDeltaMinor == 0
}

func (s *ReportService) writeReportObjects(ctx context.Context, orgID string, outletID string, periodLabel string, generatedAt time.Time, gstr1 gstr1Export, gstr3b gstr3bExport) (map[string]ReportObject, error) {
	gstr1JSON, err := json.MarshalIndent(gstr1, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal GSTR-1 JSON: %w", err)
	}
	gstr1CSV, err := marshalGSTR1CSV(gstr1)
	if err != nil {
		return nil, err
	}
	gstr3bJSON, err := json.MarshalIndent(gstr3b, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal GSTR-3B JSON: %w", err)
	}
	gstr3bCSV, err := marshalGSTR3BCSV(gstr3b)
	if err != nil {
		return nil, err
	}

	objects := map[string]ReportObject{}
	for _, candidate := range []struct {
		reportType string
		jsonBody   []byte
		csvBody    []byte
	}{
		{reportType: reportTypeGSTR1, jsonBody: gstr1JSON, csvBody: gstr1CSV},
		{reportType: reportTypeGSTR3B, jsonBody: gstr3bJSON, csvBody: gstr3bCSV},
	} {
		prefix := reportObjectPrefix(orgID, outletID, periodLabel, candidate.reportType, generatedAt)
		jsonObject, err := s.writer.PutObject(ctx, prefix+".json", gstReportJSONContentType, candidate.jsonBody)
		if err != nil {
			return nil, fmt.Errorf("write %s JSON export: %w", candidate.reportType, err)
		}
		csvObject, err := s.writer.PutObject(ctx, prefix+".csv", gstReportCSVContentType, candidate.csvBody)
		if err != nil {
			return nil, fmt.Errorf("write %s CSV export: %w", candidate.reportType, err)
		}
		objects[candidate.reportType] = ReportObject{
			ReportType: candidate.reportType,
			JSON:       jsonObject,
			CSV:        csvObject,
		}
	}

	return objects, nil
}

func (s *ReportService) recordReportObjects(ctx context.Context, orgID string, outletID string, periodStart time.Time, generatedAt time.Time, totals ReportTotals, objects map[string]ReportObject) error {
	return s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		for _, reportType := range []string{reportTypeGSTR1, reportTypeGSTR3B} {
			object := objects[reportType]
			id, storedAt, err := insertReportExport(txCtx, tx, orgID, outletID, reportType, periodStart, generatedAt, totals, object)
			if err != nil {
				return err
			}
			object.ID = id
			object.StoredAt = storedAt
			objects[reportType] = object
		}

		return nil
	})
}

func insertReportExport(ctx context.Context, tx pgx.Tx, orgID string, outletID string, reportType string, periodStart time.Time, generatedAt time.Time, totals ReportTotals, object ReportObject) (string, time.Time, error) {
	var id string
	var createdAt time.Time
	if err := tx.QueryRow(ctx, `
		INSERT INTO gst_report_exports (
			org_id,
			outlet_id,
			report_type,
			period_month,
			json_object_key,
			csv_object_key,
			bill_count,
			taxable_minor,
			cgst_minor,
			sgst_minor,
			igst_minor,
			tax_minor,
			gross_minor,
			discount_minor,
			net_minor,
			line_total_minor,
			gross_line_delta_minor,
			net_discount_delta_minor,
			generated_at
		)
		VALUES (
			$1::uuid, $2::uuid, $3, $4,
			$5, $6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15,
			$16, $17, $18, $19
		)
		RETURNING id::text, created_at
	`,
		orgID,
		outletID,
		reportType,
		periodStart,
		object.JSON.ObjectKey,
		object.CSV.ObjectKey,
		totals.BillCount,
		totals.TaxableMinor,
		totals.CGSTMinor,
		totals.SGSTMinor,
		totals.IGSTMinor,
		totals.TaxMinor,
		totals.GrossMinor,
		totals.DiscountMinor,
		totals.NetMinor,
		totals.LineTotalMinor,
		totals.GrossLineDeltaMinor,
		totals.NetDiscountDeltaMinor,
		generatedAt,
	).Scan(&id, &createdAt); err != nil {
		return "", time.Time{}, fmt.Errorf("record %s GST export: %w", reportType, err)
	}

	return id, createdAt, nil
}

func reportObjectPrefix(orgID string, outletID string, periodLabel string, reportType string, generatedAt time.Time) string {
	return strings.Join([]string{
		"gst",
		orgID,
		outletID,
		periodLabel,
		strings.ToLower(reportType),
		generatedAt.UTC().Format("20060102T150405Z") + "-" + strconv.FormatInt(generatedAt.UnixNano(), 10),
	}, "/")
}

func marshalGSTR1CSV(export gstr1Export) ([]byte, error) {
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	if err := writer.Write([]string{
		"bill_id",
		"bill_number",
		"paid_at",
		"gstin_buyer",
		"place_of_supply",
		"taxable_minor",
		"cgst_minor",
		"sgst_minor",
		"igst_minor",
		"tax_minor",
		"gross_minor",
		"discount_minor",
		"net_minor",
		"line_total_minor",
	}); err != nil {
		return nil, fmt.Errorf("write GSTR-1 CSV header: %w", err)
	}
	for _, invoice := range export.Invoices {
		if err := writer.Write([]string{
			invoice.BillID,
			invoice.BillNumber,
			invoice.PaidAt.UTC().Format(time.RFC3339),
			invoice.GSTINBuyer,
			invoice.PlaceOfSupply,
			formatInt64(invoice.TaxableMinor),
			formatInt64(invoice.CGSTMinor),
			formatInt64(invoice.SGSTMinor),
			formatInt64(invoice.IGSTMinor),
			formatInt64(invoice.TaxMinor),
			formatInt64(invoice.GrossMinor),
			formatInt64(invoice.DiscountMinor),
			formatInt64(invoice.NetMinor),
			formatInt64(invoice.LineTotalMinor),
		}); err != nil {
			return nil, fmt.Errorf("write GSTR-1 CSV row: %w", err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, fmt.Errorf("flush GSTR-1 CSV: %w", err)
	}

	return buf.Bytes(), nil
}

func marshalGSTR3BCSV(export gstr3bExport) ([]byte, error) {
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	if err := writer.Write([]string{
		"section",
		"bill_count",
		"taxable_minor",
		"cgst_minor",
		"sgst_minor",
		"igst_minor",
		"tax_minor",
		"gross_minor",
		"discount_minor",
		"net_minor",
		"line_total_minor",
		"gross_line_delta_minor",
		"net_discount_delta_minor",
	}); err != nil {
		return nil, fmt.Errorf("write GSTR-3B CSV header: %w", err)
	}
	totals := export.OutwardTaxableSupplies
	if err := writer.Write([]string{
		"outward_taxable_supplies",
		strconv.Itoa(totals.BillCount),
		formatInt64(totals.TaxableMinor),
		formatInt64(totals.CGSTMinor),
		formatInt64(totals.SGSTMinor),
		formatInt64(totals.IGSTMinor),
		formatInt64(totals.TaxMinor),
		formatInt64(totals.GrossMinor),
		formatInt64(totals.DiscountMinor),
		formatInt64(totals.NetMinor),
		formatInt64(totals.LineTotalMinor),
		formatInt64(totals.GrossLineDeltaMinor),
		formatInt64(totals.NetDiscountDeltaMinor),
	}); err != nil {
		return nil, fmt.Errorf("write GSTR-3B CSV row: %w", err)
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, fmt.Errorf("flush GSTR-3B CSV: %w", err)
	}

	return buf.Bytes(), nil
}

func formatInt64(value int64) string {
	return strconv.FormatInt(value, 10)
}

func writeReportServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrReportInvalid):
		writeReportError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrReportNotFound):
		writeReportError(w, http.StatusNotFound, err.Error())
	default:
		writeReportError(w, http.StatusInternalServerError, "gst report failed")
	}
}

func writeReportJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeReportError(w http.ResponseWriter, status int, message string) {
	writeReportJSON(w, status, map[string]string{"error": message})
}
