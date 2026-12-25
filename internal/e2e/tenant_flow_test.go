// Package e2e_test wires the real tenant service, handlers and middleware
// together over in-memory repositories, then drives the whole flow over HTTP.
package e2e_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/handlers"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/middleware"
	"github.com/vviveksharma/shardrelay/internal/mocks"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"github.com/vviveksharma/shardrelay/internal/service"
	"github.com/vviveksharma/shardrelay/utils"
)

const testJWTSecret = "e2e-secret"

// memoryTenantRepo keeps tenants in a map and honours the same unique
// constraints as Postgres so the flow behaves like the real repository.
type memoryTenantRepo struct {
	mu      sync.Mutex
	tenants map[string]*dbmodels.Tenant
}

func newMemoryTenantRepo() *memoryTenantRepo {
	return &memoryTenantRepo{tenants: make(map[string]*dbmodels.Tenant)}
}

func (r *memoryTenantRepo) CreateTenant(_ context.Context, tenant *dbmodels.Tenant) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, existing := range r.tenants {
		if existing.UserName == tenant.UserName {
			return repository.ErrTenantConflict
		}
	}
	copy := *tenant
	copy.CreatedAt = time.Now().UTC()
	copy.UpdatedAt = copy.CreatedAt
	r.tenants[copy.Id] = &copy
	return nil
}

func (r *memoryTenantRepo) GetTenantByID(_ context.Context, tenantID string) (*dbmodels.Tenant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	tenant, ok := r.tenants[tenantID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	copy := *tenant
	return &copy, nil
}

func (r *memoryTenantRepo) GetTenantByUserName(_ context.Context, userName string) (*dbmodels.Tenant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, tenant := range r.tenants {
		if tenant.UserName == userName {
			copy := *tenant
			return &copy, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (r *memoryTenantRepo) GetTenantByAPIKeyLookup(_ context.Context, lookup string) (*dbmodels.Tenant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if lookup == "" {
		return nil, repository.ErrNotFound
	}
	for _, tenant := range r.tenants {
		if tenant.APIKeyLookup == lookup {
			copy := *tenant
			return &copy, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (r *memoryTenantRepo) ListTenant(_ context.Context) ([]dbmodels.Tenant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]dbmodels.Tenant, 0, len(r.tenants))
	for _, tenant := range r.tenants {
		out = append(out, *tenant)
	}
	return out, nil
}

func (r *memoryTenantRepo) UpdateAPIKey(_ context.Context, tenantID, apiKeyHash, apiKeyLookup string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	tenant, ok := r.tenants[tenantID]
	if !ok {
		return repository.ErrNotFound
	}
	tenant.ApiKey = apiKeyHash
	tenant.APIKeyLookup = apiKeyLookup
	tenant.UpdatedAt = time.Now().UTC()
	return nil
}

// memorySessionRepo stores sessions by token hash.
type memorySessionRepo struct {
	mu       sync.Mutex
	sessions map[string]*dbmodels.TenantSession
}

func newMemorySessionRepo() *memorySessionRepo {
	return &memorySessionRepo{sessions: make(map[string]*dbmodels.TenantSession)}
}

func (r *memorySessionRepo) CreateSession(_ context.Context, session *dbmodels.TenantSession) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	copy := *session
	r.sessions[session.TokenHash] = &copy
	return nil
}

func (r *memorySessionRepo) GetSessionByTokenHash(_ context.Context, tokenHash string) (*dbmodels.TenantSession, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, ok := r.sessions[tokenHash]
	if !ok {
		return nil, repository.ErrNotFound
	}
	copy := *session
	return &copy, nil
}

func (r *memorySessionRepo) RevokeSession(_ context.Context, tokenHash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, ok := r.sessions[tokenHash]
	if !ok || session.RevokedAt != nil {
		return repository.ErrNotFound
	}
	now := time.Now().UTC()
	session.RevokedAt = &now
	return nil
}

func (r *memorySessionRepo) RevokeTenantSessions(_ context.Context, tenantID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now().UTC()
	for _, session := range r.sessions {
		if session.TenantID == tenantID && session.RevokedAt == nil {
			session.RevokedAt = &now
		}
	}
	return nil
}

func (r *memorySessionRepo) DeleteClearedSessions(_ context.Context, now time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var deleted int64
	for hash, session := range r.sessions {
		if session.ExpiresAt.Before(now) || session.RevokedAt != nil {
			delete(r.sessions, hash)
			deleted++
		}
	}
	return deleted, nil
}

type testApp struct {
	app      *fiber.App
	tenants  *memoryTenantRepo
	docSvc   *mocks.MockDocumentService
	tenantID string // filled by createTenant
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()

	tenantRepo := newMemoryTenantRepo()
	sessionRepo := newMemorySessionRepo()
	tenantSvc := service.NewTenantService(tenantRepo, sessionRepo, testJWTSecret, time.Hour, []string{"alice"}, logger.Nop())
	docSvc := &mocks.MockDocumentService{
		ListDocumentsFn: func(context.Context, string, string, string) (*contracts.ListDocumentsResponse, error) {
			return &contracts.ListDocumentsResponse{Documents: []contracts.DocumentResponse{}, Total: 0}, nil
		},
	}

	app := fiber.New()
	api := app.Group("/api/v1")
	tenantHandler := handlers.NewTenantHandler(tenantSvc, logger.Nop())
	tenantHandler.RegisterPublic(api)
	tenantHandler.RegisterProtected(api, middleware.JWTAuth(tenantSvc, logger.Nop()))
	handlers.NewDocumentHandler(docSvc, logger.Nop(), nil).
		Register(api, middleware.APIKeyAuth(tenantRepo, logger.Nop()))

	return &testApp{app: app, tenants: tenantRepo, docSvc: docSvc}
}

func (ta *testApp) do(t *testing.T, method, path, body string, headers map[string]string) (int, []byte) {
	t.Helper()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, path, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != "" {
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := ta.app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, payload
}

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()

	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return out
}

// TestTenantFlow_CreateLoginRotateAndUseKey walks the documented path end to
// end: create tenant -> login -> issue key -> rotate key with credentials ->
// call the documents API with the new key, while the old key is rejected.
func TestTenantFlow_CreateLoginRotateAndUseKey(t *testing.T) {
	ta := newTestApp(t)

	// 1. Create the tenant.
	status, body := ta.do(t, http.MethodPost, "/api/v1/tenants", `{"user_name":"alice","password":"change-me"}`, nil)
	if status != fiber.StatusCreated {
		t.Fatalf("create tenant: expected 201, got %d (%s)", status, body)
	}

	// 2. Log in and receive a JWT backed by a session row.
	status, body = ta.do(t, http.MethodPost, "/api/v1/tenants/login", `{"user_name":"alice","password":"change-me"}`, nil)
	if status != fiber.StatusOK {
		t.Fatalf("login: expected 200, got %d (%s)", status, body)
	}
	login := decode[contracts.LoginResponse](t, body)
	if login.Token == "" || !login.ExpiresAt.After(time.Now()) {
		t.Fatalf("unexpected login response: %+v", login)
	}
	bearer := map[string]string{"Authorization": "Bearer " + login.Token}

	// 3. Issue the first API key with the JWT.
	status, body = ta.do(t, http.MethodPost, "/api/v1/tenants/api-key", "", bearer)
	if status != fiber.StatusOK {
		t.Fatalf("issue key: expected 200, got %d (%s)", status, body)
	}
	firstKey := decode[contracts.UpdateTenantAPIKeyResponse](t, body).NewKey
	if _, err := uuid.Parse(firstKey); err != nil {
		t.Fatalf("first key is not a uuid: %q (%v)", firstKey, err)
	}
	if strings.Contains(firstKey, "alice") {
		t.Fatalf("key must not expose the tenant: %q", firstKey)
	}

	tenants, err := ta.tenants.ListTenant(context.Background())
	if err != nil || len(tenants) != 1 {
		t.Fatalf("expected exactly one tenant, got %d (%v)", len(tenants), err)
	}
	tenantID := tenants[0].Id

	// 4. The first key works and is scoped to that tenant.
	status, body = ta.do(t, http.MethodGet, "/api/v1/documents", "", map[string]string{constants.APIKeyHeader: firstKey})
	if status != fiber.StatusOK {
		t.Fatalf("list documents with first key: expected 200, got %d (%s)", status, body)
	}
	if ta.docSvc.LastTenantID != tenantID {
		t.Fatalf("expected tenant %q, got %q", tenantID, ta.docSvc.LastTenantID)
	}

	// 5. Rotate the key with credentials only (no JWT).
	status, body = ta.do(t, http.MethodPost, "/api/v1/tenants/api-key/rotate", `{"user_name":"alice","password":"change-me"}`, nil)
	if status != fiber.StatusOK {
		t.Fatalf("rotate key: expected 200, got %d (%s)", status, body)
	}
	secondKey := decode[contracts.UpdateTenantAPIKeyResponse](t, body).NewKey
	if secondKey == firstKey {
		t.Fatal("rotation must issue a new key")
	}
	if _, err := uuid.Parse(secondKey); err != nil {
		t.Fatalf("rotated key is not a uuid: %q (%v)", secondKey, err)
	}

	// Rotation must update the existing row, never add a tenant.
	tenants, err = ta.tenants.ListTenant(context.Background())
	if err != nil || len(tenants) != 1 {
		t.Fatalf("rotation must not create a tenant row, got %d rows (%v)", len(tenants), err)
	}
	if tenants[0].Id != tenantID {
		t.Fatalf("tenant id changed from %q to %q", tenantID, tenants[0].Id)
	}
	if err := utils.CompareHashAndPassword([]byte(tenants[0].ApiKey), []byte(secondKey)); err != nil {
		t.Fatalf("stored hash does not verify the new key: %v", err)
	}
	if tenants[0].APIKeyLookup != utils.HashAPIKey(secondKey) {
		t.Fatal("stored lookup value does not match the new key")
	}

	// 6. The new key works; the rotated-out key no longer does.
	status, body = ta.do(t, http.MethodGet, "/api/v1/documents", "", map[string]string{constants.APIKeyHeader: secondKey})
	if status != fiber.StatusOK {
		t.Fatalf("list documents with rotated key: expected 200, got %d (%s)", status, body)
	}
	if ta.docSvc.LastTenantID != tenantID {
		t.Fatalf("rotated key resolved to %q, want %q", ta.docSvc.LastTenantID, tenantID)
	}

	status, body = ta.do(t, http.MethodGet, "/api/v1/documents", "", map[string]string{constants.APIKeyHeader: firstKey})
	if status != fiber.StatusUnauthorized {
		t.Fatalf("old key must be rejected, got %d (%s)", status, body)
	}

	// 7. Session-backed routes still work after rotation, then logout kills them.
	status, body = ta.do(t, http.MethodGet, "/api/v1/tenants", "", bearer)
	if status != fiber.StatusOK {
		t.Fatalf("list tenants after rotation: expected 200, got %d (%s)", status, body)
	}
	if list := decode[contracts.ListTenantResponse](t, body); len(list.Tenants) != 1 || list.Tenants[0].UserName != "alice" {
		t.Fatalf("unexpected tenant list: %+v", list)
	}

	status, body = ta.do(t, http.MethodPost, "/api/v1/tenants/logout", "", bearer)
	if status != fiber.StatusOK {
		t.Fatalf("logout: expected 200, got %d (%s)", status, body)
	}
	status, body = ta.do(t, http.MethodGet, "/api/v1/tenants", "", bearer)
	if status != fiber.StatusUnauthorized {
		t.Fatalf("revoked token must be rejected, got %d (%s)", status, body)
	}

	// 8. A second tenant cannot see the first tenant's scope: its key resolves
	// to its own id and its own key is unrelated.
	status, body = ta.do(t, http.MethodPost, "/api/v1/tenants", `{"user_name":"bob","password":"hunter2"}`, nil)
	if status != fiber.StatusCreated {
		t.Fatalf("create second tenant: expected 201, got %d (%s)", status, body)
	}
	status, body = ta.do(t, http.MethodPost, "/api/v1/tenants/api-key/rotate", `{"user_name":"bob","password":"hunter2"}`, nil)
	if status != fiber.StatusOK {
		t.Fatalf("rotate bob key: expected 200, got %d (%s)", status, body)
	}
	bobKey := decode[contracts.UpdateTenantAPIKeyResponse](t, body).NewKey

	status, body = ta.do(t, http.MethodGet, "/api/v1/documents", "", map[string]string{constants.APIKeyHeader: bobKey})
	if status != fiber.StatusOK {
		t.Fatalf("list documents as bob: expected 200, got %d (%s)", status, body)
	}
	if ta.docSvc.LastTenantID == tenantID {
		t.Fatal("bob's key must not resolve to alice's tenant")
	}

}
