package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/ai"
	"novotron/backend/internal/db"
	"novotron/backend/internal/rules"
)

const (
	// GenerateAlertsJobKind consumes signal outbox rows and rule findings.
	GenerateAlertsJobKind = "alerts.generate"

	signalPostPaymentEdit = "post_payment_edit"
	signalCashVariance    = "cash_variance"
)

// RuleEvaluator is the subset of the rules engine used by alert generation.
type RuleEvaluator interface {
	Evaluate(context.Context, rules.Window) ([]rules.Finding, error)
}

// AlertNotifier enqueues side effects for newly-created alerts inside the same transaction.
type AlertNotifier interface {
	EnqueueAlert(context.Context, pgx.Tx, string) error
}

// Generator creates durable alerts from deterministic signals and rule findings.
type Generator struct {
	database *db.DB
	rules    RuleEvaluator
	narrator ai.Narrator
	notifier AlertNotifier
	now      func() time.Time
}

// GeneratedAlert describes the alert created or reused for one logical incident.
type GeneratedAlert struct {
	AlertID    string
	LogicalKey string
	Created    bool
}

// NewGenerator creates an alert generator backed by the app database role.
func NewGenerator(database *db.DB, ruleEngine RuleEvaluator) *Generator {
	return &Generator{
		database: database,
		rules:    ruleEngine,
		now:      time.Now,
	}
}

// NewGeneratorWithNarrator creates an alert generator with AI narration enabled for findings.
func NewGeneratorWithNarrator(database *db.DB, ruleEngine RuleEvaluator, narrator ai.Narrator) *Generator {
	generator := NewGenerator(database, ruleEngine)
	generator.narrator = narrator

	return generator
}

// NewGeneratorWithNotifications creates an alert generator with narration and delivery enqueueing.
func NewGeneratorWithNotifications(database *db.DB, ruleEngine RuleEvaluator, narrator ai.Narrator, notifier AlertNotifier) *Generator {
	generator := NewGeneratorWithNarrator(database, ruleEngine, narrator)
	generator.notifier = notifier

	return generator
}

// HandleJob decodes a worker payload and processes either one signal or one rule window.
func (g *Generator) HandleJob(ctx context.Context, payload json.RawMessage) error {
	var message struct {
		OrgID    string          `json:"org_id"`
		OutboxID int64           `json:"outbox_id"`
		Topic    string          `json:"topic"`
		Payload  json.RawMessage `json:"payload"`
		OutletID string          `json:"outlet_id"`
		From     time.Time       `json:"from"`
		To       time.Time       `json:"to"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return fmt.Errorf("decode alert generation job payload: %w", err)
	}
	message.OrgID = strings.TrimSpace(message.OrgID)
	message.Topic = strings.TrimSpace(message.Topic)
	message.OutletID = strings.TrimSpace(message.OutletID)

	if message.OutboxID > 0 {
		if message.OrgID == "" {
			return fmt.Errorf("alert generation job org_id is required for outbox_id")
		}
		_, err := g.CreateAlertForOutboxSignal(ctx, message.OrgID, message.OutboxID)
		return err
	}
	if len(message.Payload) > 0 || message.Topic != "" {
		_, err := g.CreateAlertForSignal(ctx, message.OrgID, message.Topic, message.Payload)
		return err
	}
	if !message.From.IsZero() || !message.To.IsZero() {
		_, err := g.CreateAlertsForWindow(ctx, rules.Window{
			OrgID:    message.OrgID,
			OutletID: message.OutletID,
			From:     message.From,
			To:       message.To,
		})
		return err
	}

	return fmt.Errorf("alert generation job requires outbox_id, signal payload, or rule window")
}

// CreateAlertForOutboxSignal consumes one signal outbox row idempotently.
func (g *Generator) CreateAlertForOutboxSignal(ctx context.Context, orgID string, outboxID int64) (GeneratedAlert, error) {
	if g == nil || g.database == nil {
		return GeneratedAlert{}, fmt.Errorf("alert generator is not configured")
	}
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return GeneratedAlert{}, fmt.Errorf("alert signal org id is required")
	}
	if outboxID <= 0 {
		return GeneratedAlert{}, fmt.Errorf("alert signal outbox id is required")
	}

	var generated GeneratedAlert
	err := g.database.Tx(db.ContextWithTenant(ctx, orgID), func(txCtx context.Context, tx pgx.Tx) error {
		var topic string
		var payload []byte
		if err := tx.QueryRow(txCtx, `
			SELECT topic, payload
			FROM outbox
			WHERE org_id = $1::uuid
			  AND id = $2
		`, orgID, outboxID).Scan(&topic, &payload); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("alert signal outbox row not found")
			}
			return fmt.Errorf("load alert signal outbox row: %w", err)
		}

		alert, evidenceIDs, logicalKey, err := signalToAlert(orgID, topic, payload)
		if err != nil {
			return err
		}
		generated, err = createDeduped(txCtx, tx, alert, evidenceIDs, logicalKey)
		if err != nil {
			return err
		}
		if err := g.enqueueCreatedAlert(txCtx, tx, generated); err != nil {
			return err
		}

		if _, err := tx.Exec(txCtx, `
			UPDATE outbox
			SET published_at = COALESCE(published_at, $3)
			WHERE org_id = $1::uuid
			  AND id = $2
		`, orgID, outboxID, g.currentTime()); err != nil {
			return fmt.Errorf("mark alert signal outbox row consumed: %w", err)
		}

		return nil
	})
	if err != nil {
		return GeneratedAlert{}, err
	}

	return generated, nil
}

// CreateAlertForSignal creates one alert from an in-memory signal payload.
func (g *Generator) CreateAlertForSignal(ctx context.Context, orgID string, topic string, payload json.RawMessage) (GeneratedAlert, error) {
	if g == nil || g.database == nil {
		return GeneratedAlert{}, fmt.Errorf("alert generator is not configured")
	}
	alert, evidenceIDs, logicalKey, err := signalToAlert(orgID, topic, payload)
	if err != nil {
		return GeneratedAlert{}, err
	}

	var generated GeneratedAlert
	err = g.database.Tx(db.ContextWithTenant(ctx, alert.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		var createErr error
		generated, createErr = createDeduped(txCtx, tx, alert, evidenceIDs, logicalKey)
		if createErr != nil {
			return createErr
		}
		return g.enqueueCreatedAlert(txCtx, tx, generated)
	})
	if err != nil {
		return GeneratedAlert{}, err
	}

	return generated, nil
}

// CreateAlertsForWindow evaluates the rule engine and persists its findings.
func (g *Generator) CreateAlertsForWindow(ctx context.Context, window rules.Window) ([]GeneratedAlert, error) {
	if g == nil || g.rules == nil {
		return nil, fmt.Errorf("alert generator rule engine is not configured")
	}
	findings, err := g.rules.Evaluate(ctx, window)
	if err != nil {
		return nil, err
	}

	return g.CreateAlertsForFindings(ctx, findings)
}

// CreateAlertsForFindings persists rule findings with deterministic dedupe.
func (g *Generator) CreateAlertsForFindings(ctx context.Context, findings []rules.Finding) ([]GeneratedAlert, error) {
	if g == nil || g.database == nil {
		return nil, fmt.Errorf("alert generator is not configured")
	}

	generated := make([]GeneratedAlert, 0, len(findings))
	for _, finding := range findings {
		alert, evidenceIDs, logicalKey, err := g.alertForFinding(ctx, finding)
		if err != nil {
			return nil, err
		}

		var one GeneratedAlert
		err = g.database.Tx(db.ContextWithTenant(ctx, alert.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
			var createErr error
			one, createErr = createDeduped(txCtx, tx, alert, evidenceIDs, logicalKey)
			if createErr != nil {
				return createErr
			}
			return g.enqueueCreatedAlert(txCtx, tx, one)
		})
		if err != nil {
			return nil, err
		}
		generated = append(generated, one)
	}

	return generated, nil
}

func (g *Generator) currentTime() time.Time {
	if g != nil && g.now != nil {
		return g.now().UTC()
	}

	return time.Now().UTC()
}

func (g *Generator) enqueueCreatedAlert(ctx context.Context, tx pgx.Tx, generated GeneratedAlert) error {
	if g == nil || g.notifier == nil || !generated.Created {
		return nil
	}
	return g.notifier.EnqueueAlert(ctx, tx, generated.AlertID)
}

func (g *Generator) alertForFinding(ctx context.Context, finding rules.Finding) (Alert, []string, string, error) {
	alert, evidenceIDs, logicalKey, err := findingToAlert(finding)
	if err != nil {
		return Alert{}, nil, "", err
	}

	narration := ai.NarrateValidated(ctx, g.narrator, narrationFinding(finding))
	alert.SummaryText = narration.Text
	if evidence, ok := alert.Evidence.(map[string]any); ok {
		evidence["narration"] = map[string]any{
			"provider":        narration.Provider,
			"model":           narration.Model,
			"fallback":        narration.Fallback,
			"fallback_reason": narration.FallbackReason,
		}
	}

	return alert, evidenceIDs, logicalKey, nil
}

type signalPayload struct {
	Signal            string    `json:"signal"`
	EventID           string    `json:"event_id"`
	OrgID             string    `json:"org_id"`
	OutletID          string    `json:"outlet_id"`
	StaffID           string    `json:"staff_id"`
	ShiftSessionID    string    `json:"shift_session_id"`
	BillID            string    `json:"bill_id"`
	EventType         string    `json:"event_type"`
	ServerSeq         int64     `json:"server_seq"`
	ValueBeforeMinor  int64     `json:"value_before_minor"`
	ValueAfterMinor   int64     `json:"value_after_minor"`
	CountedCashMinor  int64     `json:"counted_cash_minor"`
	ExpectedCashMinor int64     `json:"expected_cash_minor"`
	CashVarianceMinor int64     `json:"cash_variance_minor"`
	ThresholdMinor    int64     `json:"threshold_minor"`
	EditedAt          time.Time `json:"edited_at"`
	OpenedAt          time.Time `json:"opened_at"`
	ClosedAt          time.Time `json:"closed_at"`
}

func signalToAlert(orgID string, topic string, payload json.RawMessage) (Alert, []string, string, error) {
	var signal signalPayload
	if len(payload) == 0 {
		payload = []byte(`{}`)
	}
	if err := json.Unmarshal(payload, &signal); err != nil {
		return Alert{}, nil, "", fmt.Errorf("decode alert signal payload: %w", err)
	}
	signal.normalize(orgID, topic)

	switch signal.Signal {
	case signalPostPaymentEdit:
		return postPaymentEditAlert(signal)
	case signalCashVariance:
		return cashVarianceAlert(signal)
	default:
		return Alert{}, nil, "", fmt.Errorf("unsupported alert signal topic %q", signal.Signal)
	}
}

func (s *signalPayload) normalize(orgID string, topic string) {
	s.Signal = strings.TrimSpace(s.Signal)
	if s.Signal == "" {
		s.Signal = strings.TrimSpace(topic)
	}
	s.OrgID = firstNonEmpty(s.OrgID, orgID)
	s.EventID = strings.TrimSpace(s.EventID)
	s.OrgID = strings.TrimSpace(s.OrgID)
	s.OutletID = strings.TrimSpace(s.OutletID)
	s.StaffID = strings.TrimSpace(s.StaffID)
	s.ShiftSessionID = strings.TrimSpace(s.ShiftSessionID)
	s.BillID = strings.TrimSpace(s.BillID)
	s.EventType = strings.TrimSpace(s.EventType)
}

func postPaymentEditAlert(signal signalPayload) (Alert, []string, string, error) {
	if signal.OrgID == "" || signal.OutletID == "" || signal.StaffID == "" {
		return Alert{}, nil, "", fmt.Errorf("post-payment edit signal requires org_id, outlet_id, and staff_id")
	}
	logicalKey := signal.Signal + ":" + firstNonEmpty(signal.EventID, signal.BillID)
	if strings.HasSuffix(logicalKey, ":") {
		return Alert{}, nil, "", fmt.Errorf("post-payment edit signal requires event_id or bill_id")
	}
	delta := signal.ValueBeforeMinor - signal.ValueAfterMinor
	if delta < 0 {
		delta = -delta
	}
	evidence := map[string]any{
		"logical_key":          logicalKey,
		"signal":               signal.Signal,
		"bill_id":              signal.BillID,
		"event_id":             signal.EventID,
		"event_type":           signal.EventType,
		"server_seq":           signal.ServerSeq,
		"value_before_minor":   signal.ValueBeforeMinor,
		"value_after_minor":    signal.ValueAfterMinor,
		"value_delta_minor":    delta,
		"deterministic_source": "outbox_signal",
	}

	return Alert{
		OrgID:          signal.OrgID,
		OutletID:       signal.OutletID,
		RuleKey:        signalPostPaymentEdit,
		Severity:       severityForMinor(delta),
		StaffID:        signal.StaffID,
		ShiftSessionID: signal.ShiftSessionID,
		SummaryText:    fmt.Sprintf("Paid bill was edited after payment; value changed from %s to %s.", formatMinorINR(signal.ValueBeforeMinor), formatMinorINR(signal.ValueAfterMinor)),
		Evidence:       evidence,
	}, evidenceIDs(signal.EventID), logicalKey, nil
}

func cashVarianceAlert(signal signalPayload) (Alert, []string, string, error) {
	if signal.OrgID == "" || signal.OutletID == "" || signal.StaffID == "" || signal.ShiftSessionID == "" {
		return Alert{}, nil, "", fmt.Errorf("cash variance signal requires org_id, outlet_id, staff_id, and shift_session_id")
	}
	logicalKey := signal.Signal + ":" + signal.ShiftSessionID
	absVariance := int64(math.Abs(float64(signal.CashVarianceMinor)))
	evidence := map[string]any{
		"logical_key":          logicalKey,
		"signal":               signal.Signal,
		"event_id":             signal.EventID,
		"shift_session_id":     signal.ShiftSessionID,
		"counted_cash_minor":   signal.CountedCashMinor,
		"expected_cash_minor":  signal.ExpectedCashMinor,
		"cash_variance_minor":  signal.CashVarianceMinor,
		"threshold_minor":      signal.ThresholdMinor,
		"deterministic_source": "outbox_signal",
	}

	return Alert{
		OrgID:          signal.OrgID,
		OutletID:       signal.OutletID,
		RuleKey:        signalCashVariance,
		Severity:       severityForMinor(absVariance),
		StaffID:        signal.StaffID,
		ShiftSessionID: signal.ShiftSessionID,
		SummaryText:    fmt.Sprintf("Cash count differs from expected cash by %s for the shift.", formatMinorINR(absVariance)),
		Evidence:       evidence,
	}, evidenceIDs(signal.EventID), logicalKey, nil
}

func findingToAlert(finding rules.Finding) (Alert, []string, string, error) {
	finding.OrgID = strings.TrimSpace(finding.OrgID)
	finding.OutletID = strings.TrimSpace(finding.OutletID)
	finding.RuleKey = strings.TrimSpace(finding.RuleKey)
	finding.Severity = strings.TrimSpace(finding.Severity)
	if finding.OrgID == "" || finding.OutletID == "" || finding.RuleKey == "" || finding.Severity == "" {
		return Alert{}, nil, "", fmt.Errorf("rule finding requires org_id, outlet_id, rule_key, and severity")
	}

	logicalKey := findingLogicalKey(finding)
	evidence := map[string]any{
		"logical_key":          logicalKey,
		"rule_key":             finding.RuleKey,
		"counts":               finding.Counts,
		"baseline":             finding.Baseline,
		"evidence_event_ids":   uniqueIDs(finding.EvidenceEventIDs),
		"deterministic_source": "rules_engine",
	}
	if len(finding.Evidence) > 0 {
		evidence["details"] = finding.Evidence
	}

	return Alert{
		OrgID:          finding.OrgID,
		OutletID:       finding.OutletID,
		RuleKey:        finding.RuleKey,
		Severity:       finding.Severity,
		StaffID:        finding.StaffID,
		ShiftSessionID: finding.ShiftSessionID,
		SummaryText:    templateFindingSummary(finding),
		Evidence:       evidence,
	}, finding.EvidenceEventIDs, logicalKey, nil
}

func narrationFinding(finding rules.Finding) ai.Finding {
	return ai.Finding{
		RuleKey:  finding.RuleKey,
		Severity: finding.Severity,
		Counts:   finding.Counts,
		Baseline: finding.Baseline,
	}
}

// CreateDeduped creates or reuses one alert by its deterministic logical key.
func CreateDeduped(ctx context.Context, tx pgx.Tx, alert Alert, evidenceEventIDs []string, logicalKey string) (GeneratedAlert, error) {
	logicalKey = strings.TrimSpace(logicalKey)
	if logicalKey == "" {
		return GeneratedAlert{}, fmt.Errorf("alert logical key is required")
	}

	var existingID string
	err := tx.QueryRow(ctx, `
		SELECT id::text
		FROM alerts
		WHERE org_id = $1::uuid
		  AND rule_key = $2
		  AND evidence->>'logical_key' = $3
		ORDER BY created_at ASC, id ASC
		LIMIT 1
	`, alert.OrgID, alert.RuleKey, logicalKey).Scan(&existingID)
	if err == nil {
		if attachErr := AttachEvidenceEvents(ctx, tx, alert.OrgID, existingID, evidenceEventIDs); attachErr != nil {
			return GeneratedAlert{}, attachErr
		}
		return GeneratedAlert{AlertID: existingID, LogicalKey: logicalKey, Created: false}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return GeneratedAlert{}, fmt.Errorf("check existing alert: %w", err)
	}

	alertID, err := Create(ctx, tx, alert, evidenceEventIDs)
	if err != nil {
		return GeneratedAlert{}, err
	}

	return GeneratedAlert{AlertID: alertID, LogicalKey: logicalKey, Created: true}, nil
}

func createDeduped(ctx context.Context, tx pgx.Tx, alert Alert, evidenceEventIDs []string, logicalKey string) (GeneratedAlert, error) {
	return CreateDeduped(ctx, tx, alert, evidenceEventIDs, logicalKey)
}

func findingLogicalKey(finding rules.Finding) string {
	evidence := uniqueIDs(finding.EvidenceEventIDs)
	sort.Strings(evidence)
	if len(evidence) > 0 {
		return strings.Join([]string{
			finding.RuleKey,
			finding.OutletID,
			finding.StaffID,
			finding.ShiftSessionID,
			strings.Join(evidence, ","),
		}, ":")
	}

	body, _ := json.Marshal(map[string]any{
		"rule_key":         finding.RuleKey,
		"outlet_id":        finding.OutletID,
		"staff_id":         finding.StaffID,
		"shift_session_id": finding.ShiftSessionID,
		"counts":           finding.Counts,
		"baseline":         finding.Baseline,
	})
	sum := sha256.Sum256(body)

	return finding.RuleKey + ":" + hex.EncodeToString(sum[:12])
}

func templateFindingSummary(finding rules.Finding) string {
	parts := []string{fmt.Sprintf("%s rule produced a %s alert", strings.ReplaceAll(finding.RuleKey, "_", " "), finding.Severity)}
	if finding.StaffID != "" {
		parts = append(parts, "for staff "+finding.StaffID)
	}
	if finding.ShiftSessionID != "" {
		parts = append(parts, "during shift "+finding.ShiftSessionID)
	}
	if len(finding.Counts) > 0 {
		keys := make([]string, 0, len(finding.Counts))
		for key := range finding.Counts {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		values := make([]string, 0, len(keys))
		for _, key := range keys {
			values = append(values, fmt.Sprintf("%s %.2f", key, finding.Counts[key]))
		}
		parts = append(parts, "with "+strings.Join(values, ", "))
	}

	return strings.Join(parts, " ") + "."
}

func formatMinorINR(value int64) string {
	sign := ""
	if value < 0 {
		sign = "-"
		value = -value
	}

	return fmt.Sprintf("%sINR %d.%02d", sign, value/100, value%100)
}

func severityForMinor(value int64) string {
	if value >= 200_000 {
		return "critical"
	}
	if value >= 80_000 {
		return "high"
	}

	return "medium"
}

func evidenceIDs(ids ...string) []string {
	return uniqueIDs(ids)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}

	return ""
}
