package repository

import (
	"context"
	"errors"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"

	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"gorm.io/gorm"
)

// ErrNotFound is returned when a document does not exist.
var ErrNotFound = errors.New("document not found")

// IRepository is the persistence contract for documents.
type IRepository interface {
	Create(ctx context.Context, doc *dbmodels.Document) error
	GetByID(ctx context.Context, docID string) (*dbmodels.Document, error)
	List(ctx context.Context, filter contracts.DocumentFilter) ([]dbmodels.Document, error)
	Delete(ctx context.Context, docID string) error
	SaveIndexedDocument(ctx context.Context, docID string, chunks []dbmodels.DocumentChunk) error
	SearchSimilarChunks(ctx context.Context, queryVector string, docID string, topK int, minSimilarity float64) ([]dbmodels.RetrievedChunk, error)
}

// Repository is the Postgres-backed implementation of IRepository.
type Repository struct {
	db  *gorm.DB
	log *logger.Logger
}

// NewRepository builds a Repository using the provided database handle (injected).
func NewRepository(db *gorm.DB, log *logger.Logger) *Repository {
	return &Repository{db: db, log: logger.OrNop(log)}
}

func (r *Repository) Create(ctx context.Context, doc *dbmodels.Document) error {
	r.log.Debug("repository: creating document", "doc_id", doc.DocID, "s3_key", doc.S3Key, "status", doc.Status)
	if err := r.db.WithContext(ctx).Create(doc).Error; err != nil {
		r.log.Error("repository: create document failed", "doc_id", doc.DocID, "error", err)
		return err
	}
	return nil
}

func (r *Repository) GetByID(ctx context.Context, docID string) (*dbmodels.Document, error) {
	var doc dbmodels.Document
	err := r.db.WithContext(ctx).Where("doc_id = ?", docID).First(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		r.log.Warn("repository: document not found", "doc_id", docID)
		return nil, ErrNotFound
	}
	if err != nil {
		r.log.Error("repository: get document failed", "doc_id", docID, "error", err)
		return nil, err
	}
	return &doc, nil
}

func (r *Repository) List(ctx context.Context, filter contracts.DocumentFilter) ([]dbmodels.Document, error) {
	query := r.db.WithContext(ctx).Model(&dbmodels.Document{})
	if filter.Namespace != "" {
		query = query.Where("namespace = ?", filter.Namespace)
	}
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}

	docs := make([]dbmodels.Document, 0)
	if err := query.Order("created_at DESC").Find(&docs).Error; err != nil {
		r.log.Error("repository: list documents failed", "namespace", filter.Namespace, "status", filter.Status, "error", err)
		return nil, err
	}
	r.log.Debug("repository: listed documents", "namespace", filter.Namespace, "status", filter.Status, "count", len(docs))
	return docs, nil
}

func (r *Repository) Delete(ctx context.Context, docID string) error {
	result := r.db.WithContext(ctx).Where("doc_id = ?", docID).Delete(&dbmodels.Document{})
	if result.Error != nil {
		r.log.Error("repository: delete document failed", "doc_id", docID, "error", result.Error)
		return result.Error
	}
	if result.RowsAffected == 0 {
		r.log.Warn("repository: delete document affected no rows", "doc_id", docID)
		return ErrNotFound
	}
	r.log.Info("repository: deleted document", "doc_id", docID, "rows_affected", result.RowsAffected)
	return nil
}

func (repo *Repository) SaveIndexedDocument(ctx context.Context, docID string, chunks []dbmodels.DocumentChunk) error {
	repo.log.Debug("repository: saving indexed document", "doc_id", docID, "chunk_count", len(chunks))
	err := repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("doc_id = ?", docID).Delete(&dbmodels.DocumentChunk{}).Error; err != nil {
			repo.log.Error("repository: delete existing chunks failed", "doc_id", docID, "error", err)
			return err
		}
		if err := tx.CreateInBatches(&chunks, 100).Error; err != nil {
			repo.log.Error("repository: insert chunks failed", "doc_id", docID, "chunk_count", len(chunks), "error", err)
			return err
		}
		result := tx.Model(&dbmodels.Document{}).
			Where("doc_id = ?", docID).
			Updates(map[string]any{
				"status":      "INDEXED",
				"chunk_count": len(chunks),
			})
		if result.Error != nil {
			repo.log.Error("repository: mark document indexed failed", "doc_id", docID, "error", result.Error)
			return result.Error
		}
		if result.RowsAffected == 0 {
			repo.log.Warn("repository: indexed document row missing", "doc_id", docID)
		}
		return nil
	})
	if err != nil {
		repo.log.Error("repository: save indexed document rolled back", "doc_id", docID, "chunk_count", len(chunks), "error", err)
		return err
	}
	repo.log.Info("repository: document indexed", "doc_id", docID, "chunk_count", len(chunks))
	return nil
}

func (repo *Repository) SearchSimilarChunks(ctx context.Context, queryVector string, docID string, topK int, minSimilarity float64) ([]dbmodels.RetrievedChunk, error) {
	if topK <= 0 {
		topK = 5
	}

	var results []dbmodels.RetrievedChunk
	query := `
		SELECT
			chunk_id,
			doc_id,
			chunk_index,
			content,
			metadata,
			1 - (embedding <=> ?::vector) AS similarity
		FROM document_chunks
		WHERE (1 - (embedding <=> ?::vector)) >= ?
	`
	args := []any{queryVector, minSimilarity}

	// The doc filter is optional, so it is appended only when set: passing an
	// empty string to a uuid comparison raises SQLSTATE 22P02.
	if docID != "" {
		query += ` AND doc_id = ?::uuid`
		args = append(args, docID)
	}

	query += ` ORDER BY embedding <=> ?::vector ASC LIMIT ?`
	args = append(args, queryVector, topK)

	err := repo.db.WithContext(ctx).Raw(query, args...).Scan(&results).Error

	return results, err
}
