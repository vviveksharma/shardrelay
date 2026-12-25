package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/handlers"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/mocks"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/service"
)

func newTestTenantApp(svc service.ITenant) *fiber.App {
	app := fiber.New()
	handler := handlers.NewTenantHandler(svc, logger.Nop())
	group := app.Group("/api/v1")
	handler.RegisterPublic(group)
	handler.RegisterProtected(group, withTenant)
	return app
}

func TestCreateTenant_Success(t *testing.T) {
	svc := &mocks.MockTenantService{
		CreateTenantFn: func(context.Context, contracts.TenantRequest) (*contracts.TenantResponse, error) {
			return &contracts.TenantResponse{Message: "tenant created successfully"}, nil
		},
	}
	app := newTestTenantApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/tenants", `{"user_name":"alice","password":"password"}`)
	if resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected 201, got %d (%s)", resp.StatusCode, body)
	}
	if svc.CreateCalls != 1 {
		t.Fatal("expected the service to be called once")
	}
}

func TestRegisterPublic_AppliesMiddlewareToRegistration(t *testing.T) {
	svc := &mocks.MockTenantService{}
	app := fiber.New()
	group := app.Group("/api/v1")
	blocked := func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusTooManyRequests)
	}
	handlers.NewTenantHandler(svc, logger.Nop()).RegisterPublic(group, blocked)

	resp, _ := perform(t, app, http.MethodPost, "/api/v1/tenants", `{"user_name":"alice","password":"password"}`)
	if resp.StatusCode != fiber.StatusTooManyRequests {
		t.Fatalf("expected the limiter to run before registration, got %d", resp.StatusCode)
	}
	if svc.CreateCalls != 0 {
		t.Fatal("registration must not reach the service when the limiter rejects it")
	}
}

func TestCreateTenant_InvalidJSON(t *testing.T) {
	app := newTestTenantApp(&mocks.MockTenantService{})

	resp, body := perform(t, app, http.MethodPost, "/api/v1/tenants", `{bad`)
	if resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected 400, got %d (%s)", resp.StatusCode, body)
	}
}

func TestCreateTenant_Conflict(t *testing.T) {
	svc := &mocks.MockTenantService{
		CreateTenantFn: func(context.Context, contracts.TenantRequest) (*contracts.TenantResponse, error) {
			return nil, service.ErrConflict
		},
	}
	app := newTestTenantApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/tenants", `{"user_name":"alice","password":"password"}`)
	if resp.StatusCode != fiber.StatusConflict {
		t.Fatalf("expected 409, got %d (%s)", resp.StatusCode, body)
	}
}

func TestCreateTenant_InvalidRequest(t *testing.T) {
	svc := &mocks.MockTenantService{
		CreateTenantFn: func(context.Context, contracts.TenantRequest) (*contracts.TenantResponse, error) {
			return nil, service.ErrInvalidRequest
		},
	}
	app := newTestTenantApp(svc)

	resp, _ := perform(t, app, http.MethodPost, "/api/v1/tenants", `{}`)
	if resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestLogin_Success(t *testing.T) {
	expiresAt := time.Now().UTC().Add(time.Hour)
	svc := &mocks.MockTenantService{
		LoginFn: func(context.Context, contracts.TenantRequest) (*contracts.LoginResponse, error) {
			return &contracts.LoginResponse{Token: "jwt-token", ExpiresAt: expiresAt}, nil
		},
	}
	app := newTestTenantApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/tenants/login", `{"user_name":"alice","password":"password"}`)
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}

	var got contracts.LoginResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Token != "jwt-token" {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestLogin_Unauthorized(t *testing.T) {
	svc := &mocks.MockTenantService{
		LoginFn: func(context.Context, contracts.TenantRequest) (*contracts.LoginResponse, error) {
			return nil, service.ErrUnauthorized
		},
	}
	app := newTestTenantApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/tenants/login", `{"user_name":"alice","password":"wrong"}`)
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d (%s)", resp.StatusCode, body)
	}

	var errResp contracts.ErrorResponse
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp.Error.Code != "UNAUTHORIZED" {
		t.Fatalf("unexpected error: %+v", errResp.Error)
	}
}

func TestListTenant_Success(t *testing.T) {
	svc := &mocks.MockTenantService{
		ListTenantFn: func(_ context.Context, tenantID string) (*contracts.ListTenantResponse, error) {
			return &contracts.ListTenantResponse{
				Tenants: []contracts.TenantSummary{{TenantID: tenantID, UserName: "alice"}},
			}, nil
		},
	}
	app := newTestTenantApp(svc)

	resp, body := perform(t, app, http.MethodGet, "/api/v1/tenants", "")
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}

	var got contracts.ListTenantResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got.Tenants) != 1 || got.Tenants[0].UserName != "alice" {
		t.Fatalf("unexpected response: %+v", got)
	}
	if svc.LastTenantID != testTenantID {
		t.Fatalf("expected the authenticated tenant to be used, got %q", svc.LastTenantID)
	}
	if strings.Contains(string(body), "password") || strings.Contains(string(body), "api_key") {
		t.Fatalf("response must not leak credentials: %s", body)
	}
}

func TestListTenant_Forbidden(t *testing.T) {
	svc := &mocks.MockTenantService{
		ListTenantFn: func(context.Context, string) (*contracts.ListTenantResponse, error) {
			return nil, service.ErrForbidden
		},
	}
	app := newTestTenantApp(svc)

	resp, body := perform(t, app, http.MethodGet, "/api/v1/tenants", "")
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("expected 403, got %d (%s)", resp.StatusCode, body)
	}

	var errResp contracts.ErrorResponse
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp.Error.Code != "FORBIDDEN" {
		t.Fatalf("unexpected error: %+v", errResp.Error)
	}
}

func TestGenerateAPIKey_Success(t *testing.T) {
	svc := &mocks.MockTenantService{
		GenerateAPIKeyFn: func(_ context.Context, tenantID string) (*contracts.UpdateTenantAPIKeyResponse, error) {
			return &contracts.UpdateTenantAPIKeyResponse{NewKey: tenantID + ".secret"}, nil
		},
	}
	app := newTestTenantApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/tenants/api-key", "")
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}
	if svc.KeyCalls != 1 || svc.LastTenantID != testTenantID {
		t.Fatalf("expected the authenticated tenant to be used, got %q", svc.LastTenantID)
	}

	var got contracts.UpdateTenantAPIKeyResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.NewKey != testTenantID+".secret" {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestRotateAPIKey_Success(t *testing.T) {
	svc := &mocks.MockTenantService{
		RotateAPIKeyFn: func(_ context.Context, req contracts.TenantRequest) (*contracts.UpdateTenantAPIKeyResponse, error) {
			return &contracts.UpdateTenantAPIKeyResponse{NewKey: "key-for-" + req.Username}, nil
		},
	}
	app := newTestTenantApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/tenants/api-key/rotate", `{"user_name":"alice","password":"password"}`)
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}

	var got contracts.UpdateTenantAPIKeyResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.NewKey != "key-for-alice" {
		t.Fatalf("unexpected key: %+v", got)
	}
	if svc.LastRotateRequest.Username != "alice" || svc.LastRotateRequest.Password != "password" {
		t.Fatalf("credentials were not forwarded: %+v", svc.LastRotateRequest)
	}
}

func TestRotateAPIKey_InvalidCredentials(t *testing.T) {
	svc := &mocks.MockTenantService{
		RotateAPIKeyFn: func(context.Context, contracts.TenantRequest) (*contracts.UpdateTenantAPIKeyResponse, error) {
			return nil, service.ErrUnauthorized
		},
	}
	app := newTestTenantApp(svc)

	resp, _ := perform(t, app, http.MethodPost, "/api/v1/tenants/api-key/rotate", `{"user_name":"alice","password":"wrong"}`)
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestRotateAPIKey_InvalidJSON(t *testing.T) {
	app := newTestTenantApp(&mocks.MockTenantService{})

	resp, _ := perform(t, app, http.MethodPost, "/api/v1/tenants/api-key/rotate", `{bad`)
	if resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestGenerateAPIKey_NotFound(t *testing.T) {
	svc := &mocks.MockTenantService{
		GenerateAPIKeyFn: func(context.Context, string) (*contracts.UpdateTenantAPIKeyResponse, error) {
			return nil, service.ErrNotFound
		},
	}
	app := newTestTenantApp(svc)

	resp, _ := perform(t, app, http.MethodPost, "/api/v1/tenants/api-key", "")
	if resp.StatusCode != fiber.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
}

func TestGenerateAPIKey_ServiceError(t *testing.T) {
	svc := &mocks.MockTenantService{
		GenerateAPIKeyFn: func(context.Context, string) (*contracts.UpdateTenantAPIKeyResponse, error) {
			return nil, errors.New("db down")
		},
	}
	app := newTestTenantApp(svc)

	resp, _ := perform(t, app, http.MethodPost, "/api/v1/tenants/api-key", "")
	if resp.StatusCode != fiber.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", resp.StatusCode)
	}
}

func TestLogout_Success(t *testing.T) {
	svc := &mocks.MockTenantService{
		LogoutFn: func(context.Context, string) error { return nil },
	}
	app := newTestTenantApp(svc)

	req, err := http.NewRequest(http.MethodPost, "/api/v1/tenants/logout", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer jwt-token")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("perform request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if svc.LogoutCalls != 1 || svc.LastToken != "jwt-token" {
		t.Fatalf("expected the bearer token to be revoked, got %q", svc.LastToken)
	}
}
