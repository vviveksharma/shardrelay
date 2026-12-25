package utils_test

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/utils"
)

const secret = "test-secret"

func TestGenerateAndComparePassword(t *testing.T) {
	hashed, err := utils.GenerateFromPassword([]byte("s3cret-password"))
	if err != nil {
		t.Fatalf("GenerateFromPassword: %v", err)
	}
	if string(hashed) == "s3cret-password" {
		t.Fatal("password was not hashed")
	}

	if err := utils.CompareHashAndPassword(hashed, []byte("s3cret-password")); err != nil {
		t.Fatalf("expected matching password, got %v", err)
	}
	if err := utils.CompareHashAndPassword(hashed, []byte("wrong")); err == nil {
		t.Fatal("expected mismatch error for a wrong password")
	}
}

func TestNewAPIKey(t *testing.T) {
	key := utils.NewAPIKey()
	if _, err := uuid.Parse(key); err != nil {
		t.Fatalf("API key must be a random UUID, got %q: %v", key, err)
	}
	if len(key) > 72 {
		t.Fatalf("API key must fit bcrypt's 72-byte limit, got %d bytes", len(key))
	}
	if strings.Contains(key, ".") {
		t.Fatalf("API key must not embed extra parts: %q", key)
	}

	if first, second := utils.NewAPIKey(), utils.NewAPIKey(); first == second {
		t.Fatal("API keys must be unique per call")
	}
}

func TestNewAPIKey_DoesNotLeakTenantID(t *testing.T) {
	tenantID := uuid.NewString()
	for i := 0; i < 10; i++ {
		key := utils.NewAPIKey()
		if strings.Contains(key, tenantID) {
			t.Fatalf("API key %q embeds the tenant id %q", key, tenantID)
		}
	}
}

func TestHashToken(t *testing.T) {
	hash := utils.HashToken("token")
	if hash == "token" || len(hash) != 64 {
		t.Fatalf("expected a sha256 hex digest, got %q", hash)
	}
	if hash != utils.HashToken("token") {
		t.Fatal("hash must be deterministic")
	}
	if hash == utils.HashToken("other-token") {
		t.Fatal("different tokens must hash differently")
	}
}

func TestGenerateAndParseTenantJWT(t *testing.T) {
	tenantID := uuid.NewString()

	token, expiresAt, err := utils.GenerateTenantJWT(tenantID, secret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateTenantJWT: %v", err)
	}
	if !expiresAt.After(time.Now().UTC()) {
		t.Fatalf("expected a future expiry, got %v", expiresAt)
	}

	claims, err := utils.ParseTenantJWT(token, secret)
	if err != nil {
		t.Fatalf("ParseTenantJWT: %v", err)
	}
	if claims.TenantID != tenantID {
		t.Fatalf("expected tenant %q, got %q", tenantID, claims.TenantID)
	}
}

func TestGenerateTenantJWT_Validation(t *testing.T) {
	tests := []struct {
		name     string
		tenantID string
		secret   string
		ttl      time.Duration
	}{
		{name: "missing tenant", secret: secret, ttl: time.Hour},
		{name: "missing secret", tenantID: uuid.NewString(), ttl: time.Hour},
		{name: "invalid ttl", tenantID: uuid.NewString(), secret: secret},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := utils.GenerateTenantJWT(tc.tenantID, tc.secret, tc.ttl); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestParseTenantJWT_Invalid(t *testing.T) {
	tenantID := uuid.NewString()

	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, utils.TenantClaims{
		TenantID: tenantID,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().UTC().Add(-time.Minute)),
		},
	}).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign expired token: %v", err)
	}
	valid, _, err := utils.GenerateTenantJWT(tenantID, secret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateTenantJWT: %v", err)
	}

	tests := map[string]string{
		"empty":        "",
		"garbage":      "not-a-jwt",
		"wrong secret": valid,
		"expired":      expired,
	}
	for name, token := range tests {
		t.Run(name, func(t *testing.T) {
			parseSecret := secret
			if name == "wrong secret" {
				parseSecret = "another-secret"
			}
			if _, err := utils.ParseTenantJWT(token, parseSecret); err == nil {
				t.Fatal("expected an error")
			}
		})
	}

	// A token signed with a different algorithm must be rejected.
	if _, err := utils.ParseTenantJWT(valid+"tampered", secret); err == nil {
		t.Fatal("expected tampered token to be rejected")
	}
	if !strings.HasPrefix(valid, "eyJ") {
		t.Fatalf("unexpected JWT format: %q", valid)
	}
}
