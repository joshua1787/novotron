package auth

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type tokenRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
}

type pairCodeRequest struct {
	OutletID string `json:"outlet_id"`
}

type pairCodeResponse struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

type pairDeviceRequest struct {
	Code      string `json:"code"`
	PublicKey string `json:"public_key"`
}

type pairDeviceResponse struct {
	DeviceID    string `json:"device_id"`
	DeviceToken string `json:"device_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

type staffClockInRequest struct {
	StaffID string `json:"staff_id"`
	PIN     string `json:"pin"`
}

type staffSessionResponse struct {
	StaffID           string `json:"staff_id"`
	StaffSessionToken string `json:"staff_session_token"`
	TokenType         string `json:"token_type"`
	ExpiresIn         int64  `json:"expires_in"`
}

// HandleLogin processes POST /v1/auth/login.
func (s *Service) HandleLogin(w http.ResponseWriter, r *http.Request) {
	var request loginRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	pair, err := s.Login(r.Context(), request.Email, request.Password)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	writeTokenPair(w, http.StatusOK, pair)
}

// HandleRefresh processes POST /v1/auth/refresh.
func (s *Service) HandleRefresh(w http.ResponseWriter, r *http.Request) {
	refreshToken, ok := refreshTokenFromRequest(w, r)
	if !ok {
		return
	}

	pair, err := s.Refresh(r.Context(), refreshToken)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	writeTokenPair(w, http.StatusOK, pair)
}

// HandleLogout processes POST /v1/auth/logout.
func (s *Service) HandleLogout(w http.ResponseWriter, r *http.Request) {
	refreshToken, ok := refreshTokenFromRequest(w, r)
	if !ok {
		return
	}

	if err := s.Logout(r.Context(), refreshToken); err != nil {
		writeAuthError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// HandleCreateDevicePairCode processes POST /v1/devices/pair-code.
func (s *Service) HandleCreateDevicePairCode(w http.ResponseWriter, r *http.Request) {
	var request pairCodeRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	pairCode, err := s.CreateDevicePairCode(r.Context(), principal, request.OutletID)
	if err != nil {
		writeDevicePairingError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, pairCodeResponse(pairCode))
}

// HandlePairDevice processes POST /v1/devices/pair.
func (s *Service) HandlePairDevice(w http.ResponseWriter, r *http.Request) {
	var request pairDeviceRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	pairing, err := s.PairDevice(r.Context(), request.Code, request.PublicKey)
	if err != nil {
		writeDevicePairingError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, pairDeviceResponse{
		DeviceID:    pairing.DeviceID,
		DeviceToken: pairing.DeviceToken,
		TokenType:   "Bearer",
		ExpiresIn:   pairing.ExpiresIn,
	})
}

// HandleRevokeDevice processes POST /v1/devices/{id}/revoke.
func (s *Service) HandleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	if err := s.RevokeDevice(r.Context(), principal, chi.URLParam(r, "id")); err != nil {
		writeDeviceManagementError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// HandleStaffClockIn processes POST /v1/staff/clock-in on a paired device.
func (s *Service) HandleStaffClockIn(w http.ResponseWriter, r *http.Request) {
	var request staffClockInRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	device, ok := DevicePrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "device authentication required")
		return
	}

	session, err := s.ClockInStaff(r.Context(), device, request.StaffID, request.PIN)
	if err != nil {
		writeStaffSessionError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, staffSessionResponse{
		StaffID:           session.StaffID,
		StaffSessionToken: session.Token,
		TokenType:         "Bearer",
		ExpiresIn:         session.ExpiresIn,
	})
}

func refreshTokenFromRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	var request tokenRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return "", false
	}

	refreshToken := strings.TrimSpace(request.RefreshToken)
	if refreshToken == "" {
		writeError(w, http.StatusBadRequest, "refresh_token is required")
		return "", false
	}

	return refreshToken, true
}

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}

	return nil
}

func writeTokenPair(w http.ResponseWriter, status int, pair TokenPair) {
	writeJSON(w, status, tokenResponse{
		AccessToken:  pair.AccessToken,
		RefreshToken: pair.RefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    pair.ExpiresIn,
	})
}

func writeAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCredentials), errors.Is(err, ErrInvalidRefreshToken):
		writeError(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, ErrLoginRateLimited):
		writeError(w, http.StatusTooManyRequests, "too many login attempts")
	case errors.Is(err, ErrLoginLocked):
		writeError(w, http.StatusLocked, "login temporarily locked")
	default:
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeDevicePairingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidPairCode):
		writeError(w, http.StatusUnauthorized, "invalid pair code")
	case errors.Is(err, ErrExpiredPairCode):
		writeError(w, http.StatusGone, "expired pair code")
	default:
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeDeviceManagementError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrDeviceNotFound):
		writeError(w, http.StatusNotFound, "device not found")
	default:
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeStaffSessionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidStaffPIN):
		writeError(w, http.StatusUnauthorized, "invalid staff credentials")
	default:
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write auth json response", "error", err)
	}
}
