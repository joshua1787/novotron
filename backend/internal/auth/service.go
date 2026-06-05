package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/db"
)

const (
	loginBucketCapacity = 5
	loginRefillInterval = time.Minute
	loginLockThreshold  = 5
	loginLockDuration   = 15 * time.Minute
	activeUserStatus    = "ACTIVE"
)

var (
	// ErrInvalidCredentials means the submitted login credentials are invalid.
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrLoginRateLimited means the login token bucket is empty.
	ErrLoginRateLimited = errors.New("login rate limited")
	// ErrLoginLocked means the identifier is temporarily locked after failures.
	ErrLoginLocked = errors.New("login temporarily locked")
	// ErrInvalidRefreshToken means a refresh token is unknown, expired, or revoked.
	ErrInvalidRefreshToken = errors.New("invalid refresh token")
)

// Service owns owner/user auth workflows.
type Service struct {
	database *db.DB
	tokens   *TokenService
	now      func() time.Time
}

// TokenPair is returned by login and refresh workflows.
type TokenPair struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int64
}

// NewService creates an auth service backed by the application database role.
func NewService(database *db.DB, tokens *TokenService) *Service {
	return &Service{
		database: database,
		tokens:   tokens,
		now:      time.Now,
	}
}

// Login authenticates an owner/user identity and persists a refresh session.
func (s *Service) Login(ctx context.Context, email, password string) (TokenPair, error) {
	if err := s.validate(); err != nil {
		return TokenPair{}, err
	}

	email = normalizeEmail(email)
	if email == "" || strings.TrimSpace(password) == "" {
		return TokenPair{}, ErrInvalidCredentials
	}

	principal, err := s.verifyLoginCredentials(ctx, email, password)
	if err != nil {
		return TokenPair{}, err
	}

	return s.issueAndStoreTokenPair(ctx, principal)
}

// Refresh rotates a valid refresh token and returns a fresh token pair.
func (s *Service) Refresh(ctx context.Context, refreshToken string) (TokenPair, error) {
	if err := s.validate(); err != nil {
		return TokenPair{}, err
	}

	claims, err := s.tokens.ParseRefreshToken(refreshToken)
	if err != nil {
		return TokenPair{}, ErrInvalidRefreshToken
	}

	var pair TokenPair
	err = s.database.Tx(db.ContextWithTenant(ctx, claims.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		principal, err := s.activeRefreshPrincipal(txCtx, tx, claims)
		if err != nil {
			return err
		}

		if _, err := tx.Exec(txCtx, `
			UPDATE auth_refresh_tokens
			SET revoked_at = COALESCE(revoked_at, $2)
			WHERE id = $1
		`, claims.ID, s.currentTime()); err != nil {
			return fmt.Errorf("revoke rotated refresh token: %w", err)
		}

		issued, refreshClaims, err := s.issueTokenPair(principal)
		if err != nil {
			return err
		}
		if err := insertRefreshToken(txCtx, tx, principal, refreshClaims); err != nil {
			return err
		}

		pair = issued
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrInvalidRefreshToken) {
			return TokenPair{}, err
		}

		return TokenPair{}, fmt.Errorf("refresh token: %w", err)
	}

	return pair, nil
}

// Logout revokes a refresh token.
func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if err := s.validate(); err != nil {
		return err
	}

	claims, err := s.tokens.ParseRefreshToken(refreshToken)
	if err != nil {
		return ErrInvalidRefreshToken
	}

	err = s.database.Tx(db.ContextWithTenant(ctx, claims.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(txCtx, `
			UPDATE auth_refresh_tokens
			SET revoked_at = COALESCE(revoked_at, $2)
			WHERE id = $1
		`, claims.ID, s.currentTime())
		if err != nil {
			return fmt.Errorf("revoke refresh token: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return ErrInvalidRefreshToken
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrInvalidRefreshToken) {
			return err
		}

		return fmt.Errorf("logout: %w", err)
	}

	return nil
}

func (s *Service) verifyLoginCredentials(ctx context.Context, email, password string) (Principal, error) {
	now := s.currentTime()
	tx, err := s.database.Pool().BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Principal{}, fmt.Errorf("begin login transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	bucket, err := s.consumeLoginToken(ctx, tx, loginIdentifierHash(email), now)
	if err != nil {
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return Principal{}, fmt.Errorf("%w; commit login bucket: %v", err, commitErr)
		}

		return Principal{}, err
	}

	lookup, err := lookupUserByEmail(ctx, tx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if recordErr := recordLoginFailure(ctx, tx, bucket, now); recordErr != nil {
				return Principal{}, recordErr
			}
			if commitErr := tx.Commit(ctx); commitErr != nil {
				return Principal{}, fmt.Errorf("commit failed login: %w", commitErr)
			}

			return Principal{}, ErrInvalidCredentials
		}

		return Principal{}, err
	}

	if lookup.Status != activeUserStatus || VerifyPassword(password, lookup.PasswordHash) != nil {
		if err := recordLoginFailure(ctx, tx, bucket, now); err != nil {
			return Principal{}, err
		}
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return Principal{}, fmt.Errorf("commit failed login: %w", commitErr)
		}

		return Principal{}, ErrInvalidCredentials
	}

	if err := recordLoginSuccess(ctx, tx, bucket.IdentifierHash, bucket.Tokens, bucket.LastRefillAt, now); err != nil {
		return Principal{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Principal{}, fmt.Errorf("commit successful login: %w", err)
	}

	return Principal{
		UserID: lookup.UserID,
		OrgID:  lookup.OrgID,
		Role:   lookup.Role,
	}, nil
}

type loginBucket struct {
	IdentifierHash string
	Tokens         int
	LastRefillAt   time.Time
	FailedAttempts int
	LockedUntil    sql.NullTime
}

type userLookup struct {
	UserID       string
	OrgID        string
	Role         string
	PasswordHash string
	Status       string
}

func (s *Service) consumeLoginToken(ctx context.Context, tx pgx.Tx, identifierHash string, now time.Time) (loginBucket, error) {
	if _, err := tx.Exec(ctx, `
		INSERT INTO auth_login_buckets (identifier_hash, tokens, last_refill_at, updated_at)
		VALUES ($1, $2, $3, $3)
		ON CONFLICT (identifier_hash) DO NOTHING
	`, identifierHash, loginBucketCapacity, now); err != nil {
		return loginBucket{}, fmt.Errorf("create login bucket: %w", err)
	}

	var bucket loginBucket
	err := tx.QueryRow(ctx, `
		SELECT identifier_hash, tokens, last_refill_at, failed_attempts, locked_until
		FROM auth_login_buckets
		WHERE identifier_hash = $1
		FOR UPDATE
	`, identifierHash).Scan(
		&bucket.IdentifierHash,
		&bucket.Tokens,
		&bucket.LastRefillAt,
		&bucket.FailedAttempts,
		&bucket.LockedUntil,
	)
	if err != nil {
		return loginBucket{}, fmt.Errorf("lock login bucket: %w", err)
	}

	bucket.Tokens, bucket.LastRefillAt = refillLoginBucket(bucket.Tokens, bucket.LastRefillAt, now)
	if bucket.LockedUntil.Valid && bucket.LockedUntil.Time.After(now) {
		if err := updateLoginBucket(ctx, tx, bucket, now); err != nil {
			return loginBucket{}, err
		}

		return loginBucket{}, ErrLoginLocked
	}
	if bucket.Tokens <= 0 {
		if err := updateLoginBucket(ctx, tx, bucket, now); err != nil {
			return loginBucket{}, err
		}

		return loginBucket{}, ErrLoginRateLimited
	}

	bucket.Tokens--
	if err := updateLoginBucket(ctx, tx, bucket, now); err != nil {
		return loginBucket{}, err
	}

	return bucket, nil
}

func refillLoginBucket(tokens int, lastRefillAt, now time.Time) (int, time.Time) {
	if lastRefillAt.After(now) {
		return tokens, now
	}

	refill := int(now.Sub(lastRefillAt) / loginRefillInterval)
	if refill <= 0 {
		return tokens, lastRefillAt
	}

	tokens += refill
	if tokens > loginBucketCapacity {
		tokens = loginBucketCapacity
	}

	return tokens, lastRefillAt.Add(time.Duration(refill) * loginRefillInterval)
}

func updateLoginBucket(ctx context.Context, tx pgx.Tx, bucket loginBucket, now time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE auth_login_buckets
		SET tokens = $2,
			last_refill_at = $3,
			failed_attempts = $4,
			locked_until = $5,
			updated_at = $6
		WHERE identifier_hash = $1
	`,
		bucket.IdentifierHash,
		bucket.Tokens,
		bucket.LastRefillAt,
		bucket.FailedAttempts,
		bucket.LockedUntil,
		now,
	)
	if err != nil {
		return fmt.Errorf("update login bucket: %w", err)
	}

	return nil
}

func recordLoginFailure(ctx context.Context, tx pgx.Tx, bucket loginBucket, now time.Time) error {
	bucket.FailedAttempts++
	if bucket.FailedAttempts >= loginLockThreshold {
		bucket.LockedUntil = sql.NullTime{
			Time:  now.Add(loginLockDuration),
			Valid: true,
		}
	}

	return updateLoginBucket(ctx, tx, bucket, now)
}

func recordLoginSuccess(ctx context.Context, tx pgx.Tx, identifierHash string, tokens int, lastRefillAt, now time.Time) error {
	return updateLoginBucket(ctx, tx, loginBucket{
		IdentifierHash: identifierHash,
		Tokens:         tokens,
		LastRefillAt:   lastRefillAt,
		FailedAttempts: 0,
		LockedUntil:    sql.NullTime{},
	}, now)
}

func lookupUserByEmail(ctx context.Context, tx pgx.Tx, email string) (userLookup, error) {
	var user userLookup
	err := tx.QueryRow(ctx, `
		SELECT user_id::text, org_id::text, role, password_hash, status
		FROM auth_lookup_user_by_email($1)
	`, email).Scan(&user.UserID, &user.OrgID, &user.Role, &user.PasswordHash, &user.Status)
	if err != nil {
		return userLookup{}, err
	}

	return user, nil
}

func (s *Service) issueAndStoreTokenPair(ctx context.Context, principal Principal) (TokenPair, error) {
	pair, refreshClaims, err := s.issueTokenPair(principal)
	if err != nil {
		return TokenPair{}, err
	}

	err = s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return insertRefreshToken(txCtx, tx, principal, refreshClaims)
	})
	if err != nil {
		return TokenPair{}, fmt.Errorf("store refresh token: %w", err)
	}

	return pair, nil
}

func (s *Service) issueTokenPair(principal Principal) (TokenPair, *Claims, error) {
	accessToken, err := s.tokens.IssueAccessToken(principal)
	if err != nil {
		return TokenPair{}, nil, err
	}
	refreshToken, err := s.tokens.IssueRefreshToken(principal)
	if err != nil {
		return TokenPair{}, nil, err
	}
	refreshClaims, err := s.tokens.ParseRefreshToken(refreshToken)
	if err != nil {
		return TokenPair{}, nil, err
	}

	return TokenPair{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    int64(AccessTokenTTL.Seconds()),
	}, refreshClaims, nil
}

func insertRefreshToken(ctx context.Context, tx pgx.Tx, principal Principal, claims *Claims) error {
	if claims == nil || claims.ID == "" || claims.ExpiresAt == nil {
		return fmt.Errorf("refresh token claims are incomplete")
	}

	_, err := tx.Exec(ctx, `
		INSERT INTO auth_refresh_tokens (id, org_id, user_id, role, expires_at)
		VALUES ($1, $2, $3, $4, $5)
	`, claims.ID, principal.OrgID, principal.UserID, principal.Role, claims.ExpiresAt.Time)
	if err != nil {
		return fmt.Errorf("insert refresh token: %w", err)
	}

	return nil
}

func (s *Service) activeRefreshPrincipal(ctx context.Context, tx pgx.Tx, claims *Claims) (Principal, error) {
	var principal Principal
	var expiresAt time.Time
	var revokedAt sql.NullTime
	err := tx.QueryRow(ctx, `
		SELECT user_id::text, org_id::text, role, expires_at, revoked_at
		FROM auth_refresh_tokens
		WHERE id = $1
		FOR UPDATE
	`, claims.ID).Scan(&principal.UserID, &principal.OrgID, &principal.Role, &expiresAt, &revokedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Principal{}, ErrInvalidRefreshToken
		}

		return Principal{}, fmt.Errorf("lookup refresh token: %w", err)
	}
	if revokedAt.Valid || !expiresAt.After(s.currentTime()) {
		return Principal{}, ErrInvalidRefreshToken
	}
	if principal.UserID != claims.UserID || principal.OrgID != claims.OrgID || principal.Role != claims.Role {
		return Principal{}, ErrInvalidRefreshToken
	}

	return principal, nil
}

func (s *Service) validate() error {
	if s == nil {
		return fmt.Errorf("auth service is nil")
	}
	if s.database == nil || s.database.Pool() == nil {
		return fmt.Errorf("auth database is not configured")
	}
	if s.tokens == nil {
		return fmt.Errorf("auth token service is not configured")
	}

	return nil
}

func (s *Service) currentTime() time.Time {
	if s.now == nil {
		return time.Now().UTC()
	}

	return s.now().UTC()
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func loginIdentifierHash(identifier string) string {
	sum := sha256.Sum256([]byte(identifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
