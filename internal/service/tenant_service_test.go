package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/mocks"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"github.com/vviveksharma/shardrelay/internal/service"
	"github.com/vviveksharma/shardrelay/utils"
)

const jwtSecret = "test-secret"

func newTenantService(tenantRepo *mocks.MockTenantRepo, sessionRepo *mocks.MockTenantSessionRepo) *service.TenantService {
	return service.NewTenantService(tenantRepo, sessionRepo, jwtSecret, time.Hour, []string{"alice"}, logger.Nop())
}

func hashedPassword(t *testing.T, password string) string {
	t.Helper()
	hash, err := utils.GenerateFromPassword([]byte(password))
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	return string(hash)
}

func TestCreateTenant_Success(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	resp, err := svc.CreateTenant(context.Background(), contracts.TenantRequest{Username: "alice", Password: "password"})
	if err != nil {
		t.Fatalf("CreateTenant returned error: %v", err)
	}
	if resp.Message == "" {
		t.Fatal("expected a confirmation message")
	}
	if tenantRepo.CreateCalls != 1 || tenantRepo.LastCreated == nil {
		t.Fatal("expected the repository to be called once")
	}
	if tenantRepo.LastCreated.UserName != "alice" || tenantRepo.LastCreated.Id == "" {
		t.Fatalf("unexpected tenant: %+v", tenantRepo.LastCreated)
	}
	if tenantRepo.LastCreated.Password == "password" {
		t.Fatal("password must be stored hashed")
	}
	if err := utils.CompareHashAndPassword([]byte(tenantRepo.LastCreated.Password), []byte("password")); err != nil {
		t.Fatalf("stored password does not match: %v", err)
	}
}

func TestCreateTenant_Validation(t *testing.T) {
	tests := []contracts.TenantRequest{
		{Password: "password"},
		{Username: "alice"},
		{Username: "   ", Password: "password"},
	}
	for _, req := range tests {
		tenantRepo := &mocks.MockTenantRepo{}
		svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

		_, err := svc.CreateTenant(context.Background(), req)
		if !errors.Is(err, service.ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest, got %v", err)
		}
		if tenantRepo.CreateCalls != 0 {
			t.Fatal("repository must not be called for invalid input")
		}
	}
}

func TestCreateTenant_Conflict(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		CreateTenantFn: func(context.Context, *dbmodels.Tenant) error {
			return repository.ErrTenantConflict
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	_, err := svc.CreateTenant(context.Background(), contracts.TenantRequest{Username: "alice", Password: "password"})
	if !errors.Is(err, service.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
}

func TestListTenant(t *testing.T) {
	now := time.Now().UTC()
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByIDFn: func(_ context.Context, tenantID string) (*dbmodels.Tenant, error) {
			return &dbmodels.Tenant{Id: tenantID, UserName: "alice"}, nil
		},
		ListTenantFn: func(context.Context) ([]dbmodels.Tenant, error) {
			return []dbmodels.Tenant{
				{Id: testTenantID, UserName: "alice", Password: "secret", ApiKey: "hash", CreatedAt: now, UpdatedAt: now},
			}, nil
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	resp, err := svc.ListTenant(context.Background(), testTenantID)
	if err != nil {
		t.Fatalf("ListTenant returned error: %v", err)
	}
	if len(resp.Tenants) != 1 || resp.Tenants[0].UserName != "alice" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestListTenant_Empty(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByIDFn: func(_ context.Context, tenantID string) (*dbmodels.Tenant, error) {
			return &dbmodels.Tenant{Id: tenantID, UserName: "alice"}, nil
		},
		ListTenantFn: func(context.Context) ([]dbmodels.Tenant, error) {
			return nil, nil
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	resp, err := svc.ListTenant(context.Background(), testTenantID)
	if err != nil {
		t.Fatalf("ListTenant returned error: %v", err)
	}
	if resp.Tenants == nil || len(resp.Tenants) != 0 {
		t.Fatalf("expected an empty non-nil list, got %+v", resp)
	}
}

func TestListTenant_Forbidden(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByIDFn: func(_ context.Context, tenantID string) (*dbmodels.Tenant, error) {
			return &dbmodels.Tenant{Id: tenantID, UserName: "bob"}, nil
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	_, err := svc.ListTenant(context.Background(), testTenantID)
	if !errors.Is(err, service.ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if tenantRepo.ListCalls != 0 {
		t.Fatal("repository must not list tenants for a non-admin caller")
	}
}

func TestListTenant_UnknownCaller(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByIDFn: func(context.Context, string) (*dbmodels.Tenant, error) {
			return nil, repository.ErrNotFound
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	_, err := svc.ListTenant(context.Background(), testTenantID)
	if !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestLogin_Success(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByUserNameFn: func(context.Context, string) (*dbmodels.Tenant, error) {
			return &dbmodels.Tenant{Id: testTenantID, UserName: "alice", Password: hashedPassword(t, "password")}, nil
		},
	}
	sessionRepo := &mocks.MockTenantSessionRepo{}
	svc := newTenantService(tenantRepo, sessionRepo)

	resp, err := svc.Login(context.Background(), contracts.TenantRequest{Username: "alice", Password: "password"})
	if err != nil {
		t.Fatalf("Login returned error: %v", err)
	}
	if resp.Token == "" || !resp.ExpiresAt.After(time.Now().UTC()) {
		t.Fatalf("unexpected login response: %+v", resp)
	}
	if sessionRepo.CreateCalls != 1 || sessionRepo.LastSession == nil {
		t.Fatal("expected a session to be persisted")
	}
	if sessionRepo.LastSession.TenantID != testTenantID {
		t.Fatalf("unexpected session tenant: %q", sessionRepo.LastSession.TenantID)
	}
	if sessionRepo.LastSession.TokenHash != utils.HashToken(resp.Token) {
		t.Fatal("expected the stored hash to match the issued token")
	}

	claims, err := utils.ParseTenantJWT(resp.Token, jwtSecret)
	if err != nil {
		t.Fatalf("parse issued token: %v", err)
	}
	if claims.TenantID != testTenantID {
		t.Fatalf("unexpected token tenant: %q", claims.TenantID)
	}
}

func TestLogin_WrongPassword(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByUserNameFn: func(context.Context, string) (*dbmodels.Tenant, error) {
			return &dbmodels.Tenant{Id: testTenantID, UserName: "alice", Password: hashedPassword(t, "password")}, nil
		},
	}
	sessionRepo := &mocks.MockTenantSessionRepo{}
	svc := newTenantService(tenantRepo, sessionRepo)

	_, err := svc.Login(context.Background(), contracts.TenantRequest{Username: "alice", Password: "wrong"})
	if !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if sessionRepo.CreateCalls != 0 {
		t.Fatal("no session must be created for a failed login")
	}
}

func TestLogin_UnknownTenant(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByUserNameFn: func(context.Context, string) (*dbmodels.Tenant, error) {
			return nil, repository.ErrNotFound
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	_, err := svc.Login(context.Background(), contracts.TenantRequest{Username: "ghost", Password: "password"})
	if !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestLogin_Validation(t *testing.T) {
	svc := newTenantService(&mocks.MockTenantRepo{}, &mocks.MockTenantSessionRepo{})

	_, err := svc.Login(context.Background(), contracts.TenantRequest{})
	if !errors.Is(err, service.ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest, got %v", err)
	}
}

func TestGenerateAPIKey_Success(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByIDFn: func(_ context.Context, tenantID string) (*dbmodels.Tenant, error) {
			return &dbmodels.Tenant{Id: tenantID, UserName: "alice"}, nil
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	resp, err := svc.GenerateAPIKey(context.Background(), testTenantID)
	if err != nil {
		t.Fatalf("GenerateAPIKey returned error: %v", err)
	}

	if _, err := uuid.Parse(resp.NewKey); err != nil {
		t.Fatalf("issued key must be a random uuid, got %q: %v", resp.NewKey, err)
	}
	if strings.Contains(resp.NewKey, testTenantID) {
		t.Fatal("issued key must not embed the tenant id")
	}
	if tenantRepo.UpdateKeyCalls != 1 {
		t.Fatal("expected the api key hash to be persisted")
	}
	if tenantRepo.LastAPIKey == resp.NewKey {
		t.Fatal("api key must be stored hashed")
	}
	if err := utils.CompareHashAndPassword([]byte(tenantRepo.LastAPIKey), []byte(resp.NewKey)); err != nil {
		t.Fatalf("stored hash does not match the issued key: %v", err)
	}
	if want := utils.HashAPIKey(resp.NewKey); tenantRepo.LastAPIKeyLookup != want {
		t.Fatalf("expected lookup %q, got %q", want, tenantRepo.LastAPIKeyLookup)
	}
}

func TestGenerateAPIKey_InvalidTenantID(t *testing.T) {
	svc := newTenantService(&mocks.MockTenantRepo{}, &mocks.MockTenantSessionRepo{})

	_, err := svc.GenerateAPIKey(context.Background(), "not-a-uuid")
	if !errors.Is(err, service.ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest, got %v", err)
	}
}

func TestGenerateAPIKey_TenantNotFound(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByIDFn: func(context.Context, string) (*dbmodels.Tenant, error) {
			return nil, repository.ErrNotFound
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	_, err := svc.GenerateAPIKey(context.Background(), testTenantID)
	if !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestLogout(t *testing.T) {
	sessionRepo := &mocks.MockTenantSessionRepo{}
	svc := newTenantService(&mocks.MockTenantRepo{}, sessionRepo)

	if err := svc.Logout(context.Background(), "token"); err != nil {
		t.Fatalf("Logout returned error: %v", err)
	}
	if sessionRepo.RevokeCalls != 1 || sessionRepo.LastHash != utils.HashToken("token") {
		t.Fatal("expected the session to be revoked by token hash")
	}
}

func TestLogout_EmptyToken(t *testing.T) {
	svc := newTenantService(&mocks.MockTenantRepo{}, &mocks.MockTenantSessionRepo{})

	if err := svc.Logout(context.Background(), "  "); !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestAuthenticateToken_Success(t *testing.T) {
	token, expiresAt, err := utils.GenerateTenantJWT(testTenantID, jwtSecret, time.Hour)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	sessionRepo := &mocks.MockTenantSessionRepo{
		GetSessionByTokenHashFn: func(context.Context, string) (*dbmodels.TenantSession, error) {
			return &dbmodels.TenantSession{TenantID: testTenantID, TokenHash: utils.HashToken(token), ExpiresAt: expiresAt}, nil
		},
	}
	svc := newTenantService(&mocks.MockTenantRepo{}, sessionRepo)

	tenantID, err := svc.AuthenticateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("AuthenticateToken returned error: %v", err)
	}
	if tenantID != testTenantID {
		t.Fatalf("expected tenant %q, got %q", testTenantID, tenantID)
	}
}

func TestAuthenticateToken_InvalidJWT(t *testing.T) {
	svc := newTenantService(&mocks.MockTenantRepo{}, &mocks.MockTenantSessionRepo{})

	if _, err := svc.AuthenticateToken(context.Background(), "nonsense"); !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestAuthenticateToken_NoSession(t *testing.T) {
	token, _, err := utils.GenerateTenantJWT(testTenantID, jwtSecret, time.Hour)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	sessionRepo := &mocks.MockTenantSessionRepo{
		GetSessionByTokenHashFn: func(context.Context, string) (*dbmodels.TenantSession, error) {
			return nil, repository.ErrNotFound
		},
	}
	svc := newTenantService(&mocks.MockTenantRepo{}, sessionRepo)

	if _, err := svc.AuthenticateToken(context.Background(), token); !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestAuthenticateToken_RevokedSession(t *testing.T) {
	token, expiresAt, err := utils.GenerateTenantJWT(testTenantID, jwtSecret, time.Hour)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	revokedAt := time.Now().UTC()
	sessionRepo := &mocks.MockTenantSessionRepo{
		GetSessionByTokenHashFn: func(context.Context, string) (*dbmodels.TenantSession, error) {
			return &dbmodels.TenantSession{TenantID: testTenantID, ExpiresAt: expiresAt, RevokedAt: &revokedAt}, nil
		},
	}
	svc := newTenantService(&mocks.MockTenantRepo{}, sessionRepo)

	if _, err := svc.AuthenticateToken(context.Background(), token); !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestAuthenticateToken_ExpiredSession(t *testing.T) {
	token, _, err := utils.GenerateTenantJWT(testTenantID, jwtSecret, time.Hour)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	sessionRepo := &mocks.MockTenantSessionRepo{
		GetSessionByTokenHashFn: func(context.Context, string) (*dbmodels.TenantSession, error) {
			return &dbmodels.TenantSession{TenantID: testTenantID, ExpiresAt: time.Now().UTC().Add(-time.Minute)}, nil
		},
	}
	svc := newTenantService(&mocks.MockTenantRepo{}, sessionRepo)

	if _, err := svc.AuthenticateToken(context.Background(), token); !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestRotateAPIKey_UpdatesExistingTenant(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByUserNameFn: func(_ context.Context, userName string) (*dbmodels.Tenant, error) {
			return &dbmodels.Tenant{Id: testTenantID, UserName: userName, Password: hashedPassword(t, "password")}, nil
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	resp, err := svc.RotateAPIKey(context.Background(), contracts.TenantRequest{Username: "alice", Password: "password"})
	if err != nil {
		t.Fatalf("RotateAPIKey returned error: %v", err)
	}
	if tenantRepo.CreateCalls != 0 {
		t.Fatal("rotating a key must not create a tenant row")
	}
	if tenantRepo.UpdateKeyCalls != 1 || tenantRepo.LastKeyTenantID != testTenantID {
		t.Fatalf("expected one in-place update for %s, got calls=%d tenant=%q", testTenantID, tenantRepo.UpdateKeyCalls, tenantRepo.LastKeyTenantID)
	}
	if _, err := uuid.Parse(resp.NewKey); err != nil {
		t.Fatalf("rotated key must be a random uuid, got %q: %v", resp.NewKey, err)
	}
	if strings.Contains(resp.NewKey, testTenantID) {
		t.Fatal("rotated key must not embed the tenant id")
	}
	if err := utils.CompareHashAndPassword([]byte(tenantRepo.LastAPIKey), []byte(resp.NewKey)); err != nil {
		t.Fatalf("stored key is not the bcrypt hash of the returned key: %v", err)
	}
	if want := utils.HashAPIKey(resp.NewKey); tenantRepo.LastAPIKeyLookup != want {
		t.Fatalf("expected lookup %q, got %q", want, tenantRepo.LastAPIKeyLookup)
	}
}

func TestRotateAPIKey_WrongPassword(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{
		GetTenantByUserNameFn: func(_ context.Context, userName string) (*dbmodels.Tenant, error) {
			return &dbmodels.Tenant{Id: testTenantID, UserName: userName, Password: hashedPassword(t, "password")}, nil
		},
	}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	_, err := svc.RotateAPIKey(context.Background(), contracts.TenantRequest{Username: "alice", Password: "wrong"})
	if !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if tenantRepo.UpdateKeyCalls != 0 {
		t.Fatal("a failed login must not touch the stored key")
	}
}

func TestRotateAPIKey_Validation(t *testing.T) {
	tenantRepo := &mocks.MockTenantRepo{}
	svc := newTenantService(tenantRepo, &mocks.MockTenantSessionRepo{})

	_, err := svc.RotateAPIKey(context.Background(), contracts.TenantRequest{Username: "alice"})
	if !errors.Is(err, service.ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest, got %v", err)
	}
	if tenantRepo.GetByNameCalls != 0 || tenantRepo.UpdateKeyCalls != 0 {
		t.Fatal("invalid input must not hit the repository")
	}
}

func TestAuthenticateToken_TenantMismatch(t *testing.T) {
	token, expiresAt, err := utils.GenerateTenantJWT(testTenantID, jwtSecret, time.Hour)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	sessionRepo := &mocks.MockTenantSessionRepo{
		GetSessionByTokenHashFn: func(context.Context, string) (*dbmodels.TenantSession, error) {
			return &dbmodels.TenantSession{TenantID: "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", ExpiresAt: expiresAt}, nil
		},
	}
	svc := newTenantService(&mocks.MockTenantRepo{}, sessionRepo)

	if _, err := svc.AuthenticateToken(context.Background(), token); !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}
