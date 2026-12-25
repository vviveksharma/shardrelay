package mocks

import (
	"context"
	"errors"

	contracts "github.com/vviveksharma/shardrelay/internal/models"
)

// ErrNotImplemented is the default error returned by mocks whose behavior was not configured.
var ErrNotImplemented = errors.New("mock behavior not configured")

// MockDocumentService is a configurable service.IDocument used in handler tests.
type MockDocumentService struct {
	CreateDocumentFn func(ctx context.Context, tenantID string, req contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error)
	ListDocumentsFn  func(ctx context.Context, tenantID, namespace, status string) (*contracts.ListDocumentsResponse, error)
	GetDocumentFn    func(ctx context.Context, tenantID, docID string) (*contracts.DocumentResponse, error)
	DeleteDocumentFn   func(ctx context.Context, tenantID, docID string) error
	ReingestDocumentFn func(ctx context.Context, tenantID, docID string) (*contracts.ReingestResponse, error)

	CreateCalls int
	ListCalls   int
	GetCalls    int
	DeleteCalls int

	LastCreateReq   contracts.CreateDocumentRequest
	LastNamespace   string
	LastStatus      string
	LastGetDocID    string
	LastDeleteDocID string
	LastTenantID    string
}

func (m *MockDocumentService) CreateDocument(ctx context.Context, tenantID string, req contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error) {
	m.CreateCalls++
	m.LastCreateReq = req
	m.LastTenantID = tenantID
	if m.CreateDocumentFn != nil {
		return m.CreateDocumentFn(ctx, tenantID, req)
	}
	return nil, ErrNotImplemented
}

func (m *MockDocumentService) ListDocuments(ctx context.Context, tenantID, namespace, status string) (*contracts.ListDocumentsResponse, error) {
	m.ListCalls++
	m.LastNamespace = namespace
	m.LastStatus = status
	m.LastTenantID = tenantID
	if m.ListDocumentsFn != nil {
		return m.ListDocumentsFn(ctx, tenantID, namespace, status)
	}
	return nil, ErrNotImplemented
}

func (m *MockDocumentService) GetDocument(ctx context.Context, tenantID, docID string) (*contracts.DocumentResponse, error) {
	m.GetCalls++
	m.LastGetDocID = docID
	m.LastTenantID = tenantID
	if m.GetDocumentFn != nil {
		return m.GetDocumentFn(ctx, tenantID, docID)
	}
	return nil, ErrNotImplemented
}

func (m *MockDocumentService) DeleteDocument(ctx context.Context, tenantID, docID string) error {
	m.DeleteCalls++
	m.LastDeleteDocID = docID
	m.LastTenantID = tenantID
	if m.DeleteDocumentFn != nil {
		return m.DeleteDocumentFn(ctx, tenantID, docID)
	}
	return ErrNotImplemented
}

func (m *MockDocumentService) ReingestDocument(ctx context.Context, tenantID, docID string) (*contracts.ReingestResponse, error) {
	if m.ReingestDocumentFn != nil {
		return m.ReingestDocumentFn(ctx, tenantID, docID)
	}
	return nil, ErrNotImplemented
}
