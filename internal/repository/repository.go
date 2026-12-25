package repository

import (
	"context"
	"errors"
	"fmt"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/debug"

	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"gorm.io/gorm"
)

// ErrNotFound is returned when a document does not exist.
var ErrNotFound = errors.New("document not found")

// IRepository is the persistence contract for documents. Every read and write
// is scoped to a tenant so one tenant can never observe another's documents.
type IRepository interface {
	Create(ctx context.Context, doc *dbmodels.Document) error
	GetByID(ctx context.Context, tenantID, docID string) (*dbmodels.Document, error)
	List(ctx context.Context, filter contracts.DocumentFilter) ([]dbmodels.Document, error)
	Delete(ctx context.Context, tenantID, docID string) error
	GetByDocID(ctx context.Context, docID string) (*dbmodels.Document, error)
	SaveIndexedDocument(ctx context.Context, docID string, chunks []dbmodels.DocumentChunk) error
	MarkNeedsReview(ctx context.Context, docID string, reason string) error
	SearchSimilarChunks(ctx context.Context, tenantID string, queryVector string, docID string, topK int, minSimilarity float64) ([]dbmodels.RetrievedChunk, error)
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

func (r *Repository) GetByID(ctx context.Context, tenantID, docID string) (*dbmodels.Document, error) {
	var doc dbmodels.Document
	err := r.db.WithContext(ctx).Where("doc_id = ? AND tenant_id = ?", docID, tenantID).First(&doc).Error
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
	query := r.db.WithContext(ctx).Model(&dbmodels.Document{}).Where("tenant_id = ?", filter.TenantID)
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

func (r *Repository) Delete(ctx context.Context, tenantID, docID string) error {
	result := r.db.WithContext(ctx).Where("doc_id = ? AND tenant_id = ?", docID, tenantID).Delete(&dbmodels.Document{})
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

// GetByDocID loads a document by validated doc_id (worker-side lookup).
func (r *Repository) GetByDocID(ctx context.Context, docID string) (*dbmodels.Document, error) {
	if _, err := uuid.Parse(docID); err != nil {
		return nil, fmt.Errorf("%w: invalid doc_id %q", contracts.ErrInvalidDocID, docID)
	}
	var doc dbmodels.Document
	err := r.db.WithContext(ctx).Where("doc_id = ?", docID).First(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		r.log.Warn("repository: document not found", "doc_id", docID)
		return nil, ErrNotFound
	}
	if err != nil {
		r.log.Error("repository: get document by doc_id failed", "doc_id", docID, "error", err)
		return nil, err
	}
	return &doc, nil
}

// MarkNeedsReview quarantines a document: stale chunks are removed and the
// document status becomes needs_review with the reason recorded.
func (repo *Repository) MarkNeedsReview(ctx context.Context, docID string, reason string) error {
	if _, err := uuid.Parse(docID); err != nil {
		return fmt.Errorf("%w: invalid doc_id %q", contracts.ErrInvalidDocID, docID)
	}
	err := repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("doc_id = ?", docID).Delete(&dbmodels.DocumentChunk{}).Error; err != nil {
			return err
		}
		result := tx.Model(&dbmodels.Document{}).
			Where("doc_id = ?", docID).
			Updates(map[string]any{
				"status":        constants.StatusNeedsReview,
				"chunk_count":   0,
				"error_message": reason,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			repo.log.Warn("repository: document to quarantine is missing", "doc_id", docID)
		}
		return nil
	})
	if err != nil {
		repo.log.Error("repository: mark needs_review failed", "doc_id", docID, "error", err)
		return err
	}
	repo.log.Warn("repository: document marked needs_review", "doc_id", docID, "reason", reason)
	return nil
}

func (repo *Repository) SaveIndexedDocument(ctx context.Context, docID string, chunks []dbmodels.DocumentChunk) error {
	if _, err := uuid.Parse(docID); err != nil {
		return fmt.Errorf("%w: invalid doc_id %q", contracts.ErrInvalidDocID, docID)
	}
	for i := range chunks {
		if chunks[i].DocID != docID {
			return fmt.Errorf("%w: chunk %d has doc_id %q, want %q", contracts.ErrInvalidDocID, i, chunks[i].DocID, docID)
		}
	}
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
				"status":        "INDEXED",
				"chunk_count":   len(chunks),
				"error_message": nil,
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

func (repo *Repository) SearchSimilarChunks(ctx context.Context, tenantID string, queryVector string, docID string, topK int, minSimilarity float64) ([]dbmodels.RetrievedChunk, error) {
	if topK <= 0 {
		topK = 5
	}

	var results []dbmodels.RetrievedChunk
	query := `
		SELECT
			dc.chunk_id,
			dc.doc_id,
			dc.chunk_index,
			dc.content,
			dc.metadata,
			1 - (dc.embedding <=> ?::vector) AS similarity
		FROM document_chunks dc
		JOIN documents d ON d.doc_id = dc.doc_id
		WHERE d.tenant_id = ?::uuid
		  AND (1 - (dc.embedding <=> ?::vector)) >= ?
	`
	// The tenant filter is mandatory; the two vector placeholders are the
	// similarity projection and the WHERE comparison.
	args := []any{queryVector, tenantID, queryVector, minSimilarity}

	// The doc filter is optional, so it is appended only when set: passing an
	// empty string to a uuid comparison raises SQLSTATE 22P02.
	if docID != "" {
		if _, err := uuid.Parse(docID); err != nil {
			return nil, fmt.Errorf("%w: invalid doc_id %q", contracts.ErrInvalidDocID, docID)
		}
		query += ` AND dc.doc_id = ?::uuid`
		args = append(args, docID)
	}

	query += ` ORDER BY dc.embedding <=> ?::vector ASC LIMIT ?`
	args = append(args, queryVector, topK)

	err := repo.db.WithContext(ctx).Raw(query, args...).Scan(&results).Error
	if err != nil {
		return results, err
	}

	// #region agent log
	var chunkRows int64
	countQ := `
		SELECT COUNT(*) FROM document_chunks dc
		JOIN documents d ON d.doc_id = dc.doc_id
		WHERE d.tenant_id = ?::uuid`
	countArgs := []any{tenantID}
	if docID != "" {
		countQ += ` AND dc.doc_id = ?::uuid`
		countArgs = append(countArgs, docID)
	}
	_ = repo.db.WithContext(ctx).Raw(countQ, countArgs...).Scan(&chunkRows)

	topSim := -1.0
	var topSimRow struct {
		Similarity float64 `gorm:"column:similarity"`
	}
	topQ := `
		SELECT 1 - (dc.embedding <=> ?::vector) AS similarity
		FROM document_chunks dc
		JOIN documents d ON d.doc_id = dc.doc_id
		WHERE d.tenant_id = ?::uuid`
	topArgs := []any{queryVector, tenantID}
	if docID != "" {
		topQ += ` AND dc.doc_id = ?::uuid`
		topArgs = append(topArgs, docID)
	}
	topQ += ` ORDER BY dc.embedding <=> ?::vector ASC LIMIT 1`
	topArgs = append(topArgs, queryVector)
	if scanErr := repo.db.WithContext(ctx).Raw(topQ, topArgs...).Scan(&topSimRow).Error; scanErr == nil {
		topSim = topSimRow.Similarity
	}
	debug.Log("B,C,D", "repository/repository.go:SearchSimilarChunks", "vector search finished", map[string]any{
		"tenant_id":         tenantID,
		"doc_id":            docID,
		"min_similarity":    minSimilarity,
		"results_above_thr": len(results),
		"chunk_rows_scoped": chunkRows,
		"top1_similarity":   topSim,
		"query_vec_len":     len(queryVector),
	})
	// #endregion

	return results, nil
}
