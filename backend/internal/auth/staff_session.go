package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"novotron/backend/internal/db"
)

const activeStaffStatus = "ACTIVE"

var (
	// ErrInvalidStaffPIN means the submitted staff identity or PIN is invalid for the paired device.
	ErrInvalidStaffPIN = errors.New("invalid staff PIN")
)

// StaffSession contains the short actor token returned after staff clock-in.
type StaffSession struct {
	StaffID   string
	Token     string
	ExpiresIn int64
}

// ClockInStaff verifies a staff PIN on a paired device and returns an actor session.
func (s *Service) ClockInStaff(ctx context.Context, device DevicePrincipal, staffID, pin string) (StaffSession, error) {
	if err := s.validate(); err != nil {
		return StaffSession{}, err
	}
	if err := device.validate(); err != nil {
		return StaffSession{}, err
	}

	staffID = strings.TrimSpace(staffID)
	if staffID == "" || strings.TrimSpace(pin) == "" {
		return StaffSession{}, ErrInvalidStaffPIN
	}

	var staffRole string
	var pinHash string
	err := s.database.Tx(db.ContextWithTenant(ctx, device.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(txCtx, `
			SELECT role, pin_hash
			FROM staff
			WHERE id = $1
			  AND org_id = $2
			  AND current_outlet_id = $3
			  AND status = $4
		`, staffID, device.OrgID, device.OutletID, activeStaffStatus).Scan(&staffRole, &pinHash)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrInvalidStaffPIN
			}

			return fmt.Errorf("lookup staff for clock-in: %w", err)
		}

		if err := VerifyPIN(pin, pinHash); err != nil {
			return ErrInvalidStaffPIN
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrInvalidStaffPIN) {
			return StaffSession{}, err
		}

		return StaffSession{}, fmt.Errorf("clock in staff: %w", err)
	}

	principal := StaffPrincipal{
		StaffID:  staffID,
		OrgID:    device.OrgID,
		OutletID: device.OutletID,
		DeviceID: device.DeviceID,
		Role:     staffRole,
	}
	token, err := s.tokens.IssueStaffSessionToken(principal)
	if err != nil {
		return StaffSession{}, err
	}

	return StaffSession{
		StaffID:   staffID,
		Token:     token,
		ExpiresIn: int64(StaffSessionTokenTTL.Seconds()),
	}, nil
}
