package middleware_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/middleware"
	"github.com/vviveksharma/shardrelay/internal/mocks"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"github.com/vviveksharma/shardrelay/utils"
)

func apiKeyApp(repo repository.ITenantRepo) *fiber.App {
	app := fiber.New()
	app.Get("/documents", middleware.APIKeyAuth(repo, logger.Nop()), func(c fiber.Ctx) error {
		tenantID, _ := c.Locals(constants.TenantIDLocalKey).(string)
		return c.Status(fiber.StatusOK).JSON(fiber.Map{"tenant_id": tenantID})
	})
	return app
}

func jwtApp(auth middleware.TokenAuthenticator) *fiber.App {
	app := fiber.New()
	app.Get("/tenants", middleware.JWTAuth(auth, logger.Nop()), func(c fiber.Ctx) error {
		tenantID, _ := c.Locals(constants.TenantIDLocalKey).(string)
		return c.Status(fiber.StatusOK).JSON(fiber.Map{"tenant_id": tenantID})
	})
	return app
}

func do(t *testing.T, app *fiber.App, path string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, path, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("perform request: %v", err)
	}
	defer resp.Body.Close()

	body := make([]byte, 0)
	buf := make([]byte, 1024)
	for {
		n, err := resp.Body.Read(buf)
		body = append(body, buf[:n]...)
		if err != nil {
			break
		}
	}
	return resp, body
}

func tenantWithKey(t *testing.T, tenantID, apiKey string) dbmodels.Tenant {
	t.Helper()
	hash, err := utils.GenerateFromPassword([]byte(apiKey))
	if err != nil {
		t.Fatalf("hash api key: %v", err)
	}
	return dbmodels.Tenant{
		Id:           tenantID,
		UserName:     "alice",
		ApiKey:       string(hash),
		APIKeyLookup: utils.HashAPIKey(apiKey),
	}
}

// repoWithTenants behaves like the indexed lookup: one row per sha256 value.
func repoWithTenants(tenants ...dbmodels.Tenant) *mocks.MockTenantRepo {
	return &mocks.MockTenantRepo{
		GetTenantByAPIKeyLookupFn: func(_ context.Context, lookup string) (*dbmodels.Tenant, error) {
			for i := range tenants {
				if tenants[i].APIKeyLookup == lookup {
					return &tenants[i], nil
				}
			}
			return nil, repository.ErrNotFound
		},
	}
}

func TestAPIKeyAuth_Success(t *testing.T) {
	tenantID := uuid.NewString()
	apiKey := utils.NewAPIKey()
	repo := repoWithTenants(
		tenantWithKey(t, uuid.NewString(), utils.NewAPIKey()),
		tenantWithKey(t, tenantID, apiKey),
	)

	resp, body := do(t, apiKeyApp(repo), "/documents", map[string]string{constants.APIKeyHeader: apiKey})
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}

	var got map[string]string
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if got["tenant_id"] != tenantID {
		t.Fatalf("expected tenant %q in locals, got %q", tenantID, got["tenant_id"])
	}
}

func TestAPIKeyAuth_MissingKey(t *testing.T) {
	resp, body := do(t, apiKeyApp(&mocks.MockTenantRepo{}), "/documents", nil)
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d (%s)", resp.StatusCode, body)
	}

	var errResp contracts.ErrorResponse
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if errResp.Error.Code != "UNAUTHORIZED" {
		t.Fatalf("unexpected error code: %+v", errResp.Error)
	}
}

func TestAPIKeyAuth_MalformedKey(t *testing.T) {
	repo := repoWithTenants(tenantWithKey(t, uuid.NewString(), utils.NewAPIKey()))

	resp, _ := do(t, apiKeyApp(repo), "/documents", map[string]string{constants.APIKeyHeader: "nonsense"})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
	if repo.GetByLookupCalls != 0 {
		t.Fatal("a malformed key must be rejected before querying the database")
	}
}

func TestAPIKeyAuth_UnknownTenant(t *testing.T) {
	repo := repoWithTenants(tenantWithKey(t, uuid.NewString(), utils.NewAPIKey()))

	resp, _ := do(t, apiKeyApp(repo), "/documents", map[string]string{constants.APIKeyHeader: utils.NewAPIKey()})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestAPIKeyAuth_NoTenants(t *testing.T) {
	resp, _ := do(t, apiKeyApp(repoWithTenants()), "/documents", map[string]string{constants.APIKeyHeader: utils.NewAPIKey()})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestAPIKeyAuth_TenantWithoutKey(t *testing.T) {
	repo := repoWithTenants(dbmodels.Tenant{Id: uuid.NewString(), UserName: "alice"})

	resp, _ := do(t, apiKeyApp(repo), "/documents", map[string]string{constants.APIKeyHeader: utils.NewAPIKey()})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestAPIKeyAuth_RepositoryError(t *testing.T) {
	repo := &mocks.MockTenantRepo{
		GetTenantByAPIKeyLookupFn: func(context.Context, string) (*dbmodels.Tenant, error) {
			return nil, repository.ErrNotFound
		},
	}

	resp, _ := do(t, apiKeyApp(repo), "/documents", map[string]string{constants.APIKeyHeader: utils.NewAPIKey()})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestJWTAuth_Success(t *testing.T) {
	tenantID := uuid.NewString()
	auth := &mocks.MockTenantService{
		AuthenticateTokenFn: func(context.Context, string) (string, error) {
			return tenantID, nil
		},
	}

	resp, body := do(t, jwtApp(auth), "/tenants", map[string]string{"Authorization": "Bearer token-123"})
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}
	if auth.LastToken != "token-123" {
		t.Fatalf("expected the bearer token to be forwarded, got %q", auth.LastToken)
	}

	var got map[string]string
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if got["tenant_id"] != tenantID {
		t.Fatalf("expected tenant %q in locals, got %q", tenantID, got["tenant_id"])
	}
}

func TestJWTAuth_MissingToken(t *testing.T) {
	resp, _ := do(t, jwtApp(&mocks.MockTenantService{}), "/tenants", nil)
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestJWTAuth_InvalidScheme(t *testing.T) {
	resp, _ := do(t, jwtApp(&mocks.MockTenantService{}), "/tenants", map[string]string{"Authorization": "Basic token"})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestJWTAuth_RejectedToken(t *testing.T) {
	auth := &mocks.MockTenantService{
		AuthenticateTokenFn: func(context.Context, string) (string, error) {
			return "", utils.ErrInvalidToken
		},
	}

	resp, _ := do(t, jwtApp(auth), "/tenants", map[string]string{"Authorization": "Bearer expired"})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestBearerToken(t *testing.T) {
	if got := middleware.BearerToken("Bearer abc"); got != "abc" {
		t.Fatalf("expected abc, got %q", got)
	}
	if got := middleware.BearerToken("bearer abc"); got != "abc" {
		t.Fatalf("scheme comparison must be case-insensitive, got %q", got)
	}
	for _, header := range []string{"", "abc", "Bearer", "Basic abc"} {
		if got := middleware.BearerToken(header); got != "" {
			t.Fatalf("expected empty token for %q, got %q", header, got)
		}
	}
}
