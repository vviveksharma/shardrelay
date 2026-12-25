package mocks

import (
	"context"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"

	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
)

// MockRepository is a configurable repository.IRepository used in service tests.
type MockRepository struct {
	CreateFn                func(ctx context.Context, doc *dbmodels.Document) error
	GetByIDFn               func(ctx context.Context, tenantID, docID string) (*dbmodels.Document, error)
	ListFn                  func(ctx context.Context, filter contracts.DocumentFilter) ([]dbmodels.Document, error)
	DeleteFn                func(ctx context.Context, tenantID, docID string) error
	GetByDocIDFn            func(ctx context.Context, docID string) (*dbmodels.Document, error)
	MarkNeedsReviewFn       func(ctx context.Context, docID string, reason string) error
	SaveIndexedDocumentFn   func(ctx context.Context, docID string, chunks []dbmodels.DocumentChunk) error
	SearchSimilarChunksfunc func(ctx context.Context, tenantID, queryVector string, docID string, topK int, minSimilarity float64) ([]dbmodels.RetrievedChunk, error)

	CreateCalls  int
	GetByIDCalls int
	ListCalls    int
	DeleteCalls  int

	LastCreated   *dbmodels.Document
	LastFilter    contracts.DocumentFilter
	LastDeletedID string
	LastTenantID  string
	SaveCalls int
	LastSavedDocID string
	LastSavedChunks []dbmodels.DocumentChunk
	LastNeedsReviewDocID string
	LastNeedsReviewReason string
}

func (m *MockRepository) Create(ctx context.Context, doc *dbmodels.Document) error {
	m.CreateCalls++
	m.LastCreated = doc
	if m.CreateFn != nil {
		return m.CreateFn(ctx, doc)
	}
	return nil
}

func (m *MockRepository) GetByID(ctx context.Context, tenantID, docID string) (*dbmodels.Document, error) {
	m.GetByIDCalls++
	m.LastTenantID = tenantID
	if m.GetByIDFn != nil {
		return m.GetByIDFn(ctx, tenantID, docID)
	}
	return nil, repository.ErrNotFound
}

func (m *MockRepository) List(ctx context.Context, filter contracts.DocumentFilter) ([]dbmodels.Document, error) {
	m.ListCalls++
	m.LastFilter = filter
	if m.ListFn != nil {
		return m.ListFn(ctx, filter)
	}
	return []dbmodels.Document{}, nil
}

func (m *MockRepository) Delete(ctx context.Context, tenantID, docID string) error {
	m.DeleteCalls++
	m.LastDeletedID = docID
	m.LastTenantID = tenantID
	if m.DeleteFn != nil {
		return m.DeleteFn(ctx, tenantID, docID)
	}
	return nil
}

func (m *MockRepository) GetByDocID(ctx context.Context, docID string) (*dbmodels.Document, error) {
	if m.GetByDocIDFn != nil {
		return m.GetByDocIDFn(ctx, docID)
	}
	return nil, repository.ErrNotFound
}

func (m *MockRepository) MarkNeedsReview(ctx context.Context, docID string, reason string) error {
	m.LastNeedsReviewDocID = docID
	m.LastNeedsReviewReason = reason
	if m.MarkNeedsReviewFn != nil {
		return m.MarkNeedsReviewFn(ctx, docID, reason)
	}
	return nil
}

func (m *MockRepository) SaveIndexedDocument(ctx context.Context, docID string, chunks []dbmodels.DocumentChunk) error {
	m.SaveCalls++
	m.LastSavedDocID = docID
	m.LastSavedChunks = chunks
	if m.SaveIndexedDocumentFn != nil {
		return m.SaveIndexedDocumentFn(ctx, docID, chunks)
	}
	return nil
}

func (m *MockRepository) SearchSimilarChunks(ctx context.Context, tenantID, queryVector string, docID string, topK int, minSimilarity float64) ([]dbmodels.RetrievedChunk, error) {
	m.LastTenantID = tenantID
	if m.SearchSimilarChunksfunc != nil {
		return m.SearchSimilarChunksfunc(ctx, tenantID, queryVector, docID, topK, minSimilarity)
	}
	return nil, nil
}
