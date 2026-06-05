package auth

import "context"

type principalContextKey struct{}
type devicePrincipalContextKey struct{}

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

// ContextWithDevicePrincipal stores the authenticated hardware principal on ctx.
func ContextWithDevicePrincipal(ctx context.Context, principal DevicePrincipal) context.Context {
	return context.WithValue(ctx, devicePrincipalContextKey{}, principal)
}

// DevicePrincipalFromContext returns the authenticated hardware principal, if present.
func DevicePrincipalFromContext(ctx context.Context) (DevicePrincipal, bool) {
	principal, ok := ctx.Value(devicePrincipalContextKey{}).(DevicePrincipal)
	if !ok {
		return DevicePrincipal{}, false
	}
	if err := principal.validate(); err != nil {
		return DevicePrincipal{}, false
	}

	return principal, true
}
