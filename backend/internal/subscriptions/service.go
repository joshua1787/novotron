// Package subscriptions owns Novotron's platform billing state.
package subscriptions

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
)

const (
	StatusActive   = "ACTIVE"
	StatusPastDue  = "PAST_DUE"
	StatusCanceled = "CANCELED"

	defaultPlanCode = "pilot"
	maxWebhookBytes = 1 << 20
)

var (
	ErrInvalidWebhook = errors.New("invalid subscription webhook")
	ErrUnknownEvent   = errors.New("unknown subscription event")
)

// Service applies platform subscription webhooks and exposes billing status.
type Service struct {
	database *db.DB
	provider string
	secret   string
	grace    time.Duration
	now      func() time.Time
}

// NewService creates a platform subscription service.
func NewService(database *db.DB, cfg config.SubscriptionConfig) *Service {
	graceDays := cfg.GraceDays
	if graceDays < 0 {
		graceDays = 0
	}
	provider := strings.TrimSpace(strings.ToLower(cfg.Provider))
	if provider == "" {
		provider = "stub"
	}

	return &Service{
		database: database,
		provider: provider,
		secret:   strings.TrimSpace(cfg.RazorpayWebhookSecret),
		grace:    time.Duration(graceDays) * 24 * time.Hour,
		now:      time.Now,
	}
}

func (s *Service) currentTime() time.Time {
	if s == nil || s.now == nil {
		return time.Now()
	}

	return s.now()
}

// WebhookEvent is the normalized event shape used by tests and stub provider.
type WebhookEvent struct {
	EventID                string `json:"event_id"`
	Type                   string `json:"type"`
	OrgID                  string `json:"org_id"`
	OutletID               string `json:"outlet_id"`
	ProviderSubscriptionID string `json:"provider_subscription_id"`
	PlanCode               string `json:"plan_code"`
	CurrentPeriodStart     string `json:"current_period_start"`
	CurrentPeriodEnd       string `json:"current_period_end"`
	OccurredAt             string `json:"occurred_at"`
}

// WebhookResponse describes the subscription state after applying an event.
type WebhookResponse struct {
	EventID                string     `json:"event_id"`
	OrgID                  string     `json:"org_id"`
	OutletID               string     `json:"outlet_id"`
	PlanCode               string     `json:"plan_code"`
	Status                 string     `json:"status"`
	Provider               string     `json:"provider"`
	ProviderSubscriptionID string     `json:"provider_subscription_id"`
	CurrentPeriodStart     time.Time  `json:"current_period_start"`
	CurrentPeriodEnd       time.Time  `json:"current_period_end"`
	GraceUntil             *time.Time `json:"grace_until,omitempty"`
	FailureCount           int        `json:"failure_count"`
	Duplicate              bool       `json:"duplicate"`
}

// OwnerAccessStatus tells the owner cockpit whether writes are allowed.
type OwnerAccessStatus struct {
	OrgID                string                 `json:"org_id"`
	CheckedAt            time.Time              `json:"checked_at"`
	OwnerCockpitReadOnly bool                   `json:"owner_cockpit_read_only"`
	Reason               string                 `json:"reason,omitempty"`
	Subscriptions        []SubscriptionSnapshot `json:"subscriptions"`
}

// SubscriptionSnapshot is the owner-visible subscription state for one outlet.
type SubscriptionSnapshot struct {
	OutletID           string     `json:"outlet_id"`
	PlanCode           string     `json:"plan_code"`
	Status             string     `json:"status"`
	CurrentPeriodStart time.Time  `json:"current_period_start"`
	CurrentPeriodEnd   time.Time  `json:"current_period_end"`
	GraceUntil         *time.Time `json:"grace_until,omitempty"`
}

type normalizedWebhook struct {
	EventID                string
	Type                   string
	OrgID                  string
	OutletID               string
	ProviderSubscriptionID string
	PlanCode               string
	CurrentPeriodStart     time.Time
	CurrentPeriodEnd       time.Time
	OccurredAt             time.Time
	StatusAfter            string
	RawPayload             []byte
}

// OwnerAccess returns the dunning state for an org without using tenant RLS.
func (s *Service) OwnerAccess(ctx context.Context, orgID string) (OwnerAccessStatus, error) {
	if s == nil || s.database == nil {
		return OwnerAccessStatus{}, fmt.Errorf("subscription service is not configured")
	}
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return OwnerAccessStatus{}, fmt.Errorf("org_id is required")
	}

	checkedAt := s.currentTime().UTC()
	status := OwnerAccessStatus{
		OrgID:         orgID,
		CheckedAt:     checkedAt,
		Subscriptions: []SubscriptionSnapshot{},
	}
	err := s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(txCtx, `
			SELECT
				outlet_id::text,
				plan_code,
				status,
				current_period_start,
				current_period_end,
				grace_until
			FROM platform_subscriptions
			WHERE org_id = $1::uuid
			ORDER BY outlet_id
		`, orgID)
		if err != nil {
			return fmt.Errorf("query owner subscription status: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var snapshot SubscriptionSnapshot
			if err := rows.Scan(
				&snapshot.OutletID,
				&snapshot.PlanCode,
				&snapshot.Status,
				&snapshot.CurrentPeriodStart,
				&snapshot.CurrentPeriodEnd,
				&snapshot.GraceUntil,
			); err != nil {
				return fmt.Errorf("scan owner subscription status: %w", err)
			}
			if subscriptionLocksOwnerWrites(snapshot, checkedAt) {
				status.OwnerCockpitReadOnly = true
				status.Reason = "subscription payment required"
			}
			status.Subscriptions = append(status.Subscriptions, snapshot)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read owner subscription status: %w", err)
		}

		return nil
	})
	if err != nil {
		return OwnerAccessStatus{}, err
	}

	return status, nil
}

// OwnerCockpitWriteGuard turns unsafe owner-cockpit requests read-only after grace.
func (s *Service) OwnerCockpitWriteGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSafeHTTPMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		principal, ok := auth.PrincipalFromContext(r.Context())
		if !ok {
			writeSubscriptionError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		status, err := s.OwnerAccess(r.Context(), principal.OrgID)
		if err != nil {
			writeSubscriptionError(w, http.StatusInternalServerError, "subscription status check failed")
			return
		}
		if status.OwnerCockpitReadOnly {
			w.Header().Set("X-Novotron-Owner-Cockpit", "read-only")
			writeSubscriptionJSON(w, http.StatusPaymentRequired, status)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// HandleGetStatus processes GET /v1/subscription/status.
func (s *Service) HandleGetStatus(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeSubscriptionError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	status, err := s.OwnerAccess(r.Context(), principal.OrgID)
	if err != nil {
		writeSubscriptionError(w, http.StatusInternalServerError, "subscription status check failed")
		return
	}

	writeSubscriptionJSON(w, http.StatusOK, status)
}

// ApplyWebhook updates a platform subscription from a normalized webhook.
func (s *Service) ApplyWebhook(ctx context.Context, event WebhookEvent) (WebhookResponse, error) {
	body, err := json.Marshal(event)
	if err != nil {
		return WebhookResponse{}, fmt.Errorf("marshal subscription webhook event: %w", err)
	}
	normalized, err := s.normalizeWebhook(event, body)
	if err != nil {
		return WebhookResponse{}, err
	}

	return s.applyNormalizedWebhook(ctx, normalized)
}

func subscriptionLocksOwnerWrites(snapshot SubscriptionSnapshot, checkedAt time.Time) bool {
	switch snapshot.Status {
	case StatusCanceled:
		return true
	case StatusPastDue:
		return snapshot.GraceUntil == nil || !checkedAt.Before(snapshot.GraceUntil.UTC())
	default:
		return false
	}
}

func isSafeHTTPMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// HandleWebhook processes POST /v1/subscriptions/webhook.
func (s *Service) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBytes+1))
	if err != nil {
		writeSubscriptionError(w, http.StatusBadRequest, "read webhook body failed")
		return
	}
	if len(body) > maxWebhookBytes {
		writeSubscriptionError(w, http.StatusRequestEntityTooLarge, "webhook body too large")
		return
	}
	if err := s.verifyWebhookSignature(body, r.Header.Get("X-Razorpay-Signature")); err != nil {
		writeSubscriptionError(w, http.StatusUnauthorized, err.Error())
		return
	}

	event, err := parseWebhookBody(body)
	if err != nil {
		writeSubscriptionError(w, http.StatusBadRequest, err.Error())
		return
	}
	normalized, err := s.normalizeWebhook(event, body)
	if err != nil {
		writeSubscriptionError(w, http.StatusBadRequest, err.Error())
		return
	}
	response, err := s.applyNormalizedWebhook(r.Context(), normalized)
	if err != nil {
		writeSubscriptionServiceError(w, err)
		return
	}

	writeSubscriptionJSON(w, http.StatusAccepted, response)
}

func (s *Service) normalizeWebhook(event WebhookEvent, rawPayload []byte) (normalizedWebhook, error) {
	if s == nil || s.database == nil {
		return normalizedWebhook{}, fmt.Errorf("subscription service is not configured")
	}

	event.EventID = strings.TrimSpace(event.EventID)
	event.Type = strings.TrimSpace(event.Type)
	event.OrgID = strings.TrimSpace(event.OrgID)
	event.OutletID = strings.TrimSpace(event.OutletID)
	event.ProviderSubscriptionID = strings.TrimSpace(event.ProviderSubscriptionID)
	event.PlanCode = strings.TrimSpace(event.PlanCode)
	if event.PlanCode == "" {
		event.PlanCode = defaultPlanCode
	}
	if event.EventID == "" {
		return normalizedWebhook{}, fmt.Errorf("%w: event_id", ErrInvalidWebhook)
	}
	if event.Type == "" {
		return normalizedWebhook{}, fmt.Errorf("%w: type", ErrInvalidWebhook)
	}
	if event.OrgID == "" {
		return normalizedWebhook{}, fmt.Errorf("%w: org_id", ErrInvalidWebhook)
	}
	if event.OutletID == "" {
		return normalizedWebhook{}, fmt.Errorf("%w: outlet_id", ErrInvalidWebhook)
	}
	if event.ProviderSubscriptionID == "" {
		return normalizedWebhook{}, fmt.Errorf("%w: provider_subscription_id", ErrInvalidWebhook)
	}

	periodStart, err := parseWebhookTime(event.CurrentPeriodStart)
	if err != nil {
		return normalizedWebhook{}, fmt.Errorf("%w: current_period_start", ErrInvalidWebhook)
	}
	periodEnd, err := parseWebhookTime(event.CurrentPeriodEnd)
	if err != nil {
		return normalizedWebhook{}, fmt.Errorf("%w: current_period_end", ErrInvalidWebhook)
	}
	if !periodEnd.After(periodStart) {
		return normalizedWebhook{}, fmt.Errorf("%w: current period order", ErrInvalidWebhook)
	}
	occurredAt, err := parseOptionalWebhookTime(event.OccurredAt, s.currentTime())
	if err != nil {
		return normalizedWebhook{}, fmt.Errorf("%w: occurred_at", ErrInvalidWebhook)
	}
	statusAfter, err := statusForEventType(event.Type)
	if err != nil {
		return normalizedWebhook{}, err
	}

	return normalizedWebhook{
		EventID:                event.EventID,
		Type:                   event.Type,
		OrgID:                  event.OrgID,
		OutletID:               event.OutletID,
		ProviderSubscriptionID: event.ProviderSubscriptionID,
		PlanCode:               event.PlanCode,
		CurrentPeriodStart:     periodStart,
		CurrentPeriodEnd:       periodEnd,
		OccurredAt:             occurredAt,
		StatusAfter:            statusAfter,
		RawPayload:             append([]byte(nil), rawPayload...),
	}, nil
}

func (s *Service) applyNormalizedWebhook(ctx context.Context, event normalizedWebhook) (WebhookResponse, error) {
	var response WebhookResponse
	err := s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		inserted, err := insertSubscriptionEvent(txCtx, tx, s.provider, event)
		if err != nil {
			return err
		}
		if !inserted {
			loaded, loadErr := loadSubscriptionByProviderID(txCtx, tx, s.provider, event.ProviderSubscriptionID)
			if loadErr != nil {
				return loadErr
			}
			loaded.EventID = event.EventID
			loaded.Duplicate = true
			response = loaded
			return nil
		}

		updated, err := upsertSubscriptionFromEvent(txCtx, tx, s.provider, s.grace, event)
		if err != nil {
			return err
		}
		updated.EventID = event.EventID
		response = updated
		return nil
	})
	if err != nil {
		return WebhookResponse{}, err
	}

	return response, nil
}

func insertSubscriptionEvent(ctx context.Context, tx pgx.Tx, provider string, event normalizedWebhook) (bool, error) {
	var inserted bool
	err := tx.QueryRow(ctx, `
		INSERT INTO platform_subscription_events (
			provider,
			provider_event_id,
			provider_subscription_id,
			org_id,
			outlet_id,
			event_type,
			status_after,
			payload,
			occurred_at
		)
		VALUES (
			$1, $2, $3, $4::uuid, $5::uuid,
			$6, $7, $8::jsonb, $9
		)
		ON CONFLICT (provider, provider_event_id) DO NOTHING
		RETURNING true
	`, provider, event.EventID, event.ProviderSubscriptionID, event.OrgID, event.OutletID, event.Type, event.StatusAfter, event.RawPayload, event.OccurredAt).Scan(&inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record subscription webhook event: %w", err)
	}

	return inserted, nil
}

func upsertSubscriptionFromEvent(ctx context.Context, tx pgx.Tx, provider string, grace time.Duration, event normalizedWebhook) (WebhookResponse, error) {
	graceUntil := (*time.Time)(nil)
	if event.StatusAfter == StatusPastDue {
		value := event.OccurredAt.Add(grace)
		graceUntil = &value
	}
	isFailure := event.StatusAfter == StatusPastDue

	var response WebhookResponse
	err := tx.QueryRow(ctx, `
		INSERT INTO platform_subscriptions (
			org_id,
			outlet_id,
			plan_code,
			status,
			provider,
			provider_subscription_id,
			current_period_start,
			current_period_end,
			grace_until,
			latest_payment_at,
			last_failure_at,
			failure_count
		)
		VALUES (
			$1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8,
			$9,
			CASE WHEN $10::boolean THEN NULL ELSE $11::timestamptz END,
			CASE WHEN $10::boolean THEN $11::timestamptz ELSE NULL END,
			CASE WHEN $10::boolean THEN 1 ELSE 0 END
		)
		ON CONFLICT (org_id, outlet_id)
		DO UPDATE SET
			plan_code = EXCLUDED.plan_code,
			status = EXCLUDED.status,
			provider = EXCLUDED.provider,
			provider_subscription_id = EXCLUDED.provider_subscription_id,
			current_period_start = EXCLUDED.current_period_start,
			current_period_end = EXCLUDED.current_period_end,
			grace_until = EXCLUDED.grace_until,
			latest_payment_at = CASE WHEN $10::boolean THEN platform_subscriptions.latest_payment_at ELSE $11::timestamptz END,
			last_failure_at = CASE WHEN $10::boolean THEN $11::timestamptz ELSE NULL END,
			failure_count = CASE WHEN $10::boolean THEN platform_subscriptions.failure_count + 1 ELSE 0 END,
			updated_at = now()
		RETURNING
			org_id::text,
			outlet_id::text,
			plan_code,
			status,
			provider,
			provider_subscription_id,
			current_period_start,
			current_period_end,
			grace_until,
			failure_count
	`, event.OrgID, event.OutletID, event.PlanCode, event.StatusAfter, provider, event.ProviderSubscriptionID, event.CurrentPeriodStart, event.CurrentPeriodEnd, graceUntil, isFailure, event.OccurredAt).Scan(
		&response.OrgID,
		&response.OutletID,
		&response.PlanCode,
		&response.Status,
		&response.Provider,
		&response.ProviderSubscriptionID,
		&response.CurrentPeriodStart,
		&response.CurrentPeriodEnd,
		&response.GraceUntil,
		&response.FailureCount,
	)
	if err != nil {
		return WebhookResponse{}, fmt.Errorf("upsert platform subscription: %w", err)
	}

	return response, nil
}

func loadSubscriptionByProviderID(ctx context.Context, tx pgx.Tx, provider string, providerSubscriptionID string) (WebhookResponse, error) {
	var response WebhookResponse
	err := tx.QueryRow(ctx, `
		SELECT
			org_id::text,
			outlet_id::text,
			plan_code,
			status,
			provider,
			provider_subscription_id,
			current_period_start,
			current_period_end,
			grace_until,
			failure_count
		FROM platform_subscriptions
		WHERE provider = $1
		  AND provider_subscription_id = $2
	`, provider, providerSubscriptionID).Scan(
		&response.OrgID,
		&response.OutletID,
		&response.PlanCode,
		&response.Status,
		&response.Provider,
		&response.ProviderSubscriptionID,
		&response.CurrentPeriodStart,
		&response.CurrentPeriodEnd,
		&response.GraceUntil,
		&response.FailureCount,
	)
	if err != nil {
		return WebhookResponse{}, fmt.Errorf("load existing platform subscription: %w", err)
	}

	return response, nil
}

func parseWebhookBody(body []byte) (WebhookEvent, error) {
	var event WebhookEvent
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&event); err == nil {
		return event, nil
	}

	// Minimal Razorpay subscription webhook support. Store org/outlet/plan in subscription notes.
	var razorpay struct {
		Event     string `json:"event"`
		CreatedAt int64  `json:"created_at"`
		Payload   struct {
			Subscription struct {
				Entity struct {
					ID           string         `json:"id"`
					CurrentStart int64          `json:"current_start"`
					CurrentEnd   int64          `json:"current_end"`
					Notes        map[string]any `json:"notes"`
				} `json:"entity"`
			} `json:"subscription"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &razorpay); err != nil {
		return WebhookEvent{}, fmt.Errorf("%w: JSON body", ErrInvalidWebhook)
	}
	if strings.TrimSpace(razorpay.Event) == "" {
		return WebhookEvent{}, fmt.Errorf("%w: event", ErrInvalidWebhook)
	}
	notes := razorpay.Payload.Subscription.Entity.Notes
	event = WebhookEvent{
		EventID:                stringFromNotes(notes, "event_id"),
		Type:                   razorpay.Event,
		OrgID:                  stringFromNotes(notes, "org_id"),
		OutletID:               stringFromNotes(notes, "outlet_id"),
		ProviderSubscriptionID: razorpay.Payload.Subscription.Entity.ID,
		PlanCode:               stringFromNotes(notes, "plan_code"),
		CurrentPeriodStart:     unixTimeString(razorpay.Payload.Subscription.Entity.CurrentStart),
		CurrentPeriodEnd:       unixTimeString(razorpay.Payload.Subscription.Entity.CurrentEnd),
		OccurredAt:             unixTimeString(razorpay.CreatedAt),
	}
	if event.EventID == "" {
		event.EventID = razorpay.Event + ":" + event.ProviderSubscriptionID + ":" + event.OccurredAt
	}

	return event, nil
}

func (s *Service) verifyWebhookSignature(body []byte, signature string) error {
	if s == nil || s.secret == "" {
		return nil
	}
	signature = strings.TrimSpace(signature)
	if signature == "" {
		return fmt.Errorf("%w: missing Razorpay signature", ErrInvalidWebhook)
	}

	mac := hmac.New(sha256.New, []byte(s.secret))
	_, _ = mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return fmt.Errorf("%w: invalid Razorpay signature", ErrInvalidWebhook)
	}

	return nil
}

func statusForEventType(eventType string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(eventType)) {
	case "subscription.payment_succeeded", "subscription.charged", "subscription.activated", "subscription.authenticated", "invoice.paid", "payment.captured", "payment_success":
		return StatusActive, nil
	case "subscription.payment_failed", "subscription.pending", "subscription.halted", "invoice.failed", "payment.failed", "payment_failure":
		return StatusPastDue, nil
	case "subscription.cancelled", "subscription.canceled":
		return StatusCanceled, nil
	default:
		return "", fmt.Errorf("%w: %s", ErrUnknownEvent, eventType)
	}
}

func parseWebhookTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, fmt.Errorf("missing time")
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, nil
	}
	if parsed, err := time.Parse(time.DateOnly, value); err == nil {
		return parsed, nil
	}

	return time.Time{}, fmt.Errorf("time must be RFC3339 or YYYY-MM-DD")
}

func parseOptionalWebhookTime(value string, fallback time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback, nil
	}

	return parseWebhookTime(value)
}

func stringFromNotes(notes map[string]any, key string) string {
	value, ok := notes[key]
	if !ok {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

func unixTimeString(value int64) string {
	if value <= 0 {
		return ""
	}

	return time.Unix(value, 0).UTC().Format(time.RFC3339)
}

func writeSubscriptionServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidWebhook), errors.Is(err, ErrUnknownEvent):
		writeSubscriptionError(w, http.StatusBadRequest, err.Error())
	default:
		writeSubscriptionError(w, http.StatusInternalServerError, "subscription webhook failed")
	}
}

func writeSubscriptionError(w http.ResponseWriter, status int, message string) {
	writeSubscriptionJSON(w, status, map[string]string{"error": message})
}

func writeSubscriptionJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
