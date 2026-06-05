package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/db"
)

// Config controls enqueue-time routing decisions.
type Config struct {
	NtfyTopic       string
	DigestEmailTo   string
	WhatsAppEnabled bool
}

// Service enqueues and delivers durable notification rows.
type Service struct {
	database *db.DB
	config   Config
	channels map[string]Channel
}

// NewService creates a notification service backed by the app database role.
func NewService(database *db.DB, config Config, channels map[string]Channel) *Service {
	copied := map[string]Channel{}
	for key, channel := range channels {
		if strings.TrimSpace(key) != "" && channel != nil {
			copied[strings.ToUpper(strings.TrimSpace(key))] = channel
		}
	}
	return &Service{database: database, config: config, channels: copied}
}

// EnqueueAlert creates the default free ntfy notification for one alert.
func (s *Service) EnqueueAlert(ctx context.Context, tx pgx.Tx, alertID string) error {
	if s == nil {
		return nil
	}
	if tx == nil {
		return fmt.Errorf("notification enqueue transaction is nil")
	}
	alertID = strings.TrimSpace(alertID)
	if alertID == "" {
		return fmt.Errorf("alert notification id is required")
	}

	var alert alertDeliverySource
	if err := tx.QueryRow(ctx, `
		SELECT
			org_id::text,
			id::text,
			outlet_id::text,
			rule_key,
			severity,
			COALESCE(summary_text, ''),
			evidence
		FROM alerts
		WHERE id = $1::uuid
	`, alertID).Scan(
		&alert.OrgID,
		&alert.AlertID,
		&alert.OutletID,
		&alert.RuleKey,
		&alert.Severity,
		&alert.SummaryText,
		&alert.Evidence,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("alert notification source not found")
		}
		return fmt.Errorf("load alert notification source: %w", err)
	}

	subject := strings.TrimSpace(alert.SummaryText)
	if subject == "" {
		subject = fmt.Sprintf("%s alert", strings.ToLower(alert.Severity))
	}
	body := fmt.Sprintf("%s\nRule: %s\nOutlet: %s\nAlert: %s", subject, alert.RuleKey, alert.OutletID, alert.AlertID)
	payload := map[string]any{
		"alert_id":  alert.AlertID,
		"outlet_id": alert.OutletID,
		"rule_key":  alert.RuleKey,
		"severity":  alert.Severity,
		"evidence":  alert.Evidence,
	}

	deliveryID, inserted, err := s.upsertDelivery(ctx, tx, deliveryUpsert{
		OrgID:         alert.OrgID,
		Channel:       ChannelNtfy,
		Kind:          KindAlert,
		Target:        s.config.NtfyTopic,
		Subject:       subject,
		Body:          body,
		Payload:       payload,
		SourceAlertID: alert.AlertID,
	})
	if err != nil {
		return err
	}
	if inserted {
		if err := enqueueDeliveryJob(ctx, tx, alert.OrgID, deliveryID); err != nil {
			return err
		}
	}

	target, ok, err := s.whatsAppRoute(ctx, tx, alert)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}

	whatsAppID, inserted, err := s.upsertDelivery(ctx, tx, deliveryUpsert{
		OrgID:         alert.OrgID,
		Channel:       ChannelWhatsApp,
		Kind:          KindAlert,
		Target:        target,
		Subject:       "Critical Novotron alert: " + subject,
		Body:          body,
		Payload:       payload,
		SourceAlertID: alert.AlertID,
	})
	if err != nil {
		return err
	}
	if inserted {
		return enqueueDeliveryJob(ctx, tx, alert.OrgID, whatsAppID)
	}
	return nil
}

// EnqueueDigest creates the default free SMTP delivery for one daily digest.
func (s *Service) EnqueueDigest(ctx context.Context, tx pgx.Tx, digestID string) error {
	if s == nil {
		return nil
	}
	if tx == nil {
		return fmt.Errorf("notification enqueue transaction is nil")
	}
	digestID = strings.TrimSpace(digestID)
	if digestID == "" {
		return fmt.Errorf("digest notification id is required")
	}

	var digest digestDeliverySource
	if err := tx.QueryRow(ctx, `
		SELECT
			dd.org_id::text,
			dd.id::text,
			dd.outlet_id::text,
			o.name,
			dd.business_date::text,
			dd.digest
		FROM daily_digests dd
		JOIN outlets o
		  ON o.org_id = dd.org_id
		 AND o.id = dd.outlet_id
		WHERE dd.id = $1::uuid
	`, digestID).Scan(
		&digest.OrgID,
		&digest.DigestID,
		&digest.OutletID,
		&digest.OutletName,
		&digest.BusinessDate,
		&digest.Digest,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("digest notification source not found")
		}
		return fmt.Errorf("load digest notification source: %w", err)
	}

	target, err := s.digestTarget(ctx, tx)
	if err != nil {
		return err
	}
	subject := fmt.Sprintf("Novotron daily digest: %s %s", digest.OutletName, digest.BusinessDate)
	body := fmt.Sprintf("Daily digest for %s on %s\n\n%s", digest.OutletName, digest.BusinessDate, digest.Digest)
	payload := map[string]any{
		"digest_id":     digest.DigestID,
		"outlet_id":     digest.OutletID,
		"business_date": digest.BusinessDate,
		"digest":        digest.Digest,
	}

	deliveryID, inserted, err := s.upsertDelivery(ctx, tx, deliveryUpsert{
		OrgID:          digest.OrgID,
		Channel:        ChannelEmail,
		Kind:           KindDigest,
		Target:         target,
		Subject:        subject,
		Body:           body,
		Payload:        payload,
		SourceDigestID: digest.DigestID,
	})
	if err != nil {
		return err
	}
	if inserted {
		return enqueueDeliveryJob(ctx, tx, digest.OrgID, deliveryID)
	}
	return nil
}

// HandleDeliveryJob sends one pending notification and records its status.
func (s *Service) HandleDeliveryJob(ctx context.Context, payload []byte) error {
	if s == nil || s.database == nil {
		return fmt.Errorf("notification service is not configured")
	}
	var message deliverPayload
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode notification delivery payload: %w", err)
	}
	message.OrgID = strings.TrimSpace(message.OrgID)
	message.DeliveryID = strings.TrimSpace(message.DeliveryID)
	if message.OrgID == "" {
		return fmt.Errorf("notification delivery org_id is required")
	}
	if message.DeliveryID == "" {
		return fmt.Errorf("notification delivery id is required")
	}

	var delivery deliveryRow
	if err := s.database.Tx(db.ContextWithTenant(ctx, message.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		loaded, err := loadDeliveryForUpdate(txCtx, tx, message.DeliveryID)
		if err != nil {
			return err
		}
		delivery = loaded
		return nil
	}); err != nil {
		return err
	}
	if delivery.Status == "SENT" {
		return nil
	}

	channel := s.channels[delivery.Channel]
	if channel == nil {
		return fmt.Errorf("notification channel %s is not configured", delivery.Channel)
	}
	if err := channel.Send(ctx, Message{
		Target:  delivery.Target,
		Subject: delivery.Subject,
		Body:    delivery.Body,
		Payload: delivery.Payload,
	}); err != nil {
		_ = s.recordFailure(ctx, message.OrgID, message.DeliveryID, err)
		return err
	}

	return s.recordSent(ctx, message.OrgID, message.DeliveryID)
}

func (s *Service) digestTarget(ctx context.Context, tx pgx.Tx) (string, error) {
	var email string
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(email, '')
		FROM users
		WHERE role = 'OWNER'
		  AND status = 'ACTIVE'
		  AND COALESCE(email, '') <> ''
		ORDER BY created_at ASC, id ASC
		LIMIT 1
	`).Scan(&email)
	if err == nil && strings.TrimSpace(email) != "" {
		return strings.TrimSpace(email), nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("load digest owner email: %w", err)
	}
	if strings.TrimSpace(s.config.DigestEmailTo) == "" {
		return "", fmt.Errorf("digest email target is not configured")
	}
	return strings.TrimSpace(s.config.DigestEmailTo), nil
}

func (s *Service) whatsAppRoute(ctx context.Context, tx pgx.Tx, alert alertDeliverySource) (string, bool, error) {
	if !s.config.WhatsAppEnabled {
		return "", false, nil
	}
	if !strings.EqualFold(strings.TrimSpace(alert.Severity), "critical") {
		return "", false, nil
	}

	var settings whatsAppSettings
	if err := tx.QueryRow(ctx, `
		SELECT
			ons.whatsapp_enabled,
			COALESCE(ons.whatsapp_target, ''),
			ons.whatsapp_daily_cap,
			ons.whatsapp_window_cap,
			ons.whatsapp_window_seconds,
			(
				SELECT count(*)::int
				FROM notification_deliveries nd
				WHERE nd.org_id = ons.org_id
				  AND nd.channel = $2
				  AND nd.created_at >= date_trunc('day', now())
			) AS daily_count,
			(
				SELECT count(*)::int
				FROM notification_deliveries nd
				WHERE nd.org_id = ons.org_id
				  AND nd.channel = $2
				  AND nd.created_at >= now() - (ons.whatsapp_window_seconds * interval '1 second')
			) AS window_count
		FROM org_notification_settings ons
		WHERE ons.org_id = $1::uuid
	`, alert.OrgID, ChannelWhatsApp).Scan(
		&settings.Enabled,
		&settings.Target,
		&settings.DailyCap,
		&settings.WindowCap,
		&settings.WindowSeconds,
		&settings.DailyCount,
		&settings.WindowCount,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("load whatsapp notification settings: %w", err)
	}

	if !settings.Enabled {
		return "", false, nil
	}
	target := strings.TrimSpace(settings.Target)
	if target == "" {
		return "", false, fmt.Errorf("whatsapp target is required when org is opted in")
	}
	if settings.DailyCount >= settings.DailyCap || settings.WindowCount >= settings.WindowCap {
		return "", false, nil
	}

	return target, true, nil
}

func (s *Service) upsertDelivery(ctx context.Context, tx pgx.Tx, input deliveryUpsert) (string, bool, error) {
	payload, err := json.Marshal(input.Payload)
	if err != nil {
		return "", false, fmt.Errorf("marshal notification delivery payload: %w", err)
	}
	var id string
	var inserted bool
	if input.SourceAlertID != "" {
		err = tx.QueryRow(ctx, `
			INSERT INTO notification_deliveries (
				org_id, channel, kind, target, subject, body, payload, source_alert_id
			)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::jsonb, $8::uuid)
			ON CONFLICT (org_id, channel, source_alert_id)
			WHERE source_alert_id IS NOT NULL
			DO UPDATE SET
				target = EXCLUDED.target,
				subject = EXCLUDED.subject,
				body = EXCLUDED.body,
				payload = EXCLUDED.payload,
				updated_at = now()
			RETURNING id::text, (xmax = 0) AS inserted
		`, input.OrgID, input.Channel, input.Kind, input.Target, input.Subject, input.Body, string(payload), input.SourceAlertID).Scan(&id, &inserted)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO notification_deliveries (
				org_id, channel, kind, target, subject, body, payload, source_digest_id
			)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::jsonb, $8::uuid)
			ON CONFLICT (org_id, channel, source_digest_id)
			WHERE source_digest_id IS NOT NULL
			DO UPDATE SET
				target = EXCLUDED.target,
				subject = EXCLUDED.subject,
				body = EXCLUDED.body,
				payload = EXCLUDED.payload,
				updated_at = now()
			RETURNING id::text, (xmax = 0) AS inserted
		`, input.OrgID, input.Channel, input.Kind, input.Target, input.Subject, input.Body, string(payload), input.SourceDigestID).Scan(&id, &inserted)
	}
	if err != nil {
		return "", false, fmt.Errorf("upsert notification delivery: %w", err)
	}
	return id, inserted, nil
}

func enqueueDeliveryJob(ctx context.Context, tx pgx.Tx, orgID string, deliveryID string) error {
	payload, err := json.Marshal(deliverPayload{OrgID: orgID, DeliveryID: deliveryID})
	if err != nil {
		return fmt.Errorf("marshal notification delivery job: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO jobs (org_id, kind, payload)
		VALUES ($1::uuid, $2, $3::jsonb)
	`, orgID, DeliverJobKind, string(payload)); err != nil {
		return fmt.Errorf("enqueue notification delivery job: %w", err)
	}
	return nil
}

func loadDeliveryForUpdate(ctx context.Context, tx pgx.Tx, deliveryID string) (deliveryRow, error) {
	var row deliveryRow
	var payload []byte
	if err := tx.QueryRow(ctx, `
		SELECT channel, kind, target, subject, body, payload, status
		FROM notification_deliveries
		WHERE id = $1::uuid
		FOR UPDATE
	`, deliveryID).Scan(
		&row.Channel,
		&row.Kind,
		&row.Target,
		&row.Subject,
		&row.Body,
		&payload,
		&row.Status,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return deliveryRow{}, fmt.Errorf("notification delivery not found")
		}
		return deliveryRow{}, fmt.Errorf("load notification delivery: %w", err)
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &row.Payload); err != nil {
			return deliveryRow{}, fmt.Errorf("decode notification delivery payload: %w", err)
		}
	}
	row.Channel = strings.ToUpper(strings.TrimSpace(row.Channel))
	return row, nil
}

func (s *Service) recordFailure(ctx context.Context, orgID string, deliveryID string, cause error) error {
	return s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(txCtx, `
			UPDATE notification_deliveries
			SET status = 'FAILED',
				attempts = attempts + 1,
				last_error = $2,
				updated_at = now()
			WHERE id = $1::uuid
		`, deliveryID, cause.Error()); err != nil {
			return fmt.Errorf("record notification delivery failure: %w", err)
		}
		return nil
	})
}

func (s *Service) recordSent(ctx context.Context, orgID string, deliveryID string) error {
	return s.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(txCtx, `
			UPDATE notification_deliveries
			SET status = 'SENT',
				attempts = attempts + 1,
				last_error = NULL,
				sent_at = now(),
				updated_at = now()
			WHERE id = $1::uuid
		`, deliveryID); err != nil {
			return fmt.Errorf("record notification delivery success: %w", err)
		}
		return nil
	})
}

type alertDeliverySource struct {
	OrgID       string
	AlertID     string
	OutletID    string
	RuleKey     string
	Severity    string
	SummaryText string
	Evidence    map[string]any
}

type digestDeliverySource struct {
	OrgID        string
	DigestID     string
	OutletID     string
	OutletName   string
	BusinessDate string
	Digest       map[string]any
}

type whatsAppSettings struct {
	Enabled       bool
	Target        string
	DailyCap      int
	WindowCap     int
	WindowSeconds int
	DailyCount    int
	WindowCount   int
}

type deliveryUpsert struct {
	OrgID          string
	Channel        string
	Kind           string
	Target         string
	Subject        string
	Body           string
	Payload        map[string]any
	SourceAlertID  string
	SourceDigestID string
}

type deliverPayload struct {
	OrgID      string `json:"org_id"`
	DeliveryID string `json:"delivery_id"`
}

type deliveryRow struct {
	Channel string
	Kind    string
	Target  string
	Subject string
	Body    string
	Payload map[string]any
	Status  string
}
