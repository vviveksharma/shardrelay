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
	GetByIDFn               func(ctx context.Context, docID string) (*dbmodels.Document, error)
	ListFn                  func(ctx context.Context, filter contracts.DocumentFilter) ([]dbmodels.Document, error)
	DeleteFn                func(ctx context.Context, docID string) error
	SaveIndexedDocumentfunc func(ctx context.Context, docID string, chunks []dbmodels.DocumentChunk) error
	SearchSimilarChunksfunc func(ctx context.Context, queryVector string, docID string, topK int, minSimilarity float64) ([]dbmodels.RetrievedChunk, error)

	CreateCalls  int
	GetByIDCalls int
	ListCalls    int
	DeleteCalls  int

	LastCreated   *dbmodels.Document
	LastFilter    contracts.DocumentFilter
	LastDeletedID string
}

func (m *MockRepository) Create(ctx context.Context, doc *dbmodels.Document) error {
	m.CreateCalls++
	m.LastCreated = doc
	if m.CreateFn != nil {
		return m.CreateFn(ctx, doc)
	}
	return nil
}

func (m *MockRepository) GetByID(ctx context.Context, docID string) (*dbmodels.Document, error) {
	m.GetByIDCalls++
	if m.GetByIDFn != nil {
		return m.GetByIDFn(ctx, docID)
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

func (m *MockRepository) Delete(ctx context.Context, docID string) error {
	m.DeleteCalls++
	m.LastDeletedID = docID
	if m.DeleteFn != nil {
		return m.DeleteFn(ctx, docID)
	}
	return nil
}

func (m *MockRepository) SaveIndexedDocument(ctx context.Context, docID string, chunks []dbmodels.DocumentChunk) error {
	return nil
}

func (m *MockRepository) SearchSimilarChunks(ctx context.Context, queryVector string, docID string, topK int, minSimilarity float64) ([]dbmodels.RetrievedChunk, error) {
	return nil, nil
}
