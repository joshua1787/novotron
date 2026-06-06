// Package gst owns GST e-invoice IRN and return-export workflows.
package gst

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/billing"
	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
)

const (
	// GenerateIRNJobKind is the worker kind that talks to the configured GSP.
	GenerateIRNJobKind = "gst.generate_irn"

	irnStatusNA        = "NA"
	irnStatusPending   = "PENDING"
	irnStatusGenerated = "GENERATED"
	irnStatusFailed    = "FAILED"
)

var errIRNAlreadyGenerated = errors.New("bill IRN is already generated")

// Invoice is the GSP-facing invoice snapshot used for IRN generation.
type Invoice struct {
	OrgID         string
	OutletID      string
	BillID        string
	BillNumber    string
	NetMinor      int64
	PlaceOfSupply string
	GSTINBuyer    string
	PaidAt        time.Time
}

// IRNResult is the signed GSP response stored back on the bill.
type IRNResult struct {
	IRN      string
	SignedQR string
}

// Provider generates IRN and signed QR data for one paid invoice.
type Provider interface {
	GenerateIRN(context.Context, Invoice) (IRNResult, error)
}

// Service coordinates IRN enqueueing and worker execution.
type Service struct {
	database *db.DB
	config   config.GSTConfig
	provider Provider
	now      func() time.Time
}

// NewService creates a GST service using the configured provider.
func NewService(database *db.DB, cfg config.GSTConfig) *Service {
	return NewServiceWithProvider(database, cfg, providerForConfig(cfg))
}

// NewServiceWithProvider creates a GST service with an explicit provider.
func NewServiceWithProvider(database *db.DB, cfg config.GSTConfig, provider Provider) *Service {
	if provider == nil {
		provider = providerForConfig(cfg)
	}
	return &Service{
		database: database,
		config:   cfg,
		provider: provider,
		now:      time.Now,
	}
}

// StubProvider is a deterministic in-process GSP for tests and local demos.
type StubProvider struct {
	mu                      sync.Mutex
	failAlways              bool
	failuresBeforeSuccess   int
	generationCountByBillID map[string]int
}

// NewStubProvider creates a deterministic provider that can fail before success.
func NewStubProvider(failuresBeforeSuccess int, failAlways bool) *StubProvider {
	if failuresBeforeSuccess < 0 {
		failuresBeforeSuccess = 0
	}
	return &StubProvider{
		failAlways:              failAlways,
		failuresBeforeSuccess:   failuresBeforeSuccess,
		generationCountByBillID: map[string]int{},
	}
}

// GenerateIRN returns a deterministic IRN/QR pair or a configured transient error.
func (p *StubProvider) GenerateIRN(ctx context.Context, invoice Invoice) (IRNResult, error) {
	if err := ctx.Err(); err != nil {
		return IRNResult{}, err
	}
	if strings.TrimSpace(invoice.BillID) == "" {
		return IRNResult{}, fmt.Errorf("invoice bill_id is required")
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.generationCountByBillID[invoice.BillID]++
	if p.failAlways {
		return IRNResult{}, errors.New("stub GSP rejected invoice")
	}
	if p.failuresBeforeSuccess > 0 {
		p.failuresBeforeSuccess--
		return IRNResult{}, errors.New("stub GSP transient failure")
	}

	sum := sha256.Sum256([]byte(strings.Join([]string{
		invoice.OrgID,
		invoice.OutletID,
		invoice.BillID,
		invoice.BillNumber,
		fmt.Sprintf("%d", invoice.NetMinor),
	}, "|")))
	encoded := strings.ToUpper(hex.EncodeToString(sum[:]))
	irn := "STUB-" + encoded[:32]
	return IRNResult{
		IRN:      irn,
		SignedQR: "QR:" + irn + ":" + invoice.BillNumber,
	}, nil
}

func providerForConfig(cfg config.GSTConfig) Provider {
	switch strings.ToLower(strings.TrimSpace(cfg.GSPProvider)) {
	case "", "stub":
		return NewStubProvider(cfg.StubFailuresBeforeSuccess, cfg.StubFailAlways)
	default:
		return NewStubProvider(cfg.StubFailuresBeforeSuccess, cfg.StubFailAlways)
	}
}

// EnqueueForPaidBill schedules async IRN generation for qualifying paid bills.
func (s *Service) EnqueueForPaidBill(ctx context.Context, tx pgx.Tx, bill billing.PaidBillProjection) error {
	if s == nil || !s.config.EInvoiceEnabled {
		return nil
	}
	if tx == nil {
		return fmt.Errorf("gst enqueue transaction is nil")
	}
	if !s.qualifies(bill.NetMinor) {
		return nil
	}
	payload, err := json.Marshal(generateIRNPayload{
		OrgID:  bill.OrgID,
		BillID: bill.BillID,
	})
	if err != nil {
		return fmt.Errorf("marshal gst IRN payload: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		UPDATE bills
		SET irn_status = $2,
			irn_requested_at = COALESCE(irn_requested_at, now()),
			irn_failed_at = NULL,
			irn_last_error = NULL
		WHERE id = $1::uuid
		  AND status = 'PAID'
		  AND irn_status = $3
	`, bill.BillID, irnStatusPending, irnStatusNA)
	if err != nil {
		return fmt.Errorf("mark bill IRN pending: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}

	maxAttempts := s.config.IRNMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO jobs (org_id, kind, payload, max_attempts)
		SELECT $1::uuid, $2, $3::jsonb, $4
		WHERE NOT EXISTS (
			SELECT 1
			FROM jobs
			WHERE org_id = $1::uuid
			  AND kind = $2
			  AND payload->>'bill_id' = $5
			  AND status IN ('PENDING', 'DONE')
		)
	`, bill.OrgID, GenerateIRNJobKind, string(payload), maxAttempts, bill.BillID); err != nil {
		return fmt.Errorf("enqueue gst IRN job: %w", err)
	}

	return nil
}

// HandleGenerateIRNJob loads the paid bill, calls the GSP, and stores the result.
func (s *Service) HandleGenerateIRNJob(ctx context.Context, payload []byte, attempts int32, maxAttempts int32) error {
	if s == nil || s.database == nil {
		return fmt.Errorf("gst IRN service is not configured")
	}
	var message generateIRNPayload
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode gst IRN payload: %w", err)
	}
	message.OrgID = strings.TrimSpace(message.OrgID)
	message.BillID = strings.TrimSpace(message.BillID)
	if message.OrgID == "" || message.BillID == "" {
		return fmt.Errorf("gst IRN payload org_id and bill_id are required")
	}

	var invoice Invoice
	if err := s.database.Tx(db.ContextWithTenant(ctx, message.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		loaded, err := loadInvoiceForIRN(txCtx, tx, message.BillID)
		if err != nil {
			return err
		}
		invoice = loaded
		return nil
	}); err != nil {
		if errors.Is(err, errIRNAlreadyGenerated) {
			return nil
		}
		return err
	}
	if !s.qualifies(invoice.NetMinor) {
		return s.markNotApplicable(ctx, message.OrgID, message.BillID)
	}

	result, err := s.provider.GenerateIRN(ctx, invoice)
	if err != nil {
		if attempts+1 >= maxAttempts {
			_ = s.markFailed(ctx, message.OrgID, message.BillID, err)
		} else {
			_ = s.recordAttemptFailure(ctx, message.OrgID, message.BillID, err)
		}
		return err
	}
	if strings.TrimSpace(result.IRN) == "" || strings.TrimSpace(result.SignedQR) == "" {
		err := fmt.Errorf("gst provider returned empty IRN or signed QR")
		if attempts+1 >= maxAttempts {
			_ = s.markFailed(ctx, message.OrgID, message.BillID, err)
		}
		return err
	}

	return s.markGenerated(ctx, message.OrgID, message.BillID, result)
}

type generateIRNPayload struct {
	OrgID  string `json:"org_id"`
	BillID string `json:"bill_id"`
}

func (s *Service) qualifies(netMinor int64) bool {
	return s != nil && s.config.EInvoiceEnabled && netMinor >= s.config.IRNTurnoverThresholdMinor
}

func loadInvoiceForIRN(ctx context.Context, tx pgx.Tx, billID string) (Invoice, error) {
	var invoice Invoice
	var gstinBuyer *string
	var paidAt *time.Time
	var status string
	var irnStatus string
	if err := tx.QueryRow(ctx, `
		SELECT
			org_id::text,
			outlet_id::text,
			id::text,
			bill_number,
			net_minor,
			place_of_supply,
			gstin_buyer,
			paid_at,
			status,
			irn_status
		FROM bills
		WHERE id = $1::uuid
		FOR UPDATE
	`, billID).Scan(
		&invoice.OrgID,
		&invoice.OutletID,
		&invoice.BillID,
		&invoice.BillNumber,
		&invoice.NetMinor,
		&invoice.PlaceOfSupply,
		&gstinBuyer,
		&paidAt,
		&status,
		&irnStatus,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Invoice{}, fmt.Errorf("bill not found for gst IRN")
		}
		return Invoice{}, fmt.Errorf("load bill for gst IRN: %w", err)
	}
	if status != "PAID" {
		return Invoice{}, fmt.Errorf("bill is not paid")
	}
	if irnStatus == irnStatusGenerated {
		return Invoice{}, errIRNAlreadyGenerated
	}
	if paidAt != nil {
		invoice.PaidAt = *paidAt
	}
	if gstinBuyer != nil {
		invoice.GSTINBuyer = strings.TrimSpace(*gstinBuyer)
	}
	return invoice, nil
}

func (s *Service) markGenerated(ctx context.Context, orgID string, billID string, result IRNResult) error {
	return s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(txCtx, `
			UPDATE bills
			SET irn = $2,
				irn_qr = $3,
				irn_status = $4,
				irn_generated_at = $5,
				irn_failed_at = NULL,
				irn_last_error = NULL
			WHERE id = $1::uuid
		`, billID, strings.TrimSpace(result.IRN), strings.TrimSpace(result.SignedQR), irnStatusGenerated, s.currentTime())
		if err != nil {
			return fmt.Errorf("store generated gst IRN: %w", err)
		}
		return nil
	})
}

func (s *Service) markFailed(ctx context.Context, orgID string, billID string, cause error) error {
	return s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(txCtx, `
			UPDATE bills
			SET irn_status = $2,
				irn_failed_at = $3,
				irn_last_error = $4
			WHERE id = $1::uuid
		`, billID, irnStatusFailed, s.currentTime(), truncateError(cause))
		if err != nil {
			return fmt.Errorf("mark gst IRN failed: %w", err)
		}
		return nil
	})
}

func (s *Service) recordAttemptFailure(ctx context.Context, orgID string, billID string, cause error) error {
	return s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(txCtx, `
			UPDATE bills
			SET irn_last_error = $2
			WHERE id = $1::uuid
		`, billID, truncateError(cause))
		if err != nil {
			return fmt.Errorf("record gst IRN attempt failure: %w", err)
		}
		return nil
	})
}

func (s *Service) markNotApplicable(ctx context.Context, orgID string, billID string) error {
	return s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(txCtx, `
			UPDATE bills
			SET irn_status = $2,
				irn_requested_at = NULL,
				irn_failed_at = NULL,
				irn_last_error = NULL
			WHERE id = $1::uuid
			  AND irn_status <> $3
		`, billID, irnStatusNA, irnStatusGenerated)
		if err != nil {
			return fmt.Errorf("mark gst IRN not applicable: %w", err)
		}
		return nil
	})
}

func (s *Service) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func truncateError(cause error) string {
	if cause == nil {
		return ""
	}
	message := strings.TrimSpace(cause.Error())
	if len(message) <= 500 {
		return message
	}
	return message[:500]
}
