package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/db"
)

const (
	// StaffSessionHeader carries the short staff-session token alongside device auth.
	StaffSessionHeader = "X-Staff-Session-Token"

	// RoleOwner can administer an organization.
	RoleOwner = "OWNER"
	// RoleManager can operate manager-level workflows.
	RoleManager = "MANAGER"
	// RoleAdmin can administer the platform.
	RoleAdmin = "ADMIN"
)

var errDeviceWipeLocal = errors.New("device must wipe local data")

// AuthMiddleware validates bearer access tokens and stores tenant identity on
// the request context. db.DB.Tx then applies this tenant to app.current_org.
func AuthMiddleware(tokens *TokenService) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bearer, err := bearerToken(r.Header.Get("Authorization"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
			if tokens == nil {
				http.Error(w, "auth token service is not configured", http.StatusInternalServerError)
				return
			}

			claims, err := tokens.ParseAccessToken(bearer)
			if err != nil {
				http.Error(w, "invalid bearer token", http.StatusUnauthorized)
				return
			}

			principal := Principal{
				UserID: claims.UserID,
				OrgID:  claims.OrgID,
				Role:   claims.Role,
			}
			ctx := ContextWithPrincipal(r.Context(), principal)
			ctx = db.ContextWithTenant(ctx, principal.OrgID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// DeviceAuthMiddleware validates paired device tokens against current device state.
func DeviceAuthMiddleware(database *db.DB, tokens *TokenService) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bearer, err := bearerToken(r.Header.Get("Authorization"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
			if database == nil || database.Pool() == nil || tokens == nil {
				http.Error(w, "device auth is not configured", http.StatusInternalServerError)
				return
			}

			claims, err := tokens.ParseDeviceToken(bearer)
			if err != nil {
				http.Error(w, "invalid device token", http.StatusUnauthorized)
				return
			}

			principal, err := activeDevicePrincipal(r.Context(), database, claims)
			if err != nil {
				if errors.Is(err, errDeviceWipeLocal) {
					writeDeviceWipeLocal(w)
					return
				}

				http.Error(w, "invalid device token", http.StatusUnauthorized)
				return
			}

			ctx := ContextWithDevicePrincipal(r.Context(), principal)
			ctx = db.ContextWithTenant(ctx, principal.OrgID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// StaffSessionMiddleware validates the staff session token used to stamp event actors.
func StaffSessionMiddleware(tokens *TokenService) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := strings.TrimSpace(r.Header.Get(StaffSessionHeader))
			if token == "" {
				http.Error(w, "staff session token is required", http.StatusUnauthorized)
				return
			}
			if tokens == nil {
				http.Error(w, "staff token service is not configured", http.StatusInternalServerError)
				return
			}

			claims, err := tokens.ParseStaffSessionToken(token)
			if err != nil {
				http.Error(w, "invalid staff session token", http.StatusUnauthorized)
				return
			}

			principal := StaffPrincipal{
				StaffID:  claims.StaffID,
				OrgID:    claims.OrgID,
				OutletID: claims.OutletID,
				DeviceID: claims.DeviceID,
				Role:     claims.Role,
			}
			if device, ok := DevicePrincipalFromContext(r.Context()); ok {
				if principal.OrgID != device.OrgID || principal.OutletID != device.OutletID || principal.DeviceID != device.DeviceID {
					http.Error(w, "staff session does not match device", http.StatusForbidden)
					return
				}
			}

			ctx := ContextWithStaffPrincipal(r.Context(), principal)
			ctx = db.ContextWithTenant(ctx, principal.OrgID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireOwner allows organization owners and platform admins.
func RequireOwner(next http.Handler) http.Handler {
	return requireRole(next, RoleOwner, RoleAdmin)
}

// RequireManager allows manager-level roles and above.
func RequireManager(next http.Handler) http.Handler {
	return requireRole(next, RoleOwner, RoleManager, RoleAdmin)
}

func requireRole(next http.Handler, allowedRoles ...string) http.Handler {
	allowed := map[string]struct{}{}
	for _, role := range allowedRoles {
		allowed[normalizeRole(role)] = struct{}{}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := PrincipalFromContext(r.Context())
		if !ok {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}

		if _, ok := allowed[normalizeRole(principal.Role)]; !ok {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func activeDevicePrincipal(ctx context.Context, database *db.DB, claims *DeviceClaims) (DevicePrincipal, error) {
	principal := DevicePrincipal{
		DeviceID:     claims.DeviceID,
		OrgID:        claims.OrgID,
		OutletID:     claims.OutletID,
		TokenVersion: claims.TokenVersion,
	}
	if err := principal.validate(); err != nil {
		return DevicePrincipal{}, err
	}

	var currentStatus string
	var currentOutletID string
	var currentTokenVersion int
	err := database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(txCtx, `
			SELECT status, outlet_id::text, token_version
			FROM devices
			WHERE id = $1
		`, principal.DeviceID).Scan(&currentStatus, &currentOutletID, &currentTokenVersion)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return DevicePrincipal{}, errDeviceWipeLocal
		}

		return DevicePrincipal{}, err
	}
	if currentStatus != activeDeviceStatus || principal.TokenVersion < currentTokenVersion {
		return DevicePrincipal{}, errDeviceWipeLocal
	}
	if principal.TokenVersion != currentTokenVersion || principal.OutletID != currentOutletID {
		return DevicePrincipal{}, fmt.Errorf("device token does not match current device state")
	}

	return principal, nil
}

func writeDeviceWipeLocal(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":  "device revoked",
		"signal": "WIPE_LOCAL",
	})
}

func bearerToken(header string) (string, error) {
	fields := strings.Fields(header)
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return "", fmt.Errorf("authorization bearer token is required")
	}

	token := strings.TrimSpace(fields[1])
	if token == "" {
		return "", fmt.Errorf("authorization bearer token is required")
	}

	return token, nil
}

func normalizeRole(role string) string {
	return strings.ToUpper(strings.TrimSpace(role))
}
