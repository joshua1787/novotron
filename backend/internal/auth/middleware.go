package auth

import (
	"fmt"
	"net/http"
	"strings"

	"novotron/backend/internal/db"
)

const (
	// RoleOwner can administer an organization.
	RoleOwner = "OWNER"
	// RoleManager can operate manager-level workflows.
	RoleManager = "MANAGER"
	// RoleAdmin can administer the platform.
	RoleAdmin = "ADMIN"
)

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
