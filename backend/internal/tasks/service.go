// Package tasks owns manager follow-up task lifecycle APIs.
package tasks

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

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	"novotron/backend/internal/storage"
)

const (
	defaultTaskListLimit      = 100
	maxTaskListLimit          = 200
	taskUploadURLTTL          = 15 * time.Minute
	maxTaskTitleLength        = 160
	maxTaskDetailLength       = 4000
	maxAttachmentFilenameSize = 180
)

var (
	// ErrTaskNotFound means the task is absent or hidden by tenant RLS.
	ErrTaskNotFound = errors.New("task not found")
	// ErrTaskInvalid means a task command cannot be safely applied.
	ErrTaskInvalid = errors.New("invalid task request")
	// ErrTaskForbidden means the principal cannot access the target outlet.
	ErrTaskForbidden = errors.New("task forbidden")
	// ErrTaskConflict means a lifecycle command conflicts with current task state.
	ErrTaskConflict = errors.New("task conflict")
)

// Service owns task read and mutation workflows.
type Service struct {
	database  *db.DB
	presigner storage.PutObjectPresigner
}

// NewService creates a task service backed by the app database role.
func NewService(database *db.DB, presigner storage.PutObjectPresigner) *Service {
	return &Service{database: database, presigner: presigner}
}

// CreateTaskRequest creates a manager task either standalone or linked to an alert.
type CreateTaskRequest struct {
	OutletID        string                 `json:"outlet_id"`
	AlertID         *string                `json:"alert_id,omitempty"`
	AssigneeStaffID string                 `json:"assignee_staff_id"`
	Title           string                 `json:"title"`
	Detail          string                 `json:"detail"`
	DueAt           time.Time              `json:"due_at,omitempty"`
	Attachment      *TaskAttachmentRequest `json:"attachment,omitempty"`
}

// TaskAttachmentRequest requests a short-lived direct upload URL.
type TaskAttachmentRequest struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
}

// ListTasksRequest filters GET /v1/tasks.
type ListTasksRequest struct {
	OutletID string
	Status   string
	Limit    int
}

// TaskListResponse is returned by GET /v1/tasks.
type TaskListResponse struct {
	Tasks []TaskView `json:"tasks"`
	Limit int        `json:"limit"`
}

// TaskAttachmentView describes a stored optional task attachment.
type TaskAttachmentView struct {
	ObjectKey   string `json:"object_key"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
}

// TaskView is the manager-facing task projection.
type TaskView struct {
	ID              string              `json:"id"`
	OutletID        string              `json:"outlet_id"`
	AlertID         *string             `json:"alert_id,omitempty"`
	AssigneeStaffID string              `json:"assignee_staff_id"`
	Title           string              `json:"title"`
	Detail          string              `json:"detail"`
	Status          string              `json:"status"`
	DueAt           *time.Time          `json:"due_at,omitempty"`
	CreatedAt       time.Time           `json:"created_at"`
	CompletedAt     *time.Time          `json:"completed_at,omitempty"`
	Attachment      *TaskAttachmentView `json:"attachment,omitempty"`
}

// CreateTaskResponse is returned by POST /v1/tasks.
type CreateTaskResponse struct {
	Task   TaskView                    `json:"task"`
	Upload *storage.PresignedPutObject `json:"upload,omitempty"`
}

// CreateTask inserts a new tenant-scoped task and optionally prepares an upload URL.
func (s *Service) CreateTask(ctx context.Context, principal auth.Principal, request CreateTaskRequest) (CreateTaskResponse, error) {
	if err := s.validate(); err != nil {
		return CreateTaskResponse{}, err
	}
	if err := validateTaskPrincipal(principal); err != nil {
		return CreateTaskResponse{}, err
	}
	normalized, err := normalizeCreateTaskRequest(request)
	if err != nil {
		return CreateTaskResponse{}, err
	}
	if normalized.Attachment != nil && s.presigner == nil {
		return CreateTaskResponse{}, fmt.Errorf("task attachment presigner is not configured")
	}

	var response CreateTaskResponse
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		if err := authorizeOutlet(txCtx, tx, principal, normalized.OutletID); err != nil {
			return err
		}
		if err := ensureAssigneeInOutlet(txCtx, tx, normalized.AssigneeStaffID, normalized.OutletID); err != nil {
			return err
		}
		if normalized.AlertID != nil {
			if err := ensureAlertInOutlet(txCtx, tx, *normalized.AlertID, normalized.OutletID); err != nil {
				return err
			}
		}

		task, err := insertTask(txCtx, tx, normalized)
		if err != nil {
			return err
		}

		if normalized.Attachment != nil {
			attachment := TaskAttachmentView{
				ObjectKey:   taskAttachmentObjectKey(principal.OrgID, task.OutletID, task.ID, normalized.Attachment.Filename),
				Filename:    normalized.Attachment.Filename,
				ContentType: normalized.Attachment.ContentType,
			}
			if err := updateTaskAttachment(txCtx, tx, task.ID, attachment); err != nil {
				return err
			}
			upload, err := s.presigner.PresignPutObject(txCtx, attachment.ObjectKey, attachment.ContentType, taskUploadURLTTL)
			if err != nil {
				return fmt.Errorf("presign task attachment: %w", err)
			}
			task.Attachment = &attachment
			response.Upload = &upload
		}

		response.Task = task
		return nil
	})
	if err != nil {
		return CreateTaskResponse{}, err
	}

	return response, nil
}

// ListTasks returns tasks visible to the principal. Managers are outlet-scoped.
func (s *Service) ListTasks(ctx context.Context, principal auth.Principal, request ListTasksRequest) (TaskListResponse, error) {
	if err := s.validate(); err != nil {
		return TaskListResponse{}, err
	}
	if err := validateTaskPrincipal(principal); err != nil {
		return TaskListResponse{}, err
	}
	normalized, err := normalizeListTasksRequest(request)
	if err != nil {
		return TaskListResponse{}, err
	}

	response := TaskListResponse{
		Tasks: []TaskView{},
		Limit: normalized.Limit,
	}
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		if normalized.OutletID != "" {
			if err := authorizeOutlet(txCtx, tx, principal, normalized.OutletID); err != nil {
				return err
			}
		}

		tasks, err := queryTasks(txCtx, tx, principal, normalized)
		if err != nil {
			return err
		}
		response.Tasks = tasks
		return nil
	})
	if err != nil {
		return TaskListResponse{}, err
	}

	return response, nil
}

// CompleteTask marks an open task done and resolves its source alert when linked.
func (s *Service) CompleteTask(ctx context.Context, principal auth.Principal, taskID string) (TaskView, error) {
	return s.transitionTask(ctx, principal, taskID, "DONE")
}

// CancelTask marks an open task cancelled.
func (s *Service) CancelTask(ctx context.Context, principal auth.Principal, taskID string) (TaskView, error) {
	return s.transitionTask(ctx, principal, taskID, "CANCELLED")
}

func (s *Service) transitionTask(ctx context.Context, principal auth.Principal, taskID string, status string) (TaskView, error) {
	if err := s.validate(); err != nil {
		return TaskView{}, err
	}
	if err := validateTaskPrincipal(principal); err != nil {
		return TaskView{}, err
	}
	taskID, err := requireTaskUUID(taskID)
	if err != nil {
		return TaskView{}, fmt.Errorf("%w: task_id", ErrTaskInvalid)
	}

	var task TaskView
	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		current, err := queryTaskForUpdate(txCtx, tx, taskID)
		if err != nil {
			return err
		}
		if err := authorizeOutlet(txCtx, tx, principal, current.OutletID); err != nil {
			return err
		}
		if current.Status != "OPEN" {
			return fmt.Errorf("%w: only OPEN tasks can transition", ErrTaskConflict)
		}

		task, err = updateTaskStatus(txCtx, tx, taskID, status)
		if err != nil {
			return err
		}
		if status == "DONE" && task.AlertID != nil {
			if err := markSourceAlertResolved(txCtx, tx, *task.AlertID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return TaskView{}, err
	}

	return task, nil
}

// HandleCreateTask processes POST /v1/tasks.
func (s *Service) HandleCreateTask(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeTaskError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request CreateTaskRequest
	if err := decodeTaskJSON(r, &request); err != nil {
		writeTaskError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	response, err := s.CreateTask(r.Context(), principal, request)
	if err != nil {
		writeTaskServiceError(w, err)
		return
	}

	writeTaskJSON(w, http.StatusCreated, response)
}

// HandleListTasks processes GET /v1/tasks.
func (s *Service) HandleListTasks(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeTaskError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	request, err := parseListTasksRequest(r)
	if err != nil {
		writeTaskError(w, http.StatusBadRequest, err.Error())
		return
	}

	response, err := s.ListTasks(r.Context(), principal, request)
	if err != nil {
		writeTaskServiceError(w, err)
		return
	}

	writeTaskJSON(w, http.StatusOK, response)
}

// HandleCompleteTask processes POST /v1/tasks/{id}/complete.
func (s *Service) HandleCompleteTask(w http.ResponseWriter, r *http.Request) {
	s.handleTaskTransition(w, r, s.CompleteTask)
}

// HandleCancelTask processes POST /v1/tasks/{id}/cancel.
func (s *Service) HandleCancelTask(w http.ResponseWriter, r *http.Request) {
	s.handleTaskTransition(w, r, s.CancelTask)
}

func (s *Service) handleTaskTransition(w http.ResponseWriter, r *http.Request, fn func(context.Context, auth.Principal, string) (TaskView, error)) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeTaskError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	task, err := fn(r.Context(), principal, chi.URLParam(r, "id"))
	if err != nil {
		writeTaskServiceError(w, err)
		return
	}

	writeTaskJSON(w, http.StatusOK, map[string]TaskView{"task": task})
}

func (s *Service) validate() error {
	if s == nil || s.database == nil {
		return fmt.Errorf("task service is not configured")
	}

	return nil
}

func validateTaskPrincipal(principal auth.Principal) error {
	if strings.TrimSpace(principal.UserID) == "" || strings.TrimSpace(principal.OrgID) == "" || strings.TrimSpace(principal.Role) == "" {
		return fmt.Errorf("%w: principal", ErrTaskInvalid)
	}
	if _, err := requireTaskUUID(principal.UserID); err != nil {
		return fmt.Errorf("%w: user_id", ErrTaskInvalid)
	}
	if _, err := requireTaskUUID(principal.OrgID); err != nil {
		return fmt.Errorf("%w: org_id", ErrTaskInvalid)
	}

	return nil
}

func normalizeCreateTaskRequest(request CreateTaskRequest) (CreateTaskRequest, error) {
	var err error
	request.OutletID, err = requireTaskUUID(request.OutletID)
	if err != nil {
		return CreateTaskRequest{}, fmt.Errorf("%w: outlet_id", ErrTaskInvalid)
	}
	request.AssigneeStaffID, err = requireTaskUUID(request.AssigneeStaffID)
	if err != nil {
		return CreateTaskRequest{}, fmt.Errorf("%w: assignee_staff_id", ErrTaskInvalid)
	}
	if request.AlertID != nil {
		alertID, err := requireTaskUUID(*request.AlertID)
		if err != nil {
			return CreateTaskRequest{}, fmt.Errorf("%w: alert_id", ErrTaskInvalid)
		}
		request.AlertID = &alertID
	}

	request.Title = strings.TrimSpace(request.Title)
	if request.Title == "" || len(request.Title) > maxTaskTitleLength {
		return CreateTaskRequest{}, fmt.Errorf("%w: title", ErrTaskInvalid)
	}
	request.Detail = strings.TrimSpace(request.Detail)
	if request.Detail == "" || len(request.Detail) > maxTaskDetailLength {
		return CreateTaskRequest{}, fmt.Errorf("%w: detail", ErrTaskInvalid)
	}
	if request.Attachment != nil {
		attachment, err := normalizeTaskAttachmentRequest(*request.Attachment)
		if err != nil {
			return CreateTaskRequest{}, err
		}
		request.Attachment = &attachment
	}

	return request, nil
}

func normalizeTaskAttachmentRequest(request TaskAttachmentRequest) (TaskAttachmentRequest, error) {
	request.Filename = safeAttachmentFilename(request.Filename)
	if request.Filename == "" {
		return TaskAttachmentRequest{}, fmt.Errorf("%w: attachment filename", ErrTaskInvalid)
	}
	request.ContentType = strings.TrimSpace(request.ContentType)
	if request.ContentType == "" {
		request.ContentType = "application/octet-stream"
	}
	if _, _, err := mime.ParseMediaType(request.ContentType); err != nil {
		return TaskAttachmentRequest{}, fmt.Errorf("%w: attachment content_type", ErrTaskInvalid)
	}
	if len(request.ContentType) > 255 {
		return TaskAttachmentRequest{}, fmt.Errorf("%w: attachment content_type", ErrTaskInvalid)
	}

	return request, nil
}

func normalizeListTasksRequest(request ListTasksRequest) (ListTasksRequest, error) {
	var err error
	if request.OutletID != "" {
		request.OutletID, err = requireTaskUUID(request.OutletID)
		if err != nil {
			return ListTasksRequest{}, fmt.Errorf("%w: outlet_id", ErrTaskInvalid)
		}
	}
	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))
	switch request.Status {
	case "", "OPEN", "DONE", "CANCELLED":
	default:
		return ListTasksRequest{}, fmt.Errorf("%w: status", ErrTaskInvalid)
	}
	if request.Limit == 0 {
		request.Limit = defaultTaskListLimit
	}
	if request.Limit < 0 || request.Limit > maxTaskListLimit {
		return ListTasksRequest{}, fmt.Errorf("%w: limit", ErrTaskInvalid)
	}

	return request, nil
}

func parseListTasksRequest(r *http.Request) (ListTasksRequest, error) {
	values := r.URL.Query()
	request := ListTasksRequest{
		OutletID: strings.TrimSpace(values.Get("outlet_id")),
		Status:   strings.TrimSpace(values.Get("status")),
	}
	if rawLimit := strings.TrimSpace(values.Get("limit")); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil {
			return ListTasksRequest{}, fmt.Errorf("limit must be an integer")
		}
		request.Limit = limit
	}

	return normalizeListTasksRequest(request)
}

func authorizeOutlet(ctx context.Context, tx pgx.Tx, principal auth.Principal, outletID string) error {
	role := strings.ToUpper(strings.TrimSpace(principal.Role))
	switch role {
	case auth.RoleOwner, auth.RoleAdmin:
		var exists bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM outlets
				WHERE id = $1::uuid
			)
		`, outletID).Scan(&exists); err != nil {
			return fmt.Errorf("authorize owner outlet: %w", err)
		}
		if !exists {
			return ErrTaskForbidden
		}
		return nil
	case auth.RoleManager:
		var exists bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM user_outlet_access
				WHERE user_id = $1::uuid
				  AND outlet_id = $2::uuid
			)
		`, principal.UserID, outletID).Scan(&exists); err != nil {
			return fmt.Errorf("authorize manager outlet: %w", err)
		}
		if !exists {
			return ErrTaskForbidden
		}
		return nil
	default:
		return ErrTaskForbidden
	}
}

func ensureAssigneeInOutlet(ctx context.Context, tx pgx.Tx, staffID string, outletID string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM staff
			WHERE id = $1::uuid
			  AND current_outlet_id = $2::uuid
			  AND status = 'ACTIVE'
		)
	`, staffID, outletID).Scan(&exists); err != nil {
		return fmt.Errorf("verify task assignee: %w", err)
	}
	if !exists {
		return fmt.Errorf("%w: assignee_staff_id", ErrTaskInvalid)
	}

	return nil
}

func ensureAlertInOutlet(ctx context.Context, tx pgx.Tx, alertID string, outletID string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM alerts
			WHERE id = $1::uuid
			  AND outlet_id = $2::uuid
		)
	`, alertID, outletID).Scan(&exists); err != nil {
		return fmt.Errorf("verify task alert: %w", err)
	}
	if !exists {
		return fmt.Errorf("%w: alert_id", ErrTaskInvalid)
	}

	return nil
}

func insertTask(ctx context.Context, tx pgx.Tx, request CreateTaskRequest) (TaskView, error) {
	alertID := ""
	if request.AlertID != nil {
		alertID = *request.AlertID
	}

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
			NULLIF($2, '')::uuid,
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
			created_at,
			completed_at,
			attachment_object_key,
			attachment_filename,
			attachment_content_type
	`, request.OutletID, alertID, request.AssigneeStaffID, request.Title, request.Detail, nullableTaskTimeString(request.DueAt))

	task, err := scanTask(row)
	if err != nil {
		return TaskView{}, fmt.Errorf("insert task: %w", err)
	}

	return task, nil
}

func updateTaskAttachment(ctx context.Context, tx pgx.Tx, taskID string, attachment TaskAttachmentView) error {
	tag, err := tx.Exec(ctx, `
		UPDATE tasks
		SET attachment_object_key = $2,
		    attachment_filename = $3,
		    attachment_content_type = $4
		WHERE id = $1::uuid
	`, taskID, attachment.ObjectKey, attachment.Filename, attachment.ContentType)
	if err != nil {
		return fmt.Errorf("update task attachment: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrTaskNotFound
	}

	return nil
}

func queryTasks(ctx context.Context, tx pgx.Tx, principal auth.Principal, request ListTasksRequest) ([]TaskView, error) {
	where := []string{"TRUE"}
	args := []any{}
	addFilter := func(condition string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(condition, len(args)))
	}

	if request.OutletID != "" {
		addFilter("outlet_id = $%d::uuid", request.OutletID)
	}
	if request.Status != "" {
		addFilter("status = $%d", request.Status)
	}
	if strings.EqualFold(principal.Role, auth.RoleManager) {
		addFilter(`EXISTS (
			SELECT 1
			FROM user_outlet_access uoa
			WHERE uoa.org_id = tasks.org_id
			  AND uoa.user_id = $%d::uuid
			  AND uoa.outlet_id = tasks.outlet_id
		)`, principal.UserID)
	}

	args = append(args, request.Limit)
	query := fmt.Sprintf(`
		SELECT
			id::text,
			outlet_id::text,
			alert_id::text,
			assignee_staff_id::text,
			title,
			detail,
			status,
			due_at,
			created_at,
			completed_at,
			attachment_object_key,
			attachment_filename,
			attachment_content_type
		FROM tasks
		WHERE %s
		ORDER BY due_at ASC NULLS LAST, created_at DESC, id DESC
		LIMIT $%d
	`, strings.Join(where, " AND "), len(args))

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	tasks := []TaskView{}
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list task rows: %w", err)
	}

	return tasks, nil
}

func queryTaskForUpdate(ctx context.Context, tx pgx.Tx, taskID string) (TaskView, error) {
	row := tx.QueryRow(ctx, `
		SELECT
			id::text,
			outlet_id::text,
			alert_id::text,
			assignee_staff_id::text,
			title,
			detail,
			status,
			due_at,
			created_at,
			completed_at,
			attachment_object_key,
			attachment_filename,
			attachment_content_type
		FROM tasks
		WHERE id = $1::uuid
		FOR UPDATE
	`, taskID)

	task, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TaskView{}, ErrTaskNotFound
		}
		return TaskView{}, err
	}

	return task, nil
}

func updateTaskStatus(ctx context.Context, tx pgx.Tx, taskID string, status string) (TaskView, error) {
	row := tx.QueryRow(ctx, `
		UPDATE tasks
		SET status = $2,
		    completed_at = CASE WHEN $2 = 'DONE' THEN now() ELSE completed_at END
		WHERE id = $1::uuid
		RETURNING
			id::text,
			outlet_id::text,
			alert_id::text,
			assignee_staff_id::text,
			title,
			detail,
			status,
			due_at,
			created_at,
			completed_at,
			attachment_object_key,
			attachment_filename,
			attachment_content_type
	`, taskID, status)

	task, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TaskView{}, ErrTaskNotFound
		}
		return TaskView{}, fmt.Errorf("update task status: %w", err)
	}

	return task, nil
}

func markSourceAlertResolved(ctx context.Context, tx pgx.Tx, alertID string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE alerts
		SET status = 'RESOLVED',
		    reviewed_at = COALESCE(reviewed_at, now())
		WHERE id = $1::uuid
	`, alertID); err != nil {
		return fmt.Errorf("resolve source alert: %w", err)
	}

	return nil
}

type taskScanner interface {
	Scan(dest ...any) error
}

func scanTask(scanner taskScanner) (TaskView, error) {
	var task TaskView
	var alertID pgtype.Text
	var dueAt pgtype.Timestamptz
	var completedAt pgtype.Timestamptz
	var attachmentKey pgtype.Text
	var attachmentFilename pgtype.Text
	var attachmentContentType pgtype.Text

	if err := scanner.Scan(
		&task.ID,
		&task.OutletID,
		&alertID,
		&task.AssigneeStaffID,
		&task.Title,
		&task.Detail,
		&task.Status,
		&dueAt,
		&task.CreatedAt,
		&completedAt,
		&attachmentKey,
		&attachmentFilename,
		&attachmentContentType,
	); err != nil {
		return TaskView{}, fmt.Errorf("scan task: %w", err)
	}
	task.AlertID = taskTextPtr(alertID)
	task.DueAt = taskTimePtr(dueAt)
	task.CompletedAt = taskTimePtr(completedAt)
	if attachmentKey.Valid {
		task.Attachment = &TaskAttachmentView{
			ObjectKey:   attachmentKey.String,
			Filename:    attachmentFilename.String,
			ContentType: attachmentContentType.String,
		}
	}

	return task, nil
}

func decodeTaskJSON(r *http.Request, destination any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(destination)
}

func writeTaskServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrTaskNotFound):
		writeTaskError(w, http.StatusNotFound, "task not found")
	case errors.Is(err, ErrTaskForbidden):
		writeTaskError(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrTaskConflict):
		writeTaskError(w, http.StatusConflict, "task conflict")
	case errors.Is(err, ErrTaskInvalid), errors.Is(err, storage.ErrInvalidPresignRequest):
		writeTaskError(w, http.StatusBadRequest, "invalid task request")
	default:
		writeTaskError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeTaskError(w http.ResponseWriter, status int, message string) {
	writeTaskJSON(w, status, map[string]string{"error": message})
}

func writeTaskJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write task json response", "error", err)
	}
}

func nullableTaskTimeString(value time.Time) string {
	if value.IsZero() {
		return ""
	}

	return value.UTC().Format(time.RFC3339Nano)
}

func taskTextPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	text := value.String

	return &text
}

func taskTimePtr(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	instant := value.Time

	return &instant
}

func taskAttachmentObjectKey(orgID string, outletID string, taskID string, filename string) string {
	return strings.Join([]string{
		"orgs",
		orgID,
		"outlets",
		outletID,
		"tasks",
		taskID,
		filename,
	}, "/")
}

func safeAttachmentFilename(filename string) string {
	filename = strings.TrimSpace(strings.ReplaceAll(filename, "\\", "/"))
	filename = path.Base(filename)
	if filename == "." || filename == "/" {
		return ""
	}

	var builder strings.Builder
	builder.Grow(len(filename))
	lastWasSeparator := false
	for _, char := range filename {
		switch {
		case char >= 'a' && char <= 'z',
			char >= 'A' && char <= 'Z',
			char >= '0' && char <= '9',
			char == '.',
			char == '-',
			char == '_':
			builder.WriteRune(char)
			lastWasSeparator = false
		case char == ' ':
			if !lastWasSeparator {
				builder.WriteByte('_')
				lastWasSeparator = true
			}
		}
		if builder.Len() >= maxAttachmentFilenameSize {
			break
		}
	}

	cleaned := strings.Trim(builder.String(), "._-")
	if cleaned == "" {
		return ""
	}

	return cleaned
}

func requireTaskUUID(value string) (string, error) {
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
			if !isTaskLowerHex(char) {
				return "", fmt.Errorf("uuid hex")
			}
		}
	}

	return value, nil
}

func isTaskLowerHex(char rune) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f'
}
