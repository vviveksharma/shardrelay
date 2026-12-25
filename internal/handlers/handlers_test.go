package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/handlers"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/mocks"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/service"
)

const testTenantID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

// withTenant stands in for the API key middleware: it authenticates and stores
// the tenant id in Locals, exactly as middleware.APIKeyAuth does.
func withTenant(c fiber.Ctx) error {
	c.Locals(constants.TenantIDLocalKey, testTenantID)
	return c.Next()
}

func newTestApp(svc service.IDocument) *fiber.App {
	app := fiber.New()
	handlers.NewDocumentHandler(svc, logger.Nop(), nil).Register(app.Group("/api/v1"), withTenant)
	return app
}

func perform(t *testing.T, app *fiber.App, method, path, body string) (*http.Response, []byte) {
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
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("perform request: %v", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, respBody
}

func TestCreateDocument_Success(t *testing.T) {
	svc := &mocks.MockDocumentService{
		CreateDocumentFn: func(_ context.Context, tenantID string, req contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error) {
			return &contracts.CreateDocumentResponse{
				DocID:     "doc-1",
				Filename:  req.Filename,
				Namespace: "default",
				Status:    "PENDING",
			}, nil
		},
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/documents",
		`{"filename":"a.pdf","content_type":"application/pdf"}`)

	if resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected 201, got %d (%s)", resp.StatusCode, body)
	}

	var got contracts.CreateDocumentResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.DocID != "doc-1" || got.Status != "PENDING" {
		t.Fatalf("unexpected response: %+v", got)
	}
	if svc.CreateCalls != 1 || svc.LastCreateReq.Filename != "a.pdf" {
		t.Fatalf("service was not called with the request body")
	}
	if svc.LastTenantID != testTenantID {
		t.Fatalf("expected tenant %q to be forwarded, got %q", testTenantID, svc.LastTenantID)
	}
}

func TestCreateDocument_InvalidJSON(t *testing.T) {
	app := newTestApp(&mocks.MockDocumentService{})

	resp, body := perform(t, app, http.MethodPost, "/api/v1/documents", `{bad`)

	if resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected 400, got %d (%s)", resp.StatusCode, body)
	}

	var errResp contracts.ErrorResponse
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp.Error.Code != "INVALID_REQUEST" {
		t.Fatalf("expected INVALID_REQUEST, got %+v", errResp.Error)
	}
}

func TestCreateDocument_ServiceInvalidRequest(t *testing.T) {
	svc := &mocks.MockDocumentService{
		CreateDocumentFn: func(context.Context, string, contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error) {
			return nil, fmt.Errorf("%w: filename and content_type are required", service.ErrInvalidRequest)
		},
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/documents", `{"filename":""}`)

	if resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected 400, got %d (%s)", resp.StatusCode, body)
	}
}

func TestCreateDocument_ServiceError(t *testing.T) {
	svc := &mocks.MockDocumentService{
		CreateDocumentFn: func(context.Context, string, contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error) {
			return nil, errors.New("database down")
		},
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/documents",
		`{"filename":"a.pdf","content_type":"application/pdf"}`)

	if resp.StatusCode != fiber.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", resp.StatusCode)
	}

	var errResp contracts.ErrorResponse
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp.Error.Code != "INTERNAL_ERROR" {
		t.Fatalf("expected INTERNAL_ERROR, got %+v", errResp.Error)
	}
}

func TestListDocuments(t *testing.T) {
	svc := &mocks.MockDocumentService{
		ListDocumentsFn: func(context.Context, string, string, string) (*contracts.ListDocumentsResponse, error) {
			return &contracts.ListDocumentsResponse{
				Documents: []contracts.DocumentResponse{{DocID: "doc-1", Filename: "a.pdf", Status: "INDEXED"}},
				Total:     1,
			}, nil
		},
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodGet, "/api/v1/documents?namespace=docs&status=INDEXED", "")

	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}

	var got contracts.ListDocumentsResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Total != 1 || len(got.Documents) != 1 {
		t.Fatalf("unexpected response: %+v", got)
	}
	if svc.LastNamespace != "docs" || svc.LastStatus != "INDEXED" {
		t.Fatalf("query params were not forwarded: namespace=%q status=%q", svc.LastNamespace, svc.LastStatus)
	}
	if svc.LastTenantID != testTenantID {
		t.Fatalf("expected tenant %q to be forwarded, got %q", testTenantID, svc.LastTenantID)
	}
}

func TestGetDocument_Success(t *testing.T) {
	svc := &mocks.MockDocumentService{
		GetDocumentFn: func(_ context.Context, tenantID, docID string) (*contracts.DocumentResponse, error) {
			return &contracts.DocumentResponse{DocID: docID, Filename: "a.pdf", Status: "INDEXED"}, nil
		},
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodGet, "/api/v1/documents/doc-1", "")

	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}
	if svc.LastGetDocID != "doc-1" {
		t.Fatalf("expected doc id to be forwarded, got %q", svc.LastGetDocID)
	}
}

func TestGetDocument_NotFound(t *testing.T) {
	svc := &mocks.MockDocumentService{
		GetDocumentFn: func(context.Context, string, string) (*contracts.DocumentResponse, error) {
			return nil, service.ErrNotFound
		},
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodGet, "/api/v1/documents/missing", "")

	if resp.StatusCode != fiber.StatusNotFound {
		t.Fatalf("expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

func TestGetDocument_InvalidID(t *testing.T) {
	svc := &mocks.MockDocumentService{
		GetDocumentFn: func(context.Context, string, string) (*contracts.DocumentResponse, error) {
			return nil, fmt.Errorf("%w: invalid document id", service.ErrInvalidRequest)
		},
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodGet, "/api/v1/documents/not-a-uuid", "")

	if resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected 400, got %d (%s)", resp.StatusCode, body)
	}
}

func TestDeleteDocument_Success(t *testing.T) {
	svc := &mocks.MockDocumentService{
		DeleteDocumentFn: func(context.Context, string, string) error { return nil },
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodDelete, "/api/v1/documents/doc-1", "")

	if resp.StatusCode != fiber.StatusNoContent {
		t.Fatalf("expected 204, got %d (%s)", resp.StatusCode, body)
	}
	if len(body) != 0 {
		t.Fatalf("expected an empty body, got %q", body)
	}
	if svc.DeleteCalls != 1 || svc.LastDeleteDocID != "doc-1" {
		t.Fatalf("expected delete to be called with doc-1")
	}
}

func TestDeleteDocument_NotFound(t *testing.T) {
	svc := &mocks.MockDocumentService{
		DeleteDocumentFn: func(context.Context, string, string) error {
			return service.ErrNotFound
		},
	}
	app := newTestApp(svc)

	resp, body := perform(t, app, http.MethodDelete, "/api/v1/documents/missing", "")

	if resp.StatusCode != fiber.StatusNotFound {
		t.Fatalf("expected 404, got %d (%s)", resp.StatusCode, body)
	}
}
