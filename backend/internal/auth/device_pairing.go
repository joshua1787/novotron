package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"novotron/backend/internal/db"
)

const (
	devicePairCodeTTL      = 10 * time.Minute
	devicePairCodeAttempts = 8
	devicePairCodeDigits   = 1_000_000
	activeDeviceStatus     = "ACTIVE"
)

var (
	// ErrInvalidPairCode means the submitted pair code is unknown or already used.
	ErrInvalidPairCode = errors.New("invalid pair code")
	// ErrExpiredPairCode means the submitted pair code is no longer valid.
	ErrExpiredPairCode = errors.New("expired pair code")
	// ErrDeviceNotFound means the device is not visible to the authenticated owner.
	ErrDeviceNotFound = errors.New("device not found")
)

// DevicePairCode is returned to an owner for provisioning a trusted device.
type DevicePairCode struct {
	Code      string
	ExpiresAt time.Time
}

// DevicePairing contains the created device identity and its long-lived token.
type DevicePairing struct {
	DeviceID    string
	DeviceToken string
	ExpiresIn   int64
}

// CreateDevicePairCode creates a one-time code bound to an outlet for the owner org.
func (s *Service) CreateDevicePairCode(ctx context.Context, principal Principal, outletID string) (DevicePairCode, error) {
	if err := s.validate(); err != nil {
		return DevicePairCode{}, err
	}
	if err := principal.validate(); err != nil {
		return DevicePairCode{}, err
	}

	outletID = strings.TrimSpace(outletID)
	if outletID == "" {
		return DevicePairCode{}, fmt.Errorf("outlet ID is required")
	}

	now := s.currentTime()
	expiresAt := now.Add(devicePairCodeTTL)
	var result DevicePairCode
	err := s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(txCtx, `SELECT auth_prune_expired_device_pair_codes($1)`, now); err != nil {
			return fmt.Errorf("prune expired pair codes: %w", err)
		}

		for range devicePairCodeAttempts {
			code, err := generateDevicePairCode()
			if err != nil {
				return err
			}

			_, err = tx.Exec(txCtx, `
				INSERT INTO device_pair_codes (org_id, outlet_id, code_hash, expires_at, created_by)
				VALUES ($1, $2, $3, $4, $5)
			`, principal.OrgID, outletID, devicePairCodeHash(code), expiresAt, principal.UserID)
			if err == nil {
				result = DevicePairCode{
					Code:      code,
					ExpiresAt: expiresAt,
				}
				return nil
			}
			if isUniqueViolation(err) {
				continue
			}

			return fmt.Errorf("insert device pair code: %w", err)
		}

		return fmt.Errorf("generate unique device pair code: exhausted attempts")
	})
	if err != nil {
		return DevicePairCode{}, err
	}

	return result, nil
}

// PairDevice redeems a pair code, creates the device row, and returns a device token.
func (s *Service) PairDevice(ctx context.Context, code, publicKey string) (DevicePairing, error) {
	if err := s.validate(); err != nil {
		return DevicePairing{}, err
	}

	code = normalizeDevicePairCode(code)
	publicKey = strings.TrimSpace(publicKey)
	if code == "" || publicKey == "" {
		return DevicePairing{}, ErrInvalidPairCode
	}

	now := s.currentTime()
	var principal DevicePrincipal
	err := s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		pairCode, err := lookupDevicePairCode(txCtx, tx, devicePairCodeHash(code))
		if err != nil {
			return err
		}
		if !pairCode.ExpiresAt.After(now) {
			return ErrExpiredPairCode
		}

		tenantCtx, err := db.WithTenant(txCtx, tx, pairCode.OrgID)
		if err != nil {
			return err
		}

		var deviceID string
		var tokenVersion int
		err = tx.QueryRow(tenantCtx, `
			INSERT INTO devices (org_id, outlet_id, public_key, status, paired_at)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id::text, token_version
		`, pairCode.OrgID, pairCode.OutletID, publicKey, activeDeviceStatus, now).Scan(&deviceID, &tokenVersion)
		if err != nil {
			return fmt.Errorf("insert paired device: %w", err)
		}

		tag, err := tx.Exec(tenantCtx, `
			UPDATE device_pair_codes
			SET used_at = $2,
				device_id = $3
			WHERE id = $1
			  AND used_at IS NULL
		`, pairCode.ID, now, deviceID)
		if err != nil {
			return fmt.Errorf("mark pair code used: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return ErrInvalidPairCode
		}

		principal = DevicePrincipal{
			DeviceID:     deviceID,
			OrgID:        pairCode.OrgID,
			OutletID:     pairCode.OutletID,
			TokenVersion: tokenVersion,
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrInvalidPairCode) || errors.Is(err, ErrExpiredPairCode) {
			return DevicePairing{}, err
		}

		return DevicePairing{}, fmt.Errorf("pair device: %w", err)
	}

	deviceToken, err := s.tokens.IssueDeviceToken(principal)
	if err != nil {
		return DevicePairing{}, err
	}

	return DevicePairing{
		DeviceID:    principal.DeviceID,
		DeviceToken: deviceToken,
		ExpiresIn:   int64(DeviceTokenTTL.Seconds()),
	}, nil
}

// RevokeDevice revokes a paired device and invalidates its existing token version.
func (s *Service) RevokeDevice(ctx context.Context, principal Principal, deviceID string) error {
	if err := s.validate(); err != nil {
		return err
	}
	if err := principal.validate(); err != nil {
		return err
	}

	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ErrDeviceNotFound
	}

	err := s.database.Tx(db.ContextWithTenant(ctx, principal.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(txCtx, `
			UPDATE devices
			SET status = 'REVOKED',
				token_version = token_version + 1
			WHERE id = $1
		`, deviceID)
		if err != nil {
			return fmt.Errorf("revoke device: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return ErrDeviceNotFound
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrDeviceNotFound) {
			return err
		}

		return fmt.Errorf("revoke device: %w", err)
	}

	return nil
}

type pairCodeLookup struct {
	ID        string
	OrgID     string
	OutletID  string
	ExpiresAt time.Time
	UsedAt    sql.NullTime
}

func lookupDevicePairCode(ctx context.Context, tx pgx.Tx, codeHash string) (pairCodeLookup, error) {
	var pairCode pairCodeLookup
	err := tx.QueryRow(ctx, `
		SELECT pair_code_id::text, org_id::text, outlet_id::text, expires_at, used_at
		FROM auth_lookup_device_pair_code($1)
	`, codeHash).Scan(&pairCode.ID, &pairCode.OrgID, &pairCode.OutletID, &pairCode.ExpiresAt, &pairCode.UsedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pairCodeLookup{}, ErrInvalidPairCode
		}

		return pairCodeLookup{}, fmt.Errorf("lookup pair code: %w", err)
	}
	if pairCode.UsedAt.Valid {
		return pairCodeLookup{}, ErrInvalidPairCode
	}

	return pairCode, nil
}

func generateDevicePairCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(devicePairCodeDigits))
	if err != nil {
		return "", fmt.Errorf("generate pair code: %w", err)
	}

	return fmt.Sprintf("%06d", n.Int64()), nil
}

func normalizeDevicePairCode(code string) string {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return ""
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return ""
		}
	}

	return code
}

func devicePairCodeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
