package auth

import (
	"strings"
	"testing"
	"time"
)

const testJWTSecret = "test-secret-with-enough-entropy-for-local-use"

func TestAccessTokenRoundTripCarriesTenantPrincipal(t *testing.T) {
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	service := newTestTokenService(t, now)
	principal := Principal{
		UserID: "user_123",
		OrgID:  "org_456",
		Role:   "OWNER",
	}

	token, err := service.IssueAccessToken(principal)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	claims, err := service.ParseAccessToken(token)
	if err != nil {
		t.Fatalf("ParseAccessToken: %v", err)
	}

	if claims.UserID != principal.UserID {
		t.Fatalf("UserID = %q, want %q", claims.UserID, principal.UserID)
	}
	if claims.OrgID != principal.OrgID {
		t.Fatalf("OrgID = %q, want %q", claims.OrgID, principal.OrgID)
	}
	if claims.Role != principal.Role {
		t.Fatalf("Role = %q, want %q", claims.Role, principal.Role)
	}
	if claims.Kind != TokenKindAccess {
		t.Fatalf("Kind = %q, want %q", claims.Kind, TokenKindAccess)
	}
}

func TestRefreshTokenRoundTripCarriesRefreshKind(t *testing.T) {
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	service := newTestTokenService(t, now)

	token, err := service.IssueRefreshToken(Principal{
		UserID: "user_123",
		OrgID:  "org_456",
		Role:   "OWNER",
	})
	if err != nil {
		t.Fatalf("IssueRefreshToken: %v", err)
	}

	claims, err := service.ParseRefreshToken(token)
	if err != nil {
		t.Fatalf("ParseRefreshToken: %v", err)
	}
	if claims.Kind != TokenKindRefresh {
		t.Fatalf("Kind = %q, want %q", claims.Kind, TokenKindRefresh)
	}
	if _, err := service.ParseAccessToken(token); err == nil {
		t.Fatal("ParseAccessToken with refresh token: expected error")
	}
}

func TestDeviceTokenRoundTripCarriesDevicePrincipal(t *testing.T) {
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	service := newTestTokenService(t, now)
	principal := DevicePrincipal{
		DeviceID:     "device_123",
		OrgID:        "org_456",
		OutletID:     "outlet_789",
		TokenVersion: 3,
	}

	token, err := service.IssueDeviceToken(principal)
	if err != nil {
		t.Fatalf("IssueDeviceToken: %v", err)
	}

	claims, err := service.ParseDeviceToken(token)
	if err != nil {
		t.Fatalf("ParseDeviceToken: %v", err)
	}
	if claims.Kind != TokenKindDevice {
		t.Fatalf("Kind = %q, want %q", claims.Kind, TokenKindDevice)
	}
	if claims.DeviceID != principal.DeviceID {
		t.Fatalf("DeviceID = %q, want %q", claims.DeviceID, principal.DeviceID)
	}
	if claims.OrgID != principal.OrgID {
		t.Fatalf("OrgID = %q, want %q", claims.OrgID, principal.OrgID)
	}
	if claims.OutletID != principal.OutletID {
		t.Fatalf("OutletID = %q, want %q", claims.OutletID, principal.OutletID)
	}
	if claims.TokenVersion != principal.TokenVersion {
		t.Fatalf("TokenVersion = %d, want %d", claims.TokenVersion, principal.TokenVersion)
	}
	if _, err := service.ParseAccessToken(token); err == nil {
		t.Fatal("ParseAccessToken with device token: expected error")
	}
}

func TestStaffSessionTokenRoundTripCarriesActorPrincipal(t *testing.T) {
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	service := newTestTokenService(t, now)
	principal := StaffPrincipal{
		StaffID:  "staff_123",
		OrgID:    "org_456",
		OutletID: "outlet_789",
		DeviceID: "device_abc",
		Role:     "CASHIER",
	}

	token, err := service.IssueStaffSessionToken(principal)
	if err != nil {
		t.Fatalf("IssueStaffSessionToken: %v", err)
	}

	claims, err := service.ParseStaffSessionToken(token)
	if err != nil {
		t.Fatalf("ParseStaffSessionToken: %v", err)
	}
	if claims.Kind != TokenKindStaff {
		t.Fatalf("Kind = %q, want %q", claims.Kind, TokenKindStaff)
	}
	if claims.StaffID != principal.StaffID {
		t.Fatalf("StaffID = %q, want %q", claims.StaffID, principal.StaffID)
	}
	if claims.OrgID != principal.OrgID {
		t.Fatalf("OrgID = %q, want %q", claims.OrgID, principal.OrgID)
	}
	if claims.OutletID != principal.OutletID {
		t.Fatalf("OutletID = %q, want %q", claims.OutletID, principal.OutletID)
	}
	if claims.DeviceID != principal.DeviceID {
		t.Fatalf("DeviceID = %q, want %q", claims.DeviceID, principal.DeviceID)
	}
	if claims.Role != principal.Role {
		t.Fatalf("Role = %q, want %q", claims.Role, principal.Role)
	}
	if _, err := service.ParseDeviceToken(token); err == nil {
		t.Fatal("ParseDeviceToken with staff session token: expected error")
	}
}

func TestTamperedJWTRejected(t *testing.T) {
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	service := newTestTokenService(t, now)

	token, err := service.IssueAccessToken(Principal{
		UserID: "user_123",
		OrgID:  "org_456",
		Role:   "OWNER",
	})
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[1] == "" {
		t.Fatalf("issued token has unexpected JWT shape: %q", token)
	}
	replacement := "a"
	if strings.HasPrefix(parts[1], replacement) {
		replacement = "b"
	} else {
		replacement = "a"
	}
	parts[1] = replacement + parts[1][1:]
	tampered := strings.Join(parts, ".")

	if _, err := service.ParseAccessToken(tampered); err == nil {
		t.Fatal("ParseAccessToken tampered token: expected error")
	}
}

func TestExpiredJWTRejected(t *testing.T) {
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	service := newTestTokenService(t, now)

	token, err := service.IssueAccessToken(Principal{
		UserID: "user_123",
		OrgID:  "org_456",
		Role:   "OWNER",
	})
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	service.now = func() time.Time {
		return now.Add(AccessTokenTTL + time.Second)
	}
	if _, err := service.ParseAccessToken(token); err == nil {
		t.Fatal("ParseAccessToken expired token: expected error")
	}
}

func newTestTokenService(t *testing.T, now time.Time) *TokenService {
	t.Helper()

	service, err := NewTokenService(testJWTSecret)
	if err != nil {
		t.Fatalf("NewTokenService: %v", err)
	}
	service.now = func() time.Time {
		return now
	}

	return service
}
