package auth

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	tokenIssuer       = "novotron-api"
	minJWTSecretBytes = 32

	// AccessTokenTTL is the lifetime for API bearer tokens.
	AccessTokenTTL = 15 * time.Minute
	// RefreshTokenTTL is the lifetime for refresh tokens.
	RefreshTokenTTL = 30 * 24 * time.Hour
	// DeviceTokenTTL is the lifetime for paired device tokens.
	DeviceTokenTTL = 365 * 24 * time.Hour
	// StaffSessionTokenTTL is the lifetime for staff sessions on a paired device.
	StaffSessionTokenTTL = 12 * time.Hour
)

// TokenKind identifies how a signed token may be used.
type TokenKind string

const (
	TokenKindAccess  TokenKind = "access"
	TokenKindRefresh TokenKind = "refresh"
	TokenKindDevice  TokenKind = "device"
	TokenKindStaff   TokenKind = "staff_session"
)

// Principal is the tenant-scoped user identity carried in auth tokens.
type Principal struct {
	UserID string
	OrgID  string
	Role   string
}

// DevicePrincipal is the tenant-scoped hardware identity carried in device tokens.
type DevicePrincipal struct {
	DeviceID     string
	OrgID        string
	OutletID     string
	TokenVersion int
}

// StaffPrincipal is the tenant-scoped actor identity carried in staff session tokens.
type StaffPrincipal struct {
	StaffID  string
	OrgID    string
	OutletID string
	DeviceID string
	Role     string
}

// Claims contains Novotron auth claims plus registered JWT claims.
type Claims struct {
	UserID string    `json:"user_id"`
	OrgID  string    `json:"org_id"`
	Role   string    `json:"role"`
	Kind   TokenKind `json:"kind"`
	jwt.RegisteredClaims
}

// DeviceClaims contains Novotron device claims plus registered JWT claims.
type DeviceClaims struct {
	DeviceID     string    `json:"device_id"`
	OrgID        string    `json:"org_id"`
	OutletID     string    `json:"outlet_id"`
	TokenVersion int       `json:"token_version"`
	Kind         TokenKind `json:"kind"`
	jwt.RegisteredClaims
}

// StaffClaims contains staff session claims plus registered JWT claims.
type StaffClaims struct {
	StaffID  string    `json:"staff_id"`
	OrgID    string    `json:"org_id"`
	OutletID string    `json:"outlet_id"`
	DeviceID string    `json:"device_id"`
	Role     string    `json:"role"`
	Kind     TokenKind `json:"kind"`
	jwt.RegisteredClaims
}

// TokenService issues and validates Novotron access and refresh tokens.
type TokenService struct {
	secret []byte
	now    func() time.Time
}

// NewTokenService creates a token service backed by an HMAC secret.
func NewTokenService(secret string) (*TokenService, error) {
	secret = strings.TrimSpace(secret)
	if len(secret) < minJWTSecretBytes {
		return nil, fmt.Errorf("JWT secret must be at least %d bytes", minJWTSecretBytes)
	}

	return &TokenService{
		secret: []byte(secret),
		now:    time.Now,
	}, nil
}

// IssueAccessToken signs a short-lived token for protected API routes.
func (s *TokenService) IssueAccessToken(principal Principal) (string, error) {
	return s.issue(principal, TokenKindAccess, AccessTokenTTL)
}

// IssueRefreshToken signs a long-lived token used only for refreshing access.
func (s *TokenService) IssueRefreshToken(principal Principal) (string, error) {
	return s.issue(principal, TokenKindRefresh, RefreshTokenTTL)
}

// ParseAccessToken validates a signed access token and returns its claims.
func (s *TokenService) ParseAccessToken(tokenString string) (*Claims, error) {
	return s.parse(tokenString, TokenKindAccess)
}

// ParseRefreshToken validates a signed refresh token and returns its claims.
func (s *TokenService) ParseRefreshToken(tokenString string) (*Claims, error) {
	return s.parse(tokenString, TokenKindRefresh)
}

// IssueDeviceToken signs a long-lived token for a paired hardware device.
func (s *TokenService) IssueDeviceToken(principal DevicePrincipal) (string, error) {
	if s == nil {
		return "", fmt.Errorf("token service is nil")
	}
	if err := principal.validate(); err != nil {
		return "", err
	}
	tokenID, err := newTokenID()
	if err != nil {
		return "", err
	}

	now := s.currentTime()
	claims := DeviceClaims{
		DeviceID:     principal.DeviceID,
		OrgID:        principal.OrgID,
		OutletID:     principal.OutletID,
		TokenVersion: principal.TokenVersion,
		Kind:         TokenKindDevice,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    tokenIssuer,
			Subject:   principal.DeviceID,
			ExpiresAt: jwt.NewNumericDate(now.Add(DeviceTokenTTL)),
			NotBefore: jwt.NewNumericDate(now),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        tokenID,
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(s.secret)
	if err != nil {
		return "", fmt.Errorf("sign device token: %w", err)
	}

	return signed, nil
}

// ParseDeviceToken validates a signed device token and returns its claims.
func (s *TokenService) ParseDeviceToken(tokenString string) (*DeviceClaims, error) {
	if s == nil {
		return nil, fmt.Errorf("token service is nil")
	}
	tokenString = strings.TrimSpace(tokenString)
	if tokenString == "" {
		return nil, fmt.Errorf("token is required")
	}

	claims := &DeviceClaims{}
	token, err := jwt.ParseWithClaims(
		tokenString,
		claims,
		func(token *jwt.Token) (any, error) {
			if token.Method != jwt.SigningMethodHS256 {
				return nil, fmt.Errorf("unexpected signing method %q", token.Header["alg"])
			}

			return s.secret, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(tokenIssuer),
		jwt.WithExpirationRequired(),
		jwt.WithNotBeforeRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(s.currentTime),
	)
	if err != nil {
		return nil, fmt.Errorf("validate device token: %w", err)
	}
	if token == nil || !token.Valid {
		return nil, fmt.Errorf("device token is invalid")
	}
	if claims.Kind != TokenKindDevice {
		return nil, fmt.Errorf("token kind %q is not allowed", claims.Kind)
	}
	if err := claims.validate(); err != nil {
		return nil, err
	}

	return claims, nil
}

// IssueStaffSessionToken signs a short-lived token for the staff member acting on a paired device.
func (s *TokenService) IssueStaffSessionToken(principal StaffPrincipal) (string, error) {
	if s == nil {
		return "", fmt.Errorf("token service is nil")
	}
	if err := principal.validate(); err != nil {
		return "", err
	}
	tokenID, err := newTokenID()
	if err != nil {
		return "", err
	}

	now := s.currentTime()
	claims := StaffClaims{
		StaffID:  principal.StaffID,
		OrgID:    principal.OrgID,
		OutletID: principal.OutletID,
		DeviceID: principal.DeviceID,
		Role:     principal.Role,
		Kind:     TokenKindStaff,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    tokenIssuer,
			Subject:   principal.StaffID,
			ExpiresAt: jwt.NewNumericDate(now.Add(StaffSessionTokenTTL)),
			NotBefore: jwt.NewNumericDate(now),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        tokenID,
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(s.secret)
	if err != nil {
		return "", fmt.Errorf("sign staff session token: %w", err)
	}

	return signed, nil
}

// ParseStaffSessionToken validates a signed staff session token and returns its claims.
func (s *TokenService) ParseStaffSessionToken(tokenString string) (*StaffClaims, error) {
	if s == nil {
		return nil, fmt.Errorf("token service is nil")
	}
	tokenString = strings.TrimSpace(tokenString)
	if tokenString == "" {
		return nil, fmt.Errorf("token is required")
	}

	claims := &StaffClaims{}
	token, err := jwt.ParseWithClaims(
		tokenString,
		claims,
		func(token *jwt.Token) (any, error) {
			if token.Method != jwt.SigningMethodHS256 {
				return nil, fmt.Errorf("unexpected signing method %q", token.Header["alg"])
			}

			return s.secret, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(tokenIssuer),
		jwt.WithExpirationRequired(),
		jwt.WithNotBeforeRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(s.currentTime),
	)
	if err != nil {
		return nil, fmt.Errorf("validate staff session token: %w", err)
	}
	if token == nil || !token.Valid {
		return nil, fmt.Errorf("staff session token is invalid")
	}
	if claims.Kind != TokenKindStaff {
		return nil, fmt.Errorf("token kind %q is not allowed", claims.Kind)
	}
	if err := claims.validate(); err != nil {
		return nil, err
	}

	return claims, nil
}

func (s *TokenService) issue(principal Principal, kind TokenKind, ttl time.Duration) (string, error) {
	if s == nil {
		return "", fmt.Errorf("token service is nil")
	}
	if err := principal.validate(); err != nil {
		return "", err
	}
	if kind == "" {
		return "", fmt.Errorf("token kind is required")
	}
	if ttl <= 0 {
		return "", fmt.Errorf("token TTL must be positive")
	}
	tokenID, err := newTokenID()
	if err != nil {
		return "", err
	}

	now := s.currentTime()
	claims := Claims{
		UserID: principal.UserID,
		OrgID:  principal.OrgID,
		Role:   principal.Role,
		Kind:   kind,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    tokenIssuer,
			Subject:   principal.UserID,
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			NotBefore: jwt.NewNumericDate(now),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        tokenID,
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(s.secret)
	if err != nil {
		return "", fmt.Errorf("sign token: %w", err)
	}

	return signed, nil
}

func newTokenID() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate token ID: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

func (s *TokenService) parse(tokenString string, expectedKind TokenKind) (*Claims, error) {
	if s == nil {
		return nil, fmt.Errorf("token service is nil")
	}
	tokenString = strings.TrimSpace(tokenString)
	if tokenString == "" {
		return nil, fmt.Errorf("token is required")
	}
	if expectedKind == "" {
		return nil, fmt.Errorf("expected token kind is required")
	}

	claims := &Claims{}
	token, err := jwt.ParseWithClaims(
		tokenString,
		claims,
		func(token *jwt.Token) (any, error) {
			if token.Method != jwt.SigningMethodHS256 {
				return nil, fmt.Errorf("unexpected signing method %q", token.Header["alg"])
			}

			return s.secret, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(tokenIssuer),
		jwt.WithExpirationRequired(),
		jwt.WithNotBeforeRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(s.currentTime),
	)
	if err != nil {
		return nil, fmt.Errorf("validate token: %w", err)
	}
	if token == nil || !token.Valid {
		return nil, fmt.Errorf("token is invalid")
	}
	if claims.Kind != expectedKind {
		return nil, fmt.Errorf("token kind %q is not allowed", claims.Kind)
	}
	if err := claims.validate(); err != nil {
		return nil, err
	}

	return claims, nil
}

func (s *TokenService) currentTime() time.Time {
	if s.now == nil {
		return time.Now()
	}

	return s.now()
}

func (p Principal) validate() error {
	if strings.TrimSpace(p.UserID) == "" {
		return fmt.Errorf("user ID is required")
	}
	if strings.TrimSpace(p.OrgID) == "" {
		return fmt.Errorf("org ID is required")
	}
	if strings.TrimSpace(p.Role) == "" {
		return fmt.Errorf("role is required")
	}

	return nil
}

func (p DevicePrincipal) validate() error {
	if strings.TrimSpace(p.DeviceID) == "" {
		return fmt.Errorf("device ID is required")
	}
	if strings.TrimSpace(p.OrgID) == "" {
		return fmt.Errorf("org ID is required")
	}
	if strings.TrimSpace(p.OutletID) == "" {
		return fmt.Errorf("outlet ID is required")
	}
	if p.TokenVersion <= 0 {
		return fmt.Errorf("token version must be positive")
	}

	return nil
}

func (p StaffPrincipal) validate() error {
	if strings.TrimSpace(p.StaffID) == "" {
		return fmt.Errorf("staff ID is required")
	}
	if strings.TrimSpace(p.OrgID) == "" {
		return fmt.Errorf("org ID is required")
	}
	if strings.TrimSpace(p.OutletID) == "" {
		return fmt.Errorf("outlet ID is required")
	}
	if strings.TrimSpace(p.DeviceID) == "" {
		return fmt.Errorf("device ID is required")
	}
	if strings.TrimSpace(p.Role) == "" {
		return fmt.Errorf("role is required")
	}

	return nil
}

func (c Claims) validate() error {
	if c.Subject != c.UserID {
		return fmt.Errorf("token subject does not match user ID")
	}

	return Principal{
		UserID: c.UserID,
		OrgID:  c.OrgID,
		Role:   c.Role,
	}.validate()
}

func (c DeviceClaims) validate() error {
	if c.Subject != c.DeviceID {
		return fmt.Errorf("token subject does not match device ID")
	}

	return DevicePrincipal{
		DeviceID:     c.DeviceID,
		OrgID:        c.OrgID,
		OutletID:     c.OutletID,
		TokenVersion: c.TokenVersion,
	}.validate()
}

func (c StaffClaims) validate() error {
	if c.Subject != c.StaffID {
		return fmt.Errorf("token subject does not match staff ID")
	}

	return StaffPrincipal{
		StaffID:  c.StaffID,
		OrgID:    c.OrgID,
		OutletID: c.OutletID,
		DeviceID: c.DeviceID,
		Role:     c.Role,
	}.validate()
}
