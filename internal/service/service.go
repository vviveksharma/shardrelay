package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"strings"

	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
)

var (
	// ErrInvalidRequest means the caller sent unusable input.
	ErrInvalidRequest = errors.New("invalid request")
	// ErrNotFound means the document does not exist.
	ErrNotFound = repository.ErrNotFound
)

// IDocument is the business-logic contract for documents. Every method is
// scoped to the tenant id resolved from the request's API key.
type IDocument interface {
	CreateDocument(ctx context.Context, tenantID string, req contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error)
	ListDocuments(ctx context.Context, tenantID, namespace, status string) (*contracts.ListDocumentsResponse, error)
	GetDocument(ctx context.Context, tenantID, docID string) (*contracts.DocumentResponse, error)
	DeleteDocument(ctx context.Context, tenantID, docID string) error
	ReingestDocument(ctx context.Context, tenantID, docID string) (*contracts.ReingestResponse, error)
}

// Reindexer replaces stored chunks for one document; *workers.RAGWorker implements it.
type Reindexer interface {
	ReingestDocument(ctx context.Context, docID string) error
}

// Presigner is the mockable subset of the AWS client used by the service.
type Presigner interface {
	PresignUpload(ctx context.Context, filename string, docId string) (*contracts.PresignedUploadInfo, error)
	DeleteObject(ctx context.Context, key string) error
}

// DocumentService implements IDocument on top of the repository.
type DocumentService struct {
	repo      repository.IRepository
	uploader  Presigner
	reindexer Reindexer
	log       *logger.Logger
}

// SetReindexer wires the worker used by ReingestDocument after construction.
func (s *DocumentService) SetReindexer(r Reindexer) {
	s.reindexer = r
}

// NewDocumentService injects the repository and the S3 uploader (*aws.Clients in production).
func NewDocumentService(repo repository.IRepository, uploader Presigner, log *logger.Logger) *DocumentService {
	return &DocumentService{repo: repo, uploader: uploader, log: logger.OrNop(log)}
}

func (s *DocumentService) CreateDocument(ctx context.Context, tenantID string, req contracts.CreateDocumentRequest) (*contracts.CreateDocumentResponse, error) {
	if strings.TrimSpace(tenantID) == "" {
		s.log.Warn("service: create document rejected", "reason", "missing tenant id")
		return nil, fmt.Errorf("%w: tenant id is required", ErrInvalidRequest)
	}
	if strings.TrimSpace(req.Filename) == "" || strings.TrimSpace(req.ContentType) == "" {
		s.log.Warn("service: create document rejected", "reason", "missing filename or content_type", "filename", req.Filename)
		return nil, fmt.Errorf("%w: filename and content_type are required", ErrInvalidRequest)
	}

	namespace := req.Namespace
	if strings.TrimSpace(namespace) == "" {
		namespace = constants.DefaultNamespace
	}

	docID := uuid.NewString()
	s.log.Debug("service: creating document", "doc_id", docID, "filename", req.Filename, "namespace", namespace)
	doc := &dbmodels.Document{
		DocID:      docID,
		TenantID:   tenantID,
		S3Key:      fmt.Sprintf("uploads/%s/%s", docID, req.Filename),
		Filename:   req.Filename,
		Namespace:  namespace,
		Status:     constants.StatusPending,
		ChunkCount: 0,
	}

	if err := s.repo.Create(ctx, doc); err != nil {
		s.log.Error("service: persist pending document failed", "doc_id", docID, "error", err)
		return nil, fmt.Errorf("create document: %w", err)
	}

	upload, err := s.uploader.PresignUpload(ctx, req.Filename, docID)
	if err != nil {
		s.log.Error("service: generate presigned url failed", "doc_id", docID, "filename", req.Filename, "error", err)
		return nil, fmt.Errorf("error while generating the presignedURL: %w", err)
	}

	resp := &contracts.CreateDocumentResponse{
		DocID:     doc.DocID,
		Filename:  doc.Filename,
		Namespace: doc.Namespace,
		Status:    doc.Status,
		Upload: contracts.PresignedUploadInfo{
			Method:           upload.Method,
			URL:              upload.URL,
			Headers:          upload.Headers,
			ExpiresInSeconds: 900,
		},
	}

	s.log.Info("service: document created", "doc_id", docID, "filename", doc.Filename, "namespace", doc.Namespace, "s3_key", doc.S3Key)
	return resp, nil
}

func (s *DocumentService) ListDocuments(ctx context.Context, tenantID, namespace, status string) (*contracts.ListDocumentsResponse, error) {
	docs, err := s.repo.List(ctx, contracts.DocumentFilter{
		TenantID:  tenantID,
		Namespace: namespace,
		Status:    status,
	})
	if err != nil {
		s.log.Error("service: list documents failed", "namespace", namespace, "status", status, "error", err)
		return nil, fmt.Errorf("list documents: %w", err)
	}
	s.log.Debug("service: listed documents", "namespace", namespace, "status", status, "count", len(docs))

	items := make([]contracts.DocumentResponse, 0, len(docs))
	for i := range docs {
		items = append(items, toDocumentResponse(&docs[i]))
	}

	return &contracts.ListDocumentsResponse{
		Documents: items,
		Total:     len(items),
	}, nil
}

func (s *DocumentService) GetDocument(ctx context.Context, tenantID, docID string) (*contracts.DocumentResponse, error) {
	if _, err := uuid.Parse(docID); err != nil {
		s.log.Warn("service: get document rejected", "doc_id", docID, "reason", "invalid document id")
		return nil, fmt.Errorf("%w: invalid document id", ErrInvalidRequest)
	}

	doc, err := s.repo.GetByID(ctx, tenantID, docID)
	if err != nil {
		s.log.Error("service: get document failed", "tenant_id", tenantID, "doc_id", docID, "error", err)
		return nil, err
	}

	resp := toDocumentResponse(doc)
	return &resp, nil
}

func (s *DocumentService) DeleteDocument(ctx context.Context, tenantID, docID string) error {
	if _, err := uuid.Parse(docID); err != nil {
		s.log.Warn("service: delete document rejected", "doc_id", docID, "reason", "invalid document id")
		return fmt.Errorf("%w: invalid document id", ErrInvalidRequest)
	}

	doc, err := s.repo.GetByID(ctx, tenantID, docID)
	if err != nil {
		s.log.Error("service: load document for delete failed", "tenant_id", tenantID, "doc_id", docID, "error", err)
		return err
	}

	s.log.Debug("service: deleting document", "doc_id", docID, "s3_key", doc.S3Key)
	err = s.uploader.DeleteObject(ctx, doc.S3Key)
	if err != nil {
		s.log.Error("service: delete s3 object failed", "doc_id", docID, "s3_key", doc.S3Key, "error", err)
		return err
	}
	if err := s.repo.Delete(ctx, tenantID, docID); err != nil {
		s.log.Error("service: delete document row failed", "tenant_id", tenantID, "doc_id", docID, "error", err)
		return err
	}
	s.log.Info("service: document deleted", "doc_id", docID)
	return nil
}

// ReingestDocument verifies the document belongs to the tenant, then asks the
// worker to replace all chunks for doc_id.
func (s *DocumentService) ReingestDocument(ctx context.Context, tenantID, docID string) (*contracts.ReingestResponse, error) {
	if _, err := uuid.Parse(docID); err != nil {
		s.log.Warn("service: reingest document rejected", "doc_id", docID, "reason", "invalid document id")
		return nil, fmt.Errorf("%w: invalid document id", ErrInvalidRequest)
	}
	if s.reindexer == nil {
		return nil, errors.New("reingest is not configured")
	}
	if _, err := s.repo.GetByID(ctx, tenantID, docID); err != nil {
		return nil, err
	}
	if err := s.reindexer.ReingestDocument(ctx, docID); err != nil {
		s.log.Error("service: reingest document failed", "tenant_id", tenantID, "doc_id", docID, "error", err)
		return nil, fmt.Errorf("reingest document: %w", err)
	}
	s.log.Info("service: document reingested", "doc_id", docID)
	return &contracts.ReingestResponse{DocID: docID, Status: constants.StatusIndexed}, nil
}

func toDocumentResponse(doc *dbmodels.Document) contracts.DocumentResponse {
	return contracts.DocumentResponse{
		DocID:        doc.DocID,
		Filename:     doc.Filename,
		Namespace:    doc.Namespace,
		S3Key:        doc.S3Key,
		Status:       doc.Status,
		ChunkCount:   doc.ChunkCount,
		ErrorMessage: doc.ErrorMessage,
		CreatedAt:    doc.CreatedAt,
		UpdatedAt:    doc.UpdatedAt,
	}
}
