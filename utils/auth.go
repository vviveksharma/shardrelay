package utils

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Errors returned by the tenant auth helpers.
var (
	ErrInvalidToken = errors.New("invalid token")
)

// NewAPIKey returns a random UUID used as a tenant API key. The key carries no
// tenant id: the tenant is resolved by comparing it with the stored bcrypt
// hashes, so leaking the key never reveals which tenant it belongs to.
func NewAPIKey() string {
	return uuid.NewString()
}

// HashToken returns the hex encoded sha256 of a token, used to store session
// tokens without keeping the bearer secret in the database.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// HashAPIKey returns the deterministic lookup value stored in
// tenant_tbl.api_key_lookup next to the bcrypt hash. It is indexed, so the
// middleware finds the tenant with one query instead of scanning every row.
func HashAPIKey(apiKey string) string {
	return HashToken(strings.TrimSpace(apiKey))
}

// TenantClaims is the JWT payload issued at tenant login.
type TenantClaims struct {
	TenantID string `json:"tenant_id"`
	jwt.RegisteredClaims
}

// GenerateTenantJWT signs a tenant token with HS256 and returns it with its expiry.
func GenerateTenantJWT(tenantID, secret string, ttl time.Duration) (string, time.Time, error) {
	if strings.TrimSpace(tenantID) == "" {
		return "", time.Time{}, fmt.Errorf("tenant id is required")
	}
	if strings.TrimSpace(secret) == "" {
		return "", time.Time{}, fmt.Errorf("jwt secret is required")
	}
	if ttl <= 0 {
		return "", time.Time{}, fmt.Errorf("ttl must be positive")
	}

	now := time.Now().UTC()
	expiresAt := now.Add(ttl)
	claims := TenantClaims{
		TenantID: tenantID,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   tenantID,
			ID:        uuid.NewString(),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}

	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign tenant token: %w", err)
	}
	return signed, expiresAt, nil
}

// ParseTenantJWT validates the signature, algorithm and expiry of a tenant token.
func ParseTenantJWT(token, secret string) (*TenantClaims, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrInvalidToken
	}
	if strings.TrimSpace(secret) == "" {
		return nil, fmt.Errorf("jwt secret is required")
	}

	claims := &TenantClaims{}
	parsed, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(secret), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil || !parsed.Valid || claims.TenantID == "" {
		return nil, ErrInvalidToken
	}
	return claims, nil
}
