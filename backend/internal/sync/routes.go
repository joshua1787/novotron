package sync

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"novotron/backend/internal/auth"
)

// HandlePush processes POST /v1/sync/push for authenticated devices.
func (s *Service) HandlePush(w http.ResponseWriter, r *http.Request) {
	var request PushRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeSyncError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	device, ok := auth.DevicePrincipalFromContext(r.Context())
	if !ok {
		writeSyncError(w, http.StatusUnauthorized, "device authentication required")
		return
	}

	var staff *auth.StaffPrincipal
	if principal, ok := auth.StaffPrincipalFromContext(r.Context()); ok {
		staff = &principal
	}
	response, err := s.Push(r.Context(), device, staff, request)
	if err != nil {
		writePushError(w, err)
		return
	}

	writeSyncJSON(w, http.StatusOK, response)
}

func writePushError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrBatchOutOfOrder), errors.Is(err, ErrDeviceMismatch):
		writeSyncError(w, http.StatusBadRequest, err.Error())
	default:
		writeSyncError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeSyncError(w http.ResponseWriter, status int, message string) {
	writeSyncJSON(w, status, map[string]string{"error": message})
}

func writeSyncJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write sync json response", "error", err)
	}
}
