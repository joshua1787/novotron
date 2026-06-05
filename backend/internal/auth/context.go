package auth

import "context"

type principalContextKey struct{}

// ContextWithPrincipal stores the authenticated tenant principal on ctx.
func ContextWithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, principal)
}

// PrincipalFromContext returns the authenticated tenant principal, if present.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(Principal)
	if !ok {
		return Principal{}, false
	}
	if err := principal.validate(); err != nil {
		return Principal{}, false
	}

	return principal, true
}
