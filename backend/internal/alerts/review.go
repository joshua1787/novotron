package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	"novotron/backend/internal/rules"
)

const maxAlertReviewNoteLength = 2000

var (
	// ErrInvalidAlertReview means a review command is malformed.
	ErrInvalidAlertReview = errors.New("invalid alert review")
)

// ReviewAlertRequest is accepted by POST /v1/alerts/{id}/review.
type ReviewAlertRequest struct {
	Decision string                  `json:"decision"`
	Note     string                  `json:"note,omitempty"`
	Task     *ReviewAlertTaskRequest `json:"task,omitempty"`
}

// ReviewAlertTaskRequest creates a manager follow-up task during a needs_followup review.
type ReviewAlertTaskRequest struct {
	AssigneeStaffID string    `json:"assignee_staff_id"`
	Title           string    `json:"title,omitempty"`
	Detail          string    `json:"detail,omitempty"`
	DueAt           time.Time `json:"due_at,omitempty"`
}

// AlertReviewResponse confirms the review mutation and any derived follow-up.
type AlertReviewResponse struct {
	Alert     AlertSummary       `json:"alert"`
	Precision *RulePrecisionView `json:"precision,omitempty"`
	Task      *AlertTaskView     `json:"task,omitempty"`
}

// RulePrecisionView is the owner-facing metric refreshed by a review.
type RulePrecisionView struct {
	RuleKey       string    `json:"rule_key"`
	ReviewedCount int       `json:"reviewed_count"`
	UsefulCount   int       `json:"useful_count"`
	Precision     float64   `json:"precision"`
	Threshold     float64   `json:"threshold"`
	LowPrecision  bool      `json:"low_precision"`
	ComputedAt    time.Time `json:"computed_at"`
}

// AlertTaskView is a lightweight manager task projection returned after review.
type AlertTaskView struct {
	ID              string     `json:"id"`
	OutletID        string     `json:"outlet_id"`
	AlertID         string     `json:"alert_id"`
	AssigneeStaffID string     `json:"assignee_staff_id"`
	Title           string     `json:"title"`
	Detail          string     `json:"detail"`
	Status          string     `json:"status"`
	DueAt           *time.Time `json:"due_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// ReviewAlert records an owner decision, stamps reviewer metadata, and refreshes rule precision.
func (s *QueryService) ReviewAlert(ctx context.Context, principal auth.Principal, alertID string, request ReviewAlertRequest) (AlertReviewResponse, error) {
	if s == nil || s.database == nil {
		return AlertReviewResponse{}, fmt.Errorf("alert query service is not configured")
	}
	if err := validateAlertReviewPrincipal(principal); err != nil {
		return AlertReviewResponse{}, err
	}
	normalizedAlertID, err := requireAlertQueryUUID(alertID)
	if err != nil {
		return AlertReviewResponse{}, fmt.Errorf("%w: alert id", ErrInvalidAlertReview)
	}
	normalized, err := normalizeReviewAlertRequest(request)
	if err != nil {
		return AlertReviewResponse{}, err
	}

	var response AlertReviewResponse
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		alert, updateErr := updateAlertReview(txCtx, tx, normalizedAlertID, principal.UserID, normalized)
		if updateErr != nil {
			return updateErr
		}
		response.Alert = alert

		if normalized.Task != nil {
			task, createErr := createAlertReviewTask(txCtx, tx, alert, *normalized.Task)
			if createErr != nil {
				return createErr
			}
			response.Task = &task
		}

		asOf := time.Now().UTC()
		precision, refreshed, precisionErr := rules.ReviewRulePrecisionTx(txCtx, tx, principal.OrgID, alert.RuleKey, rules.PrecisionReviewOptions{
			Threshold:   rules.DefaultPrecisionThreshold,
			MinReviewed: 1,
			AsOf:        asOf,
		})
		if precisionErr != nil {
			return precisionErr
		}
		if refreshed {
			response.Precision = &RulePrecisionView{
				RuleKey:       precision.RuleKey,
				ReviewedCount: precision.ReviewedCount,
				UsefulCount:   precision.UsefulCount,
				Precision:     precision.Precision,
				Threshold:     precision.Threshold,
				LowPrecision:  precision.LowPrecision,
				ComputedAt:    asOf,
			}
		}

		return nil
	})
	if err != nil {
		return AlertReviewResponse{}, err
	}

	return response, nil
}

func validateAlertReviewPrincipal(principal auth.Principal) error {
	if strings.TrimSpace(principal.UserID) == "" || strings.TrimSpace(principal.OrgID) == "" || strings.TrimSpace(principal.Role) == "" {
		return fmt.Errorf("%w: principal", ErrInvalidAlertReview)
	}

	return nil
}

// HandleReviewAlert processes POST /v1/alerts/{id}/review.
func (s *QueryService) HandleReviewAlert(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeAlertError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request ReviewAlertRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeAlertError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	response, err := s.ReviewAlert(r.Context(), principal, chi.URLParam(r, "id"), request)
	if err != nil {
		writeAlertReviewError(w, err)
		return
	}

	writeAlertJSON(w, http.StatusOK, response)
}

func normalizeReviewAlertRequest(request ReviewAlertRequest) (ReviewAlertRequest, error) {
	request.Decision = normalizeAlertReviewDecision(request.Decision)
	switch request.Decision {
	case "USEFUL", "FALSE_ALARM", "RESOLVED", "NEEDS_FOLLOWUP":
	default:
		return ReviewAlertRequest{}, fmt.Errorf("%w: decision", ErrInvalidAlertReview)
	}

	request.Note = strings.TrimSpace(request.Note)
	if len(request.Note) > maxAlertReviewNoteLength {
		return ReviewAlertRequest{}, fmt.Errorf("%w: note too long", ErrInvalidAlertReview)
	}

	if request.Task != nil {
		if request.Decision != "NEEDS_FOLLOWUP" {
			return ReviewAlertRequest{}, fmt.Errorf("%w: task requires needs_followup decision", ErrInvalidAlertReview)
		}
		normalizedTask, err := normalizeReviewAlertTaskRequest(*request.Task, request.Note)
		if err != nil {
			return ReviewAlertRequest{}, err
		}
		request.Task = &normalizedTask
	}

	return request, nil
}

func normalizeAlertReviewDecision(decision string) string {
	decision = strings.TrimSpace(decision)
	decision = strings.ReplaceAll(decision, "-", "_")
	decision = strings.ToUpper(decision)

	return decision
}

func normalizeReviewAlertTaskRequest(request ReviewAlertTaskRequest, note string) (ReviewAlertTaskRequest, error) {
	var err error
	request.AssigneeStaffID, err = requireAlertQueryUUID(request.AssigneeStaffID)
	if err != nil {
		return ReviewAlertTaskRequest{}, fmt.Errorf("%w: assignee_staff_id", ErrInvalidAlertReview)
	}
	request.Title = strings.TrimSpace(request.Title)
	if request.Title == "" {
		request.Title = "Follow up alert"
	}
	request.Detail = strings.TrimSpace(request.Detail)
	if request.Detail == "" {
		request.Detail = strings.TrimSpace(note)
	}
	if request.Detail == "" {
		request.Detail = "Review the source alert evidence and record the outcome."
	}

	return request, nil
}

func updateAlertReview(ctx context.Context, tx pgx.Tx, alertID string, reviewerUserID string, request ReviewAlertRequest) (AlertSummary, error) {
	reviewerUserID, err := requireAlertQueryUUID(reviewerUserID)
	if err != nil {
		return AlertSummary{}, fmt.Errorf("%w: reviewer", ErrInvalidAlertReview)
	}

	row := tx.QueryRow(ctx, `
		UPDATE alerts
		SET status = $2,
		    reviewed_at = now(),
		    reviewed_by = $3::uuid,
		    review_note = NULLIF($4, '')
		WHERE id = $1::uuid
		RETURNING
			id::text,
			outlet_id::text,
			rule_key,
			severity,
			staff_id::text,
			shift_session_id::text,
			summary_text,
			evidence,
			status,
			visibility,
			created_at,
			reviewed_at,
			reviewed_by::text,
			review_note
	`, alertID, request.Decision, reviewerUserID, request.Note)

	alert, err := scanAlertSummary(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AlertSummary{}, ErrAlertNotFound
		}

		return AlertSummary{}, err
	}

	return alert, nil
}

func createAlertReviewTask(ctx context.Context, tx pgx.Tx, alert AlertSummary, request ReviewAlertTaskRequest) (AlertTaskView, error) {
	row := tx.QueryRow(ctx, `
		INSERT INTO tasks (
			org_id,
			outlet_id,
			alert_id,
			assignee_staff_id,
			title,
			detail,
			due_at
		)
		VALUES (
			current_setting('app.current_org', true)::uuid,
			$1::uuid,
			$2::uuid,
			$3::uuid,
			$4,
			$5,
			NULLIF($6, '')::timestamptz
		)
		RETURNING
			id::text,
			outlet_id::text,
			alert_id::text,
			assignee_staff_id::text,
			title,
			detail,
			status,
			due_at,
			created_at
	`, alert.OutletID, alert.ID, request.AssigneeStaffID, request.Title, request.Detail, nullableTimeString(request.DueAt))

	var task AlertTaskView
	var dueAt pgtype.Timestamptz
	if err := row.Scan(
		&task.ID,
		&task.OutletID,
		&task.AlertID,
		&task.AssigneeStaffID,
		&task.Title,
		&task.Detail,
		&task.Status,
		&dueAt,
		&task.CreatedAt,
	); err != nil {
		return AlertTaskView{}, fmt.Errorf("create alert review task: %w", err)
	}
	task.DueAt = alertTimePtr(dueAt)

	return task, nil
}

func nullableTimeString(value time.Time) string {
	if value.IsZero() {
		return ""
	}

	return value.UTC().Format(time.RFC3339Nano)
}

func writeAlertReviewError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrAlertNotFound):
		writeAlertError(w, http.StatusNotFound, "alert not found")
	case errors.Is(err, ErrInvalidAlertReview):
		writeAlertError(w, http.StatusBadRequest, "invalid alert review")
	default:
		writeAlertError(w, http.StatusInternalServerError, "internal server error")
	}
}
