package mocks

import (
	"context"
	"time"

	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
)

// MockTenantRepo is a configurable repository.ITenantRepo used in tests.
type MockTenantRepo struct {
	CreateTenantFn            func(ctx context.Context, tenant *dbmodels.Tenant) error
	GetTenantByIDFn           func(ctx context.Context, tenantID string) (*dbmodels.Tenant, error)
	GetTenantByUserNameFn     func(ctx context.Context, userName string) (*dbmodels.Tenant, error)
	GetTenantByAPIKeyLookupFn func(ctx context.Context, lookup string) (*dbmodels.Tenant, error)
	ListTenantFn              func(ctx context.Context) ([]dbmodels.Tenant, error)
	UpdateAPIKeyFn            func(ctx context.Context, tenantID, apiKeyHash, apiKeyLookup string) error

	CreateCalls      int
	GetByIDCalls     int
	GetByNameCalls   int
	GetByLookupCalls int
	ListCalls        int
	UpdateKeyCalls   int

	LastCreated      *dbmodels.Tenant
	LastAPIKey       string
	LastAPIKeyLookup string
	LastKeyTenantID  string
	LastByName       string
	LastLookup       string
}

func (m *MockTenantRepo) CreateTenant(ctx context.Context, tenant *dbmodels.Tenant) error {
	m.CreateCalls++
	m.LastCreated = tenant
	if m.CreateTenantFn != nil {
		return m.CreateTenantFn(ctx, tenant)
	}
	return nil
}

func (m *MockTenantRepo) GetTenantByID(ctx context.Context, tenantID string) (*dbmodels.Tenant, error) {
	m.GetByIDCalls++
	if m.GetTenantByIDFn != nil {
		return m.GetTenantByIDFn(ctx, tenantID)
	}
	return nil, repository.ErrNotFound
}

func (m *MockTenantRepo) GetTenantByUserName(ctx context.Context, userName string) (*dbmodels.Tenant, error) {
	m.GetByNameCalls++
	m.LastByName = userName
	if m.GetTenantByUserNameFn != nil {
		return m.GetTenantByUserNameFn(ctx, userName)
	}
	return nil, repository.ErrNotFound
}

func (m *MockTenantRepo) GetTenantByAPIKeyLookup(ctx context.Context, lookup string) (*dbmodels.Tenant, error) {
	m.GetByLookupCalls++
	m.LastLookup = lookup
	if m.GetTenantByAPIKeyLookupFn != nil {
		return m.GetTenantByAPIKeyLookupFn(ctx, lookup)
	}
	return nil, repository.ErrNotFound
}

func (m *MockTenantRepo) ListTenant(ctx context.Context) ([]dbmodels.Tenant, error) {
	m.ListCalls++
	if m.ListTenantFn != nil {
		return m.ListTenantFn(ctx)
	}
	return []dbmodels.Tenant{}, nil
}

func (m *MockTenantRepo) UpdateAPIKey(ctx context.Context, tenantID, apiKeyHash, apiKeyLookup string) error {
	m.UpdateKeyCalls++
	m.LastAPIKey = apiKeyHash
	m.LastAPIKeyLookup = apiKeyLookup
	m.LastKeyTenantID = tenantID
	if m.UpdateAPIKeyFn != nil {
		return m.UpdateAPIKeyFn(ctx, tenantID, apiKeyHash, apiKeyLookup)
	}
	return nil
}

// MockTenantSessionRepo is a configurable repository.ITenantSessionRepo used in tests.
type MockTenantSessionRepo struct {
	CreateSessionFn         func(ctx context.Context, session *dbmodels.TenantSession) error
	GetSessionByTokenHashFn func(ctx context.Context, tokenHash string) (*dbmodels.TenantSession, error)
	RevokeSessionFn         func(ctx context.Context, tokenHash string) error
	RevokeTenantSessionsFn  func(ctx context.Context, tenantID string) error
	DeleteClearedSessionsFn func(ctx context.Context, now time.Time) (int64, error)

	CreateCalls  int
	GetCalls     int
	RevokeCalls  int
	CleanupCalls int

	LastSession *dbmodels.TenantSession
	LastHash    string
}

func (m *MockTenantSessionRepo) CreateSession(ctx context.Context, session *dbmodels.TenantSession) error {
	m.CreateCalls++
	m.LastSession = session
	if m.CreateSessionFn != nil {
		return m.CreateSessionFn(ctx, session)
	}
	return nil
}

func (m *MockTenantSessionRepo) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*dbmodels.TenantSession, error) {
	m.GetCalls++
	m.LastHash = tokenHash
	if m.GetSessionByTokenHashFn != nil {
		return m.GetSessionByTokenHashFn(ctx, tokenHash)
	}
	return nil, repository.ErrNotFound
}

func (m *MockTenantSessionRepo) RevokeSession(ctx context.Context, tokenHash string) error {
	m.RevokeCalls++
	m.LastHash = tokenHash
	if m.RevokeSessionFn != nil {
		return m.RevokeSessionFn(ctx, tokenHash)
	}
	return nil
}

func (m *MockTenantSessionRepo) RevokeTenantSessions(ctx context.Context, tenantID string) error {
	if m.RevokeTenantSessionsFn != nil {
		return m.RevokeTenantSessionsFn(ctx, tenantID)
	}
	return nil
}

func (m *MockTenantSessionRepo) DeleteClearedSessions(ctx context.Context, now time.Time) (int64, error) {
	m.CleanupCalls++
	if m.DeleteClearedSessionsFn != nil {
		return m.DeleteClearedSessionsFn(ctx, now)
	}
	return 0, nil
}

// MockTenantService is a configurable service.ITenant used in handler tests.
type MockTenantService struct {
	CreateTenantFn      func(ctx context.Context, req contracts.TenantRequest) (*contracts.TenantResponse, error)
	ListTenantFn        func(ctx context.Context, tenantID string) (*contracts.ListTenantResponse, error)
	LoginFn             func(ctx context.Context, req contracts.TenantRequest) (*contracts.LoginResponse, error)
	GenerateAPIKeyFn    func(ctx context.Context, tenantID string) (*contracts.UpdateTenantAPIKeyResponse, error)
	RotateAPIKeyFn      func(ctx context.Context, req contracts.TenantRequest) (*contracts.UpdateTenantAPIKeyResponse, error)
	LogoutFn            func(ctx context.Context, token string) error
	AuthenticateTokenFn func(ctx context.Context, token string) (string, error)

	CreateCalls int
	ListCalls   int
	LoginCalls  int
	KeyCalls    int
	LogoutCalls int

	LastTenantID      string
	LastToken         string
	LastRotateRequest contracts.TenantRequest
}

func (m *MockTenantService) CreateTenant(ctx context.Context, req contracts.TenantRequest) (*contracts.TenantResponse, error) {
	m.CreateCalls++
	if m.CreateTenantFn != nil {
		return m.CreateTenantFn(ctx, req)
	}
	return nil, ErrNotImplemented
}

func (m *MockTenantService) ListTenant(ctx context.Context, tenantID string) (*contracts.ListTenantResponse, error) {
	m.ListCalls++
	m.LastTenantID = tenantID
	if m.ListTenantFn != nil {
		return m.ListTenantFn(ctx, tenantID)
	}
	return nil, ErrNotImplemented
}

func (m *MockTenantService) Login(ctx context.Context, req contracts.TenantRequest) (*contracts.LoginResponse, error) {
	m.LoginCalls++
	if m.LoginFn != nil {
		return m.LoginFn(ctx, req)
	}
	return nil, ErrNotImplemented
}

func (m *MockTenantService) GenerateAPIKey(ctx context.Context, tenantID string) (*contracts.UpdateTenantAPIKeyResponse, error) {
	m.KeyCalls++
	m.LastTenantID = tenantID
	if m.GenerateAPIKeyFn != nil {
		return m.GenerateAPIKeyFn(ctx, tenantID)
	}
	return nil, ErrNotImplemented
}

func (m *MockTenantService) RotateAPIKey(ctx context.Context, req contracts.TenantRequest) (*contracts.UpdateTenantAPIKeyResponse, error) {
	m.LastRotateRequest = req
	if m.RotateAPIKeyFn != nil {
		return m.RotateAPIKeyFn(ctx, req)
	}
	return nil, ErrNotImplemented
}

func (m *MockTenantService) Logout(ctx context.Context, token string) error {
	m.LogoutCalls++
	m.LastToken = token
	if m.LogoutFn != nil {
		return m.LogoutFn(ctx, token)
	}
	return nil
}

func (m *MockTenantService) AuthenticateToken(ctx context.Context, token string) (string, error) {
	m.LastToken = token
	if m.AuthenticateTokenFn != nil {
		return m.AuthenticateTokenFn(ctx, token)
	}
	return "", ErrNotImplemented
}
