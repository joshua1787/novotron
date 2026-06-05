package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

const currentOrgSetting = "app.current_org"

type tenantContextKey struct{}

// ContextWithTenant stores a tenant org ID on ctx for DB.Tx.
func ContextWithTenant(ctx context.Context, orgID string) context.Context {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return ctx
	}

	return context.WithValue(ctx, tenantContextKey{}, orgID)
}

// TenantFromContext returns the tenant org ID stored on ctx, if present.
func TenantFromContext(ctx context.Context) (string, bool) {
	orgID, ok := ctx.Value(tenantContextKey{}).(string)
	if !ok || orgID == "" {
		return "", false
	}

	return orgID, true
}

// WithTenant applies the tenant org ID to tx using a transaction-local setting.
func WithTenant(ctx context.Context, tx pgx.Tx, orgID string) (context.Context, error) {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return ctx, fmt.Errorf("tenant org ID is required")
	}

	if _, err := tx.Exec(ctx, `SELECT set_config($1, $2, true)`, currentOrgSetting, orgID); err != nil {
		return ctx, fmt.Errorf("set tenant context: %w", err)
	}

	return ContextWithTenant(ctx, orgID), nil
}
