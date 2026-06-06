// Package purchasing owns vendor purchase entry and vendor price history APIs.
package purchasing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	"novotron/backend/internal/storage"
)

const (
	defaultVendorLimit       = 100
	defaultPriceHistoryLimit = 100
	maxPurchasingLimit       = 500
	invoiceUploadURLTTL      = 15 * time.Minute
	maxVendorNameLength      = 180
	maxInvoiceFilenameLength = 180
)

var (
	// ErrInvalidRequest means a purchase or vendor command is malformed.
	ErrInvalidRequest = errors.New("invalid purchasing request")
	// ErrNotFound means a referenced purchasing record is absent or hidden by RLS.
	ErrNotFound = errors.New("purchasing record not found")
)

// Service owns purchasing workflows.
type Service struct {
	database  *db.DB
	presigner storage.PutObjectPresigner
	now       func() time.Time
}

// NewService creates a purchasing service backed by the app database role.
func NewService(database *db.DB, presigner storage.PutObjectPresigner) *Service {
	return &Service{
		database:  database,
		presigner: presigner,
		now:       time.Now,
	}
}

// Vendor is one supplier visible to the tenant.
type Vendor struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	GSTIN     *string   `json:"gstin,omitempty"`
	Phone     *string   `json:"phone,omitempty"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// InvoiceUploadRequest asks for a direct upload URL for invoice evidence.
type InvoiceUploadRequest struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
}

// CreateVendorRequest creates or reactivates a vendor by name.
type CreateVendorRequest struct {
	Name  string `json:"name"`
	GSTIN string `json:"gstin"`
	Phone string `json:"phone"`
}

// ListVendorsResponse is returned by GET /v1/vendors.
type ListVendorsResponse struct {
	Vendors []Vendor `json:"vendors"`
	Limit   int      `json:"limit"`
}

// CreatePurchaseRequest records one purchase invoice and its ingredient lines.
type CreatePurchaseRequest struct {
	OutletID      string                `json:"outlet_id"`
	VendorID      string                `json:"vendor_id"`
	InvoiceNumber string                `json:"invoice_number"`
	Invoice       *InvoiceUploadRequest `json:"invoice,omitempty"`
	PurchasedAt   time.Time             `json:"purchased_at,omitempty"`
	Lines         []PurchaseLineRequest `json:"lines"`
}

// PurchaseLineRequest records the ingredient quantity and unit price.
type PurchaseLineRequest struct {
	IngredientID   string `json:"ingredient_id"`
	Qty            string `json:"qty"`
	UnitPriceMinor int64  `json:"unit_price_minor"`
}

// PurchaseLineView is one persisted purchase line.
type PurchaseLineView struct {
	ID             string    `json:"id"`
	IngredientID   string    `json:"ingredient_id"`
	Qty            string    `json:"qty"`
	UnitPriceMinor int64     `json:"unit_price_minor"`
	LineTotalMinor int64     `json:"line_total_minor"`
	CreatedAt      time.Time `json:"created_at"`
}

// PurchaseView is the stored purchase invoice.
type PurchaseView struct {
	ID                 string             `json:"id"`
	OutletID           string             `json:"outlet_id"`
	VendorID           string             `json:"vendor_id"`
	InvoiceNumber      *string            `json:"invoice_number,omitempty"`
	InvoiceObjectKey   *string            `json:"invoice_object_key,omitempty"`
	InvoiceFilename    *string            `json:"invoice_filename,omitempty"`
	InvoiceContentType *string            `json:"invoice_content_type,omitempty"`
	TotalMinor         int64              `json:"total_minor"`
	PurchasedAt        time.Time          `json:"purchased_at"`
	CreatedAt          time.Time          `json:"created_at"`
	Lines              []PurchaseLineView `json:"lines"`
}

// CreatePurchaseResponse is returned by POST /v1/purchases.
type CreatePurchaseResponse struct {
	Purchase PurchaseView                `json:"purchase"`
	Upload   *storage.PresignedPutObject `json:"upload,omitempty"`
}

// PriceHistoryRequest filters vendor price history.
type PriceHistoryRequest struct {
	OutletID     string
	VendorID     string
	IngredientID string
	Limit        int
}

// VendorPricePoint is one observed vendor price.
type VendorPricePoint struct {
	ID             string    `json:"id"`
	OutletID       string    `json:"outlet_id"`
	VendorID       string    `json:"vendor_id"`
	IngredientID   string    `json:"ingredient_id"`
	PurchaseID     string    `json:"purchase_id"`
	PurchaseLineID string    `json:"purchase_line_id"`
	Qty            string    `json:"qty"`
	UnitPriceMinor int64     `json:"unit_price_minor"`
	ObservedAt     time.Time `json:"observed_at"`
	CreatedAt      time.Time `json:"created_at"`
}

// PriceHistoryResponse is returned by GET /v1/vendor-prices.
type PriceHistoryResponse struct {
	Prices []VendorPricePoint `json:"prices"`
	Limit  int                `json:"limit"`
}

// HandleCreateVendor processes POST /v1/vendors.
func (s *Service) HandleCreateVendor(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request CreateVendorRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	vendor, err := s.CreateVendor(r.Context(), principal, request)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, vendor)
}

// HandleListVendors processes GET /v1/vendors.
func (s *Service) HandleListVendors(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	limit := parseLimit(r.URL.Query().Get("limit"), defaultVendorLimit)
	response, err := s.ListVendors(r.Context(), principal, limit)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// HandleCreatePurchase processes POST /v1/purchases.
func (s *Service) HandleCreatePurchase(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request CreatePurchaseRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	response, err := s.CreatePurchase(r.Context(), principal, request)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, response)
}

// HandleListVendorPrices processes GET /v1/vendor-prices.
func (s *Service) HandleListVendorPrices(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	query := r.URL.Query()
	response, err := s.ListVendorPrices(r.Context(), principal, PriceHistoryRequest{
		OutletID:     strings.TrimSpace(query.Get("outlet_id")),
		VendorID:     strings.TrimSpace(query.Get("vendor_id")),
		IngredientID: strings.TrimSpace(query.Get("ingredient_id")),
		Limit:        parseLimit(query.Get("limit"), defaultPriceHistoryLimit),
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// CreateVendor inserts or reactivates one vendor.
func (s *Service) CreateVendor(ctx context.Context, principal auth.Principal, request CreateVendorRequest) (Vendor, error) {
	if err := s.validate(); err != nil {
		return Vendor{}, err
	}
	if err := validatePrincipal(principal); err != nil {
		return Vendor{}, err
	}
	name := strings.TrimSpace(request.Name)
	if name == "" || len(name) > maxVendorNameLength {
		return Vendor{}, fmt.Errorf("%w: vendor name", ErrInvalidRequest)
	}

	var vendor Vendor
	err := s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(txCtx, `
			INSERT INTO vendors (org_id, name, gstin, phone, status)
			VALUES ($1::uuid, $2, NULLIF($3, ''), NULLIF($4, ''), 'ACTIVE')
			ON CONFLICT (org_id, name)
			DO UPDATE SET
				gstin = COALESCE(EXCLUDED.gstin, vendors.gstin),
				phone = COALESCE(EXCLUDED.phone, vendors.phone),
				status = 'ACTIVE'
			RETURNING id::text, name, gstin, phone, status, created_at
		`, principal.OrgID, name, strings.TrimSpace(request.GSTIN), strings.TrimSpace(request.Phone))
		return scanVendor(row, &vendor)
	})
	if err != nil {
		return Vendor{}, err
	}

	return vendor, nil
}

// ListVendors returns active vendors for the principal's tenant.
func (s *Service) ListVendors(ctx context.Context, principal auth.Principal, limit int) (ListVendorsResponse, error) {
	if err := s.validate(); err != nil {
		return ListVendorsResponse{}, err
	}
	if err := validatePrincipal(principal); err != nil {
		return ListVendorsResponse{}, err
	}
	limit = boundedLimit(limit, defaultVendorLimit)

	response := ListVendorsResponse{Vendors: []Vendor{}, Limit: limit}
	err := s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(txCtx, `
			SELECT id::text, name, gstin, phone, status, created_at
			FROM vendors
			WHERE status = 'ACTIVE'
			ORDER BY name ASC
			LIMIT $1
		`, limit)
		if err != nil {
			return fmt.Errorf("list vendors: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var vendor Vendor
			if err := scanVendor(rows, &vendor); err != nil {
				return err
			}
			response.Vendors = append(response.Vendors, vendor)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate vendors: %w", err)
		}
		return nil
	})
	if err != nil {
		return ListVendorsResponse{}, err
	}

	return response, nil
}

// CreatePurchase records purchase lines, vendor price history, and stock receipts atomically.
func (s *Service) CreatePurchase(ctx context.Context, principal auth.Principal, request CreatePurchaseRequest) (CreatePurchaseResponse, error) {
	if err := s.validate(); err != nil {
		return CreatePurchaseResponse{}, err
	}
	if err := validatePrincipal(principal); err != nil {
		return CreatePurchaseResponse{}, err
	}
	normalized, err := normalizePurchaseRequest(request, s.currentTime())
	if err != nil {
		return CreatePurchaseResponse{}, err
	}
	if normalized.Invoice != nil && s.presigner == nil {
		return CreatePurchaseResponse{}, fmt.Errorf("invoice presigner is not configured")
	}

	var response CreatePurchaseResponse
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		if err := ensureOutlet(txCtx, tx, normalized.OutletID); err != nil {
			return err
		}
		if err := ensureVendor(txCtx, tx, normalized.VendorID); err != nil {
			return err
		}

		purchase, err := insertPurchase(txCtx, tx, principal.OrgID, normalized)
		if err != nil {
			return err
		}

		lines := make([]PurchaseLineView, 0, len(normalized.Lines))
		for _, line := range normalized.Lines {
			if err := ensureIngredient(txCtx, tx, line.IngredientID); err != nil {
				return err
			}
			purchaseLine, err := insertPurchaseLine(txCtx, tx, principal.OrgID, purchase.ID, line)
			if err != nil {
				return err
			}
			if err := insertVendorPrice(txCtx, tx, principal.OrgID, purchase, purchaseLine); err != nil {
				return err
			}
			if err := insertStockReceipt(txCtx, tx, principal.OrgID, purchase, purchaseLine); err != nil {
				return err
			}
			lines = append(lines, purchaseLine)
		}

		if normalized.Invoice != nil {
			objectKey := invoiceObjectKey(principal.OrgID, purchase.OutletID, purchase.ID, normalized.Invoice.Filename)
			if err := updatePurchaseInvoice(txCtx, tx, purchase.ID, objectKey, normalized.Invoice); err != nil {
				return err
			}
			upload, err := s.presigner.PresignPutObject(txCtx, objectKey, normalized.Invoice.ContentType, invoiceUploadURLTTL)
			if err != nil {
				return fmt.Errorf("presign invoice upload: %w", err)
			}
			purchase.InvoiceObjectKey = &objectKey
			purchase.InvoiceFilename = &normalized.Invoice.Filename
			purchase.InvoiceContentType = &normalized.Invoice.ContentType
			response.Upload = &upload
		}

		total, err := updatePurchaseTotal(txCtx, tx, purchase.ID)
		if err != nil {
			return err
		}
		purchase.TotalMinor = total
		purchase.Lines = lines
		response.Purchase = purchase
		return nil
	})
	if err != nil {
		return CreatePurchaseResponse{}, err
	}

	return response, nil
}

// ListVendorPrices returns vendor price observations newest-first.
func (s *Service) ListVendorPrices(ctx context.Context, principal auth.Principal, request PriceHistoryRequest) (PriceHistoryResponse, error) {
	if err := s.validate(); err != nil {
		return PriceHistoryResponse{}, err
	}
	if err := validatePrincipal(principal); err != nil {
		return PriceHistoryResponse{}, err
	}
	normalized := PriceHistoryRequest{
		OutletID:     strings.TrimSpace(request.OutletID),
		VendorID:     strings.TrimSpace(request.VendorID),
		IngredientID: strings.TrimSpace(request.IngredientID),
		Limit:        boundedLimit(request.Limit, defaultPriceHistoryLimit),
	}

	response := PriceHistoryResponse{Prices: []VendorPricePoint{}, Limit: normalized.Limit}
	err := s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(txCtx, `
			SELECT
				id::text,
				outlet_id::text,
				vendor_id::text,
				ingredient_id::text,
				purchase_id::text,
				purchase_line_id::text,
				qty::text,
				unit_price_minor,
				observed_at,
				created_at
			FROM vendor_price_history
			WHERE ($1 = '' OR outlet_id = $1::uuid)
			  AND ($2 = '' OR vendor_id = $2::uuid)
			  AND ($3 = '' OR ingredient_id = $3::uuid)
			ORDER BY observed_at DESC, id DESC
			LIMIT $4
		`, normalized.OutletID, normalized.VendorID, normalized.IngredientID, normalized.Limit)
		if err != nil {
			return fmt.Errorf("list vendor price history: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var point VendorPricePoint
			if err := rows.Scan(
				&point.ID,
				&point.OutletID,
				&point.VendorID,
				&point.IngredientID,
				&point.PurchaseID,
				&point.PurchaseLineID,
				&point.Qty,
				&point.UnitPriceMinor,
				&point.ObservedAt,
				&point.CreatedAt,
			); err != nil {
				return fmt.Errorf("scan vendor price history: %w", err)
			}
			response.Prices = append(response.Prices, point)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate vendor price history: %w", err)
		}
		return nil
	})
	if err != nil {
		return PriceHistoryResponse{}, err
	}

	return response, nil
}

func (s *Service) validate() error {
	if s == nil || s.database == nil {
		return fmt.Errorf("purchasing service is not configured")
	}
	return nil
}

func (s *Service) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func normalizePurchaseRequest(request CreatePurchaseRequest, now time.Time) (CreatePurchaseRequest, error) {
	request.OutletID = strings.TrimSpace(request.OutletID)
	request.VendorID = strings.TrimSpace(request.VendorID)
	request.InvoiceNumber = strings.TrimSpace(request.InvoiceNumber)
	if request.OutletID == "" {
		return CreatePurchaseRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidRequest)
	}
	if request.VendorID == "" {
		return CreatePurchaseRequest{}, fmt.Errorf("%w: vendor_id", ErrInvalidRequest)
	}
	if len(request.Lines) == 0 {
		return CreatePurchaseRequest{}, fmt.Errorf("%w: at least one purchase line is required", ErrInvalidRequest)
	}
	if request.PurchasedAt.IsZero() {
		request.PurchasedAt = now
	}
	if request.Invoice != nil {
		invoice, err := normalizeInvoice(*request.Invoice)
		if err != nil {
			return CreatePurchaseRequest{}, err
		}
		request.Invoice = &invoice
	}
	for index := range request.Lines {
		line, err := normalizePurchaseLine(request.Lines[index])
		if err != nil {
			return CreatePurchaseRequest{}, fmt.Errorf("%w: line %d", err, index)
		}
		request.Lines[index] = line
	}

	return request, nil
}

func normalizePurchaseLine(line PurchaseLineRequest) (PurchaseLineRequest, error) {
	line.IngredientID = strings.TrimSpace(line.IngredientID)
	line.Qty = strings.TrimSpace(line.Qty)
	if line.IngredientID == "" {
		return PurchaseLineRequest{}, fmt.Errorf("%w: ingredient_id", ErrInvalidRequest)
	}
	if line.Qty == "" {
		return PurchaseLineRequest{}, fmt.Errorf("%w: qty", ErrInvalidRequest)
	}
	if line.UnitPriceMinor < 0 {
		return PurchaseLineRequest{}, fmt.Errorf("%w: unit_price_minor", ErrInvalidRequest)
	}
	return line, nil
}

func normalizeInvoice(invoice InvoiceUploadRequest) (InvoiceUploadRequest, error) {
	invoice.Filename = safeFilename(invoice.Filename)
	if invoice.Filename == "" || len(invoice.Filename) > maxInvoiceFilenameLength {
		return InvoiceUploadRequest{}, fmt.Errorf("%w: invoice filename", ErrInvalidRequest)
	}
	contentType, _, err := mime.ParseMediaType(strings.TrimSpace(invoice.ContentType))
	if err != nil {
		return InvoiceUploadRequest{}, fmt.Errorf("%w: invoice content_type", ErrInvalidRequest)
	}
	switch contentType {
	case "image/jpeg", "image/png", "image/webp", "application/pdf":
	default:
		return InvoiceUploadRequest{}, fmt.Errorf("%w: invoice content_type", ErrInvalidRequest)
	}
	invoice.ContentType = contentType

	return invoice, nil
}

func safeFilename(filename string) string {
	filename = path.Base(strings.TrimSpace(filename))
	if filename == "." || filename == "/" {
		return ""
	}
	var b strings.Builder
	for _, r := range filename {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
			continue
		}
		b.WriteRune('_')
	}
	return strings.Trim(b.String(), "._-")
}

func insertPurchase(ctx context.Context, tx pgx.Tx, orgID string, request CreatePurchaseRequest) (PurchaseView, error) {
	var purchase PurchaseView
	var invoiceNumber *string
	if request.InvoiceNumber != "" {
		invoiceNumber = &request.InvoiceNumber
	}
	err := tx.QueryRow(ctx, `
		INSERT INTO purchases (org_id, outlet_id, vendor_id, invoice_number, purchased_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5)
		RETURNING id::text, outlet_id::text, vendor_id::text, invoice_number, invoice_object_key,
			invoice_filename, invoice_content_type, total_minor, purchased_at, created_at
	`, orgID, request.OutletID, request.VendorID, invoiceNumber, request.PurchasedAt).Scan(
		&purchase.ID,
		&purchase.OutletID,
		&purchase.VendorID,
		&purchase.InvoiceNumber,
		&purchase.InvoiceObjectKey,
		&purchase.InvoiceFilename,
		&purchase.InvoiceContentType,
		&purchase.TotalMinor,
		&purchase.PurchasedAt,
		&purchase.CreatedAt,
	)
	if err != nil {
		return PurchaseView{}, fmt.Errorf("insert purchase: %w", err)
	}
	purchase.Lines = []PurchaseLineView{}

	return purchase, nil
}

func insertPurchaseLine(ctx context.Context, tx pgx.Tx, orgID string, purchaseID string, line PurchaseLineRequest) (PurchaseLineView, error) {
	var view PurchaseLineView
	err := tx.QueryRow(ctx, `
		INSERT INTO purchase_lines (org_id, purchase_id, ingredient_id, qty, unit_price_minor, line_total_minor)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::numeric(14, 4), $5::bigint, ROUND($4::numeric * $5::bigint)::bigint)
		RETURNING id::text, ingredient_id::text, qty::text, unit_price_minor, line_total_minor, created_at
	`, orgID, purchaseID, line.IngredientID, line.Qty, line.UnitPriceMinor).Scan(
		&view.ID,
		&view.IngredientID,
		&view.Qty,
		&view.UnitPriceMinor,
		&view.LineTotalMinor,
		&view.CreatedAt,
	)
	if err != nil {
		return PurchaseLineView{}, fmt.Errorf("insert purchase line: %w", err)
	}

	return view, nil
}

func insertVendorPrice(ctx context.Context, tx pgx.Tx, orgID string, purchase PurchaseView, line PurchaseLineView) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO vendor_price_history (
			org_id,
			outlet_id,
			vendor_id,
			ingredient_id,
			purchase_id,
			purchase_line_id,
			qty,
			unit_price_minor,
			observed_at
		)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid, $7::numeric(14, 4), $8, $9)
	`, orgID, purchase.OutletID, purchase.VendorID, line.IngredientID, purchase.ID, line.ID, line.Qty, line.UnitPriceMinor, purchase.PurchasedAt)
	if err != nil {
		return fmt.Errorf("insert vendor price history: %w", err)
	}
	return nil
}

func insertStockReceipt(ctx context.Context, tx pgx.Tx, orgID string, purchase PurchaseView, line PurchaseLineView) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO stock_events (org_id, outlet_id, ingredient_id, type, qty, ref)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'PURCHASE_IN', $4::numeric(14, 4), $5)
	`, orgID, purchase.OutletID, line.IngredientID, line.Qty, "purchase:"+purchase.ID)
	if err != nil {
		return fmt.Errorf("insert purchase stock event: %w", err)
	}
	return nil
}

func updatePurchaseInvoice(ctx context.Context, tx pgx.Tx, purchaseID string, objectKey string, invoice *InvoiceUploadRequest) error {
	_, err := tx.Exec(ctx, `
		UPDATE purchases
		SET invoice_object_key = $2,
		    invoice_filename = $3,
		    invoice_content_type = $4
		WHERE id = $1::uuid
	`, purchaseID, objectKey, invoice.Filename, invoice.ContentType)
	if err != nil {
		return fmt.Errorf("update purchase invoice: %w", err)
	}
	return nil
}

func updatePurchaseTotal(ctx context.Context, tx pgx.Tx, purchaseID string) (int64, error) {
	var total int64
	if err := tx.QueryRow(ctx, `
		UPDATE purchases
		SET total_minor = COALESCE((
			SELECT SUM(line_total_minor)
			FROM purchase_lines
			WHERE purchase_id = $1::uuid
		), 0)
		WHERE id = $1::uuid
		RETURNING total_minor
	`, purchaseID).Scan(&total); err != nil {
		return 0, fmt.Errorf("update purchase total: %w", err)
	}
	return total, nil
}

func ensureOutlet(ctx context.Context, tx pgx.Tx, outletID string) error {
	return ensureExists(ctx, tx, `SELECT 1 FROM outlets WHERE id = $1::uuid`, outletID, "outlet")
}

func ensureVendor(ctx context.Context, tx pgx.Tx, vendorID string) error {
	return ensureExists(ctx, tx, `SELECT 1 FROM vendors WHERE id = $1::uuid AND status = 'ACTIVE'`, vendorID, "vendor")
}

func ensureIngredient(ctx context.Context, tx pgx.Tx, ingredientID string) error {
	return ensureExists(ctx, tx, `SELECT 1 FROM ingredients WHERE id = $1::uuid`, ingredientID, "ingredient")
}

func ensureExists(ctx context.Context, tx pgx.Tx, query string, id string, name string) error {
	var one int
	if err := tx.QueryRow(ctx, query, id).Scan(&one); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return fmt.Errorf("check %s: %w", name, err)
	}
	return nil
}

func invoiceObjectKey(orgID string, outletID string, purchaseID string, filename string) string {
	return strings.Join([]string{
		"orgs",
		orgID,
		"outlets",
		outletID,
		"purchases",
		purchaseID,
		"invoice",
		filename,
	}, "/")
}

func validatePrincipal(principal auth.Principal) error {
	principal.OrgID = strings.TrimSpace(principal.OrgID)
	principal.UserID = strings.TrimSpace(principal.UserID)
	if principal.OrgID == "" || principal.UserID == "" {
		return fmt.Errorf("authenticated principal is required")
	}
	return nil
}

func boundedLimit(limit int, fallback int) int {
	if limit <= 0 {
		return fallback
	}
	if limit > maxPurchasingLimit {
		return maxPurchasingLimit
	}
	return limit
}

func parseLimit(value string, fallback int) int {
	limit, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fallback
	}
	return boundedLimit(limit, fallback)
}

func scanVendor(row interface{ Scan(...any) error }, vendor *Vendor) error {
	if err := row.Scan(
		&vendor.ID,
		&vendor.Name,
		&vendor.GSTIN,
		&vendor.Phone,
		&vendor.Status,
		&vendor.CreatedAt,
	); err != nil {
		return fmt.Errorf("scan vendor: %w", err)
	}
	return nil
}

func decodeJSON(r *http.Request, dst any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Default().Error("write purchasing response", "error", err)
	}
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotFound), errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
