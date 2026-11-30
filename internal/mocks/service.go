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
	CreateDocumentFn func(ctx context.Context, req contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error)
	ListDocumentsFn  func(ctx context.Context, namespace, status string) (*contracts.ListDocumentsResponse, error)
	GetDocumentFn    func(ctx context.Context, docID string) (*contracts.DocumentResponse, error)
	DeleteDocumentFn func(ctx context.Context, docID string) error

	CreateCalls int
	ListCalls   int
	GetCalls    int
	DeleteCalls int

	LastCreateReq   contracts.CreateDocumentRequest
	LastNamespace   string
	LastStatus      string
	LastGetDocID    string
	LastDeleteDocID string
}

func (m *MockDocumentService) CreateDocument(ctx context.Context, req contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error) {
	m.CreateCalls++
	m.LastCreateReq = req
	if m.CreateDocumentFn != nil {
		return m.CreateDocumentFn(ctx, req)
	}
	return nil, ErrNotImplemented
}

func (m *MockDocumentService) ListDocuments(ctx context.Context, namespace, status string) (*contracts.ListDocumentsResponse, error) {
	m.ListCalls++
	m.LastNamespace = namespace
	m.LastStatus = status
	if m.ListDocumentsFn != nil {
		return m.ListDocumentsFn(ctx, namespace, status)
	}
	return nil, ErrNotImplemented
}

func (m *MockDocumentService) GetDocument(ctx context.Context, docID string) (*contracts.DocumentResponse, error) {
	m.GetCalls++
	m.LastGetDocID = docID
	if m.GetDocumentFn != nil {
		return m.GetDocumentFn(ctx, docID)
	}
	return nil, ErrNotImplemented
}

func (m *MockDocumentService) DeleteDocument(ctx context.Context, docID string) error {
	m.DeleteCalls++
	m.LastDeleteDocID = docID
	if m.DeleteDocumentFn != nil {
		return m.DeleteDocumentFn(ctx, docID)
	}
	return ErrNotImplemented
}
