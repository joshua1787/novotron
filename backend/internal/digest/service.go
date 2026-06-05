// Package digest builds the owner-facing daily business summary.
package digest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

const (
	// SnapshotJobKind is handled by the worker to persist a digest for later delivery.
	SnapshotJobKind = "digest.snapshot_daily"

	maxDigestAlerts = 7
)

var (
	// ErrInvalidDigestRequest means an API or worker request cannot be normalized safely.
	ErrInvalidDigestRequest = errors.New("invalid digest request")
	// ErrDigestNotFound means the requested outlet or digest scope is not visible.
	ErrDigestNotFound = errors.New("digest not found")
)

// Service builds daily digests from tenant-scoped projections.
type Service struct {
	database *db.DB
	notifier DigestNotifier
}

// NewService creates a daily digest service backed by the app database role.
func NewService(database *db.DB) *Service {
	return &Service{database: database}
}

// DigestNotifier enqueues side effects for persisted daily digests inside the same transaction.
type DigestNotifier interface {
	EnqueueDigest(context.Context, pgx.Tx, string) error
}

// NewServiceWithNotifier creates a digest service that enqueues digest delivery jobs.
func NewServiceWithNotifier(database *db.DB, notifier DigestNotifier) *Service {
	return &Service{database: database, notifier: notifier}
}

// BuildRequest selects the digest business date and outlet scope.
type BuildRequest struct {
	Date     string
	OutletID string
}

// SnapshotPayload is the worker job payload for persisted daily digests.
type SnapshotPayload struct {
	OrgID    string `json:"org_id"`
	OutletID string `json:"outlet_id"`
	Date     string `json:"date"`
}

// DigestResponse matches the legacy owner digest field structure.
type DigestResponse struct {
	OutletName        string           `json:"outlet_name"`
	BusinessDate      string           `json:"business_date"`
	NetSales          int64            `json:"net_sales"`
	BillsCount        int64            `json:"bills_count"`
	PaymentMix        map[string]int64 `json:"payment_mix"`
	DiscountValue     int64            `json:"discount_value"`
	CancellationValue int64            `json:"cancellation_value"`
	PostPaymentEdits  int64            `json:"post_payment_edits"`
	TotalValueAtRisk  int64            `json:"total_value_at_risk"`
	Alerts            []AlertDigest    `json:"alerts"`
}

// AlertDigest is the compact alert projection embedded in the owner digest.
type AlertDigest struct {
	AlertID     string `json:"alert_id"`
	Title       string `json:"title"`
	Severity    string `json:"severity"`
	ValueAtRisk int64  `json:"value_at_risk"`
	ShortReason string `json:"short_reason"`
	DeepLink    string `json:"deep_link"`
}

type normalizedBuildRequest struct {
	Date     time.Time
	OutletID string
}

type outletScope struct {
	Name      string
	OutletID  string
	Aggregate bool
}

// Build creates a digest for an owner principal.
func (s *Service) Build(ctx context.Context, principal auth.Principal, request BuildRequest) (DigestResponse, error) {
	if strings.TrimSpace(principal.OrgID) == "" {
		return DigestResponse{}, fmt.Errorf("%w: principal", ErrInvalidDigestRequest)
	}

	return s.BuildForOrg(ctx, principal.OrgID, request)
}

// BuildForOrg creates a digest for a tenant org. Workers use this with explicit payload org_id.
func (s *Service) BuildForOrg(ctx context.Context, orgID string, request BuildRequest) (DigestResponse, error) {
	if s == nil || s.database == nil {
		return DigestResponse{}, fmt.Errorf("digest service is not configured")
	}
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return DigestResponse{}, fmt.Errorf("%w: org_id", ErrInvalidDigestRequest)
	}
	normalized, err := normalizeBuildRequest(request)
	if err != nil {
		return DigestResponse{}, err
	}

	var response DigestResponse
	err = s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		scope, scopeErr := loadOutletScope(txCtx, tx, normalized.OutletID)
		if scopeErr != nil {
			return scopeErr
		}
		summary, summaryErr := loadBillingSummary(txCtx, tx, normalized, scope)
		if summaryErr != nil {
			return summaryErr
		}
		alerts, alertsErr := loadDigestAlerts(txCtx, tx, normalized, scope)
		if alertsErr != nil {
			return alertsErr
		}

		response = DigestResponse{
			OutletName:        scope.Name,
			BusinessDate:      normalized.Date.Format(time.DateOnly),
			NetSales:          roundMinorToRupees(summary.NetSalesMinor),
			BillsCount:        summary.BillsCount,
			PaymentMix:        paymentMixToRupees(summary.PaymentMixMinor),
			DiscountValue:     roundMinorToRupees(summary.DiscountMinor),
			CancellationValue: roundMinorToRupees(summary.CancellationMinor),
			PostPaymentEdits:  summary.PostPaymentEdits,
			Alerts:            alerts,
		}
		for _, alert := range response.Alerts {
			response.TotalValueAtRisk += alert.ValueAtRisk
		}

		return nil
	})
	if err != nil {
		return DigestResponse{}, err
	}

	return response, nil
}

// HandleSnapshotJob builds and stores one outlet daily digest.
func (s *Service) HandleSnapshotJob(ctx context.Context, payload []byte) error {
	var request SnapshotPayload
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &request); err != nil {
			return fmt.Errorf("%w: invalid snapshot payload", ErrInvalidDigestRequest)
		}
	}
	request.OrgID = strings.TrimSpace(request.OrgID)
	request.OutletID = strings.TrimSpace(request.OutletID)
	request.Date = strings.TrimSpace(request.Date)
	if request.OrgID == "" {
		return fmt.Errorf("%w: org_id", ErrInvalidDigestRequest)
	}
	if request.OutletID == "" {
		return fmt.Errorf("%w: outlet_id", ErrInvalidDigestRequest)
	}

	digest, err := s.BuildForOrg(ctx, request.OrgID, BuildRequest{
		Date:     request.Date,
		OutletID: request.OutletID,
	})
	if err != nil {
		return err
	}
	body, err := json.Marshal(digest)
	if err != nil {
		return fmt.Errorf("marshal digest snapshot: %w", err)
	}

	normalized, err := normalizeBuildRequest(BuildRequest{Date: request.Date, OutletID: request.OutletID})
	if err != nil {
		return err
	}
	return s.database.Tx(db.ContextWithTenant(ctx, request.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		var digestID string
		err := tx.QueryRow(txCtx, `
			INSERT INTO daily_digests (
				org_id,
				outlet_id,
				business_date,
				digest
			)
			VALUES (
				current_setting('app.current_org', true)::uuid,
				$1::uuid,
				$2::date,
				$3::jsonb
			)
			ON CONFLICT (org_id, outlet_id, business_date)
			DO UPDATE SET
				digest = EXCLUDED.digest,
				updated_at = now()
			RETURNING id::text
		`, normalized.OutletID, normalized.Date.Format(time.DateOnly), body).Scan(&digestID)
		if err != nil {
			return fmt.Errorf("upsert digest snapshot: %w", err)
		}
		if s.notifier != nil {
			if err := s.notifier.EnqueueDigest(txCtx, tx, digestID); err != nil {
				return err
			}
		}

		return nil
	})
}

// HandleGetDigest processes GET /v1/digest?date=YYYY-MM-DD.
func (s *Service) HandleGetDigest(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeDigestError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	response, err := s.Build(r.Context(), principal, BuildRequest{
		Date:     r.URL.Query().Get("date"),
		OutletID: r.URL.Query().Get("outlet_id"),
	})
	if err != nil {
		writeDigestReadError(w, err)
		return
	}

	writeDigestJSON(w, http.StatusOK, response)
}

func normalizeBuildRequest(request BuildRequest) (normalizedBuildRequest, error) {
	request.Date = strings.TrimSpace(request.Date)
	if request.Date == "" {
		return normalizedBuildRequest{}, fmt.Errorf("%w: date", ErrInvalidDigestRequest)
	}
	day, err := time.Parse(time.DateOnly, request.Date)
	if err != nil {
		return normalizedBuildRequest{}, fmt.Errorf("%w: date", ErrInvalidDigestRequest)
	}

	outletID := strings.TrimSpace(strings.ToLower(request.OutletID))
	if outletID != "" {
		normalizedOutletID, uuidErr := requireDigestUUID(outletID)
		if uuidErr != nil {
			return normalizedBuildRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidDigestRequest)
		}
		outletID = normalizedOutletID
	}

	return normalizedBuildRequest{
		Date:     day,
		OutletID: outletID,
	}, nil
}

func loadOutletScope(ctx context.Context, tx pgx.Tx, outletID string) (outletScope, error) {
	if outletID != "" {
		var scope outletScope
		if err := tx.QueryRow(ctx, `
			SELECT id::text, name
			FROM outlets
			WHERE id = $1::uuid
		`, outletID).Scan(&scope.OutletID, &scope.Name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return outletScope{}, ErrDigestNotFound
			}
			return outletScope{}, fmt.Errorf("load digest outlet: %w", err)
		}

		return scope, nil
	}

	rows, err := tx.Query(ctx, `
		SELECT id::text, name
		FROM outlets
		ORDER BY name ASC, id ASC
	`)
	if err != nil {
		return outletScope{}, fmt.Errorf("list digest outlets: %w", err)
	}
	defer rows.Close()

	outlets := []outletScope{}
	for rows.Next() {
		var scope outletScope
		if err := rows.Scan(&scope.OutletID, &scope.Name); err != nil {
			return outletScope{}, fmt.Errorf("scan digest outlet: %w", err)
		}
		outlets = append(outlets, scope)
	}
	if err := rows.Err(); err != nil {
		return outletScope{}, fmt.Errorf("iterate digest outlets: %w", err)
	}
	if len(outlets) == 0 {
		return outletScope{}, ErrDigestNotFound
	}
	if len(outlets) == 1 {
		return outlets[0], nil
	}

	return outletScope{Name: "All outlets", Aggregate: true}, nil
}

type billingSummary struct {
	NetSalesMinor     int64
	BillsCount        int64
	PaymentMixMinor   map[string]int64
	DiscountMinor     int64
	CancellationMinor int64
	PostPaymentEdits  int64
}

func loadBillingSummary(ctx context.Context, tx pgx.Tx, request normalizedBuildRequest, scope outletScope) (billingSummary, error) {
	from := request.Date
	to := request.Date.AddDate(0, 0, 1)
	where := []string{"created_at >= $1", "created_at < $2"}
	args := []any{from, to}
	if !scope.Aggregate {
		args = append(args, scope.OutletID)
		where = append(where, fmt.Sprintf("outlet_id = $%d::uuid", len(args)))
	}
	whereSQL := strings.Join(where, " AND ")

	var summary billingSummary
	summary.PaymentMixMinor = map[string]int64{}
	query := fmt.Sprintf(`
		SELECT
			COALESCE(SUM(net_minor) FILTER (WHERE status = 'PAID'), 0)::bigint,
			COUNT(*) FILTER (WHERE status = 'PAID')::bigint,
			COALESCE(SUM(discount_minor) FILTER (WHERE status = 'PAID'), 0)::bigint,
			COALESCE(SUM(value_before_minor) FILTER (WHERE status = 'CANCELLED'), 0)::bigint,
			COUNT(*) FILTER (WHERE edited_after_payment = true)::bigint
		FROM bills
		WHERE %s
	`, whereSQL)
	if err := tx.QueryRow(ctx, query, args...).Scan(
		&summary.NetSalesMinor,
		&summary.BillsCount,
		&summary.DiscountMinor,
		&summary.CancellationMinor,
		&summary.PostPaymentEdits,
	); err != nil {
		return billingSummary{}, fmt.Errorf("load digest billing summary: %w", err)
	}

	query = fmt.Sprintf(`
		SELECT COALESCE(NULLIF(lower(payment_mode), ''), 'other') AS mode,
		       COALESCE(SUM(net_minor), 0)::bigint
		FROM bills
		WHERE %s
		  AND status = 'PAID'
		GROUP BY mode
		ORDER BY mode ASC
	`, whereSQL)
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return billingSummary{}, fmt.Errorf("load digest payment mix: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var mode string
		var valueMinor int64
		if err := rows.Scan(&mode, &valueMinor); err != nil {
			return billingSummary{}, fmt.Errorf("scan digest payment mix: %w", err)
		}
		summary.PaymentMixMinor[mode] = valueMinor
	}
	if err := rows.Err(); err != nil {
		return billingSummary{}, fmt.Errorf("iterate digest payment mix: %w", err)
	}

	return summary, nil
}

func loadDigestAlerts(ctx context.Context, tx pgx.Tx, request normalizedBuildRequest, scope outletScope) ([]AlertDigest, error) {
	from := request.Date
	to := request.Date.AddDate(0, 0, 1)
	where := []string{"created_at >= $1", "created_at < $2"}
	args := []any{from, to}
	if !scope.Aggregate {
		args = append(args, scope.OutletID)
		where = append(where, fmt.Sprintf("outlet_id = $%d::uuid", len(args)))
	}
	args = append(args, maxDigestAlerts)
	query := fmt.Sprintf(`
		SELECT
			id::text,
			rule_key,
			severity,
			summary_text,
			evidence
		FROM alerts
		WHERE %s
		ORDER BY
			CASE lower(severity)
				WHEN 'critical' THEN 5
				WHEN 'high' THEN 4
				WHEN 'medium' THEN 3
				WHEN 'low' THEN 2
				ELSE 1
			END DESC,
			created_at DESC,
			id DESC
		LIMIT $%d
	`, strings.Join(where, " AND "), len(args))

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("load digest alerts: %w", err)
	}
	defer rows.Close()

	alerts := []AlertDigest{}
	for rows.Next() {
		var alertID string
		var ruleKey string
		var severity string
		var summaryText pgtype.Text
		var evidence json.RawMessage
		if err := rows.Scan(&alertID, &ruleKey, &severity, &summaryText, &evidence); err != nil {
			return nil, fmt.Errorf("scan digest alert: %w", err)
		}

		shortReason := ""
		if summaryText.Valid {
			shortReason = summaryText.String
		}
		alert := AlertDigest{
			AlertID:     alertID,
			Title:       digestAlertTitle(ruleKey, evidence),
			Severity:    severity,
			ValueAtRisk: digestAlertValueAtRisk(evidence),
			ShortReason: digestAlertShortReason(shortReason, evidence),
			DeepLink:    "/alerts/" + alertID,
		}
		alerts = append(alerts, alert)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate digest alerts: %w", err)
	}

	return alerts, nil
}

func digestAlertTitle(ruleKey string, evidence json.RawMessage) string {
	object := evidenceObject(evidence)
	if title, ok := nonEmptyString(object["title"]); ok {
		return title
	}

	return humanizeRuleKey(ruleKey)
}

func digestAlertShortReason(summaryText string, evidence json.RawMessage) string {
	if strings.TrimSpace(summaryText) != "" {
		return strings.TrimSpace(summaryText)
	}
	object := evidenceObject(evidence)
	for _, key := range []string{"short_reason", "summary", "reason"} {
		if value, ok := nonEmptyString(object[key]); ok {
			return value
		}
	}

	return "Review the alert evidence."
}

func digestAlertValueAtRisk(evidence json.RawMessage) int64 {
	object := evidenceObject(evidence)
	for _, key := range []string{"value_at_risk_minor", "estimated_value_at_risk_minor"} {
		if value, ok := numericEvidenceValue(object[key]); ok {
			return roundMinorToRupees(int64(math.Round(value)))
		}
	}
	for _, key := range []string{"value_at_risk", "estimated_value_at_risk"} {
		if value, ok := numericEvidenceValue(object[key]); ok {
			return int64(math.Round(value))
		}
	}

	return 0
}

func evidenceObject(evidence json.RawMessage) map[string]any {
	var object map[string]any
	if len(evidence) == 0 || json.Unmarshal(evidence, &object) != nil {
		return map[string]any{}
	}

	return object
}

func numericEvidenceValue(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	case json.Number:
		parsed, err := number.Float64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func nonEmptyString(value any) (string, bool) {
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}

	return text, true
}

func humanizeRuleKey(ruleKey string) string {
	parts := strings.Fields(strings.ReplaceAll(strings.TrimSpace(ruleKey), "_", " "))
	for index, part := range parts {
		if part == "" {
			continue
		}
		parts[index] = strings.ToUpper(part[:1]) + part[1:]
	}
	if len(parts) == 0 {
		return "Alert"
	}

	return strings.Join(parts, " ")
}

func paymentMixToRupees(values map[string]int64) map[string]int64 {
	out := map[string]int64{}
	for key, value := range values {
		out[key] = roundMinorToRupees(value)
	}

	return out
}

func roundMinorToRupees(value int64) int64 {
	if value >= 0 {
		return (value + 50) / 100
	}

	return (value - 50) / 100
}

func requireDigestUUID(value string) (string, error) {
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
			if char < '0' || char > '9' && (char < 'a' || char > 'f') {
				return "", fmt.Errorf("uuid hex")
			}
		}
	}

	return value, nil
}

func writeDigestReadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrDigestNotFound):
		writeDigestError(w, http.StatusNotFound, "digest not found")
	case errors.Is(err, ErrInvalidDigestRequest):
		writeDigestError(w, http.StatusBadRequest, "invalid digest request")
	default:
		writeDigestError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeDigestError(w http.ResponseWriter, status int, message string) {
	writeDigestJSON(w, status, map[string]string{"error": message})
}

func writeDigestJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write digest json response", "error", err)
	}
}
