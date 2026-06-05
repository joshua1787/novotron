package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argon2IDVersion = argon2.Version
)

var (
	defaultHashParams = HashParams{
		MemoryKiB:   64 * 1024,
		Iterations:  3,
		Parallelism: 4,
		SaltLength:  16,
		KeyLength:   32,
	}

	errHashMismatch = errors.New("hash does not match secret")
)

// HashParams contains Argon2id work factors for password and PIN hashing.
type HashParams struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32
	KeyLength   uint32
}

// HashPassword hashes a user password using Argon2id.
func HashPassword(password string) (string, error) {
	return hashSecret(password, defaultHashParams)
}

// VerifyPassword verifies a user password against an Argon2id hash.
func VerifyPassword(password, encodedHash string) error {
	return verifySecret(password, encodedHash)
}

// HashPIN hashes a staff PIN using Argon2id.
func HashPIN(pin string) (string, error) {
	return hashSecret(pin, defaultHashParams)
}

// VerifyPIN verifies a staff PIN against an Argon2id hash.
func VerifyPIN(pin, encodedHash string) error {
	return verifySecret(pin, encodedHash)
}

func hashSecret(secret string, params HashParams) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", fmt.Errorf("secret is required")
	}
	if err := params.validate(); err != nil {
		return "", err
	}

	salt := make([]byte, params.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate hash salt: %w", err)
	}

	key := argon2.IDKey([]byte(secret), salt, params.Iterations, params.MemoryKiB, params.Parallelism, params.KeyLength)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2IDVersion,
		params.MemoryKiB,
		params.Iterations,
		params.Parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

func verifySecret(secret, encodedHash string) error {
	params, salt, expectedKey, err := decodeHash(encodedHash)
	if err != nil {
		return err
	}

	actualKey := argon2.IDKey([]byte(secret), salt, params.Iterations, params.MemoryKiB, params.Parallelism, uint32(len(expectedKey)))
	if subtle.ConstantTimeCompare(actualKey, expectedKey) != 1 {
		return errHashMismatch
	}

	return nil
}

func decodeHash(encodedHash string) (HashParams, []byte, []byte, error) {
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return HashParams{}, nil, nil, fmt.Errorf("invalid argon2id hash format")
	}

	version, err := parseKeyValueUint32(parts[2], "v")
	if err != nil {
		return HashParams{}, nil, nil, err
	}
	if version != argon2IDVersion {
		return HashParams{}, nil, nil, fmt.Errorf("unsupported argon2id version %d", version)
	}

	params, err := parseHashParams(parts[3])
	if err != nil {
		return HashParams{}, nil, nil, err
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return HashParams{}, nil, nil, fmt.Errorf("decode hash salt: %w", err)
	}
	expectedKey, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return HashParams{}, nil, nil, fmt.Errorf("decode hash key: %w", err)
	}

	params.SaltLength = uint32(len(salt))
	params.KeyLength = uint32(len(expectedKey))
	if err := params.validate(); err != nil {
		return HashParams{}, nil, nil, err
	}

	return params, salt, expectedKey, nil
}

func parseHashParams(encoded string) (HashParams, error) {
	values := map[string]uint32{}
	for _, part := range strings.Split(encoded, ",") {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			return HashParams{}, fmt.Errorf("invalid argon2id parameter %q", part)
		}
		parsed, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return HashParams{}, fmt.Errorf("invalid argon2id parameter %q: %w", key, err)
		}
		values[key] = uint32(parsed)
	}

	parallelism := values["p"]
	if parallelism > 255 {
		return HashParams{}, fmt.Errorf("argon2id parallelism too large: %d", parallelism)
	}

	return HashParams{
		MemoryKiB:   values["m"],
		Iterations:  values["t"],
		Parallelism: uint8(parallelism),
	}, nil
}

func parseKeyValueUint32(encoded, expectedKey string) (uint32, error) {
	key, value, ok := strings.Cut(encoded, "=")
	if !ok || key != expectedKey {
		return 0, fmt.Errorf("invalid argon2id parameter %q", encoded)
	}
	parsed, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid argon2id parameter %q: %w", key, err)
	}

	return uint32(parsed), nil
}

func (p HashParams) validate() error {
	if p.MemoryKiB == 0 {
		return fmt.Errorf("argon2id memory must be positive")
	}
	if p.Iterations == 0 {
		return fmt.Errorf("argon2id iterations must be positive")
	}
	if p.Parallelism == 0 {
		return fmt.Errorf("argon2id parallelism must be positive")
	}
	if p.SaltLength < 16 {
		return fmt.Errorf("argon2id salt length must be at least 16 bytes")
	}
	if p.KeyLength < 32 {
		return fmt.Errorf("argon2id key length must be at least 32 bytes")
	}

	return nil
}
