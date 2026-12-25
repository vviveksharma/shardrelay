package service_test

import (
	"context"
	"errors"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"strings"
	"testing"

	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/mocks"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"github.com/vviveksharma/shardrelay/internal/service"
)

const testTenantID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

func TestCreateDocument_Success(t *testing.T) {
	repo := &mocks.MockRepository{}
	noUpload := &mocks.MockUploader{
		PresignUploadFn: func(context.Context, string, string) (*contracts.PresignedUploadInfo, error) {
			return &contracts.PresignedUploadInfo{}, nil
		},
	}
	svc := service.NewDocumentService(repo, noUpload, logger.Nop())

	resp, err := svc.CreateDocument(context.Background(), testTenantID, contracts.CreateDocumentRequest{
		Filename:    "distributed-systems.pdf",
		ContentType: "application/pdf",
	})
	if err != nil {
		t.Fatalf("CreateDocument returned error: %v", err)
	}

	if resp.Status != constants.StatusPending {
		t.Fatalf("expected status %s, got %s", constants.StatusPending, resp.Status)
	}
	if resp.Namespace != constants.DefaultNamespace {
		t.Fatalf("expected default namespace, got %q", resp.Namespace)
	}
	if resp.Upload.URL != "" {
		t.Fatalf("expected empty upload without an uploader, got %+v", resp.Upload)
	}
	if repo.CreateCalls != 1 || repo.LastCreated == nil {
		t.Fatalf("expected repository Create to be called once")
	}
	if repo.LastCreated.TenantID != testTenantID {
		t.Fatalf("expected tenant id to be stored, got %q", repo.LastCreated.TenantID)
	}
	wantKey := "uploads/" + resp.DocID + "/distributed-systems.pdf"
	if repo.LastCreated.S3Key != wantKey {
		t.Fatalf("expected s3 key %q, got %q", wantKey, repo.LastCreated.S3Key)
	}
}

func TestCreateDocument_WithUploader(t *testing.T) {
	repo := &mocks.MockRepository{}
	uploader := &mocks.MockUploader{
		PresignUploadFn: func(_ context.Context, filename, docID string) (*contracts.PresignedUploadInfo, error) {
			return &contracts.PresignedUploadInfo{
				Method:           "PUT",
				URL:              "http://localhost:4566/" + docID + "/" + filename,
				ExpiresInSeconds: 900,
			}, nil
		},
	}
	svc := service.NewDocumentService(repo, uploader, logger.Nop())

	resp, err := svc.CreateDocument(context.Background(), testTenantID, contracts.CreateDocumentRequest{
		Filename:    "a.md",
		ContentType: "text/markdown",
		Namespace:   "docs",
	})
	if err != nil {
		t.Fatalf("CreateDocument returned error: %v", err)
	}

	if resp.Upload.Method != "PUT" || resp.Upload.ExpiresInSeconds != 900 {
		t.Fatalf("unexpected upload info: %+v", resp.Upload)
	}
	if uploader.PresignCalls != 1 || uploader.LastFilename != "a.md" {
		t.Fatalf("expected presign to be called with the filename")
	}
	if uploader.LastDocID != resp.DocID {
		t.Fatalf("expected presign to receive the document id, got %q", uploader.LastDocID)
	}
	if resp.Namespace != "docs" {
		t.Fatalf("expected namespace docs, got %q", resp.Namespace)
	}
}

func TestCreateDocument_Validation(t *testing.T) {
	tests := []struct {
		name string
		req  contracts.CreateDocumentRequest
	}{
		{name: "missing filename", req: contracts.CreateDocumentRequest{ContentType: "application/pdf"}},
		{name: "missing content type", req: contracts.CreateDocumentRequest{Filename: "a.pdf"}},
		{name: "blank filename", req: contracts.CreateDocumentRequest{Filename: "   ", ContentType: "application/pdf"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &mocks.MockRepository{}
			svc := service.NewDocumentService(repo, nil, logger.Nop())

			_, err := svc.CreateDocument(context.Background(), testTenantID, tc.req)
			if !errors.Is(err, service.ErrInvalidRequest) {
				t.Fatalf("expected ErrInvalidRequest, got %v", err)
			}
			if repo.CreateCalls != 0 {
				t.Fatalf("repository should not be called on invalid input")
			}
		})
	}
}

func TestGetDocument_InvalidID(t *testing.T) {
	svc := service.NewDocumentService(&mocks.MockRepository{}, nil, logger.Nop())

	_, err := svc.GetDocument(context.Background(), testTenantID, "not-a-uuid")
	if !errors.Is(err, service.ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest, got %v", err)
	}
}

func TestGetDocument_NotFound(t *testing.T) {
	repo := &mocks.MockRepository{
		GetByIDFn: func(context.Context, string, string) (*dbmodels.Document, error) {
			return nil, repository.ErrNotFound
		},
	}
	svc := service.NewDocumentService(repo, nil, logger.Nop())

	_, err := svc.GetDocument(context.Background(), testTenantID, "11111111-1111-1111-1111-111111111111")
	if !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestGetDocument_Success(t *testing.T) {
	errorMessage := "chunking failed"
	doc := &dbmodels.Document{
		DocID:        "11111111-1111-1111-1111-111111111111",
		Filename:     "a.pdf",
		Namespace:    "docs",
		S3Key:        "uploads/a.pdf",
		Status:       constants.StatusFailed,
		ChunkCount:   2,
		ErrorMessage: &errorMessage,
	}
	repo := &mocks.MockRepository{
		GetByIDFn: func(context.Context, string, string) (*dbmodels.Document, error) {
			return doc, nil
		},
	}
	svc := service.NewDocumentService(repo, nil, logger.Nop())

	resp, err := svc.GetDocument(context.Background(), testTenantID, doc.DocID)
	if err != nil {
		t.Fatalf("GetDocument returned error: %v", err)
	}
	if resp.DocID != doc.DocID || resp.Status != doc.Status || resp.ChunkCount != 2 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.ErrorMessage == nil || *resp.ErrorMessage != errorMessage {
		t.Fatalf("expected error message to be carried over")
	}
}

func TestListDocuments(t *testing.T) {
	repo := &mocks.MockRepository{
		ListFn: func(_ context.Context, filter contracts.DocumentFilter) ([]dbmodels.Document, error) {
			return []dbmodels.Document{
				{DocID: "id-1", Filename: "a.pdf", Status: constants.StatusIndexed},
				{DocID: "id-2", Filename: "b.pdf", Status: constants.StatusIndexed},
			}, nil
		},
	}
	svc := service.NewDocumentService(repo, nil, logger.Nop())

	resp, err := svc.ListDocuments(context.Background(), testTenantID, "docs", constants.StatusIndexed)
	if err != nil {
		t.Fatalf("ListDocuments returned error: %v", err)
	}
	if resp.Total != 2 || len(resp.Documents) != 2 {
		t.Fatalf("expected 2 documents, got %+v", resp)
	}
	if repo.LastFilter.Namespace != "docs" || repo.LastFilter.Status != constants.StatusIndexed {
		t.Fatalf("filters were not passed to the repository: %+v", repo.LastFilter)
	}
	if repo.LastFilter.TenantID != testTenantID {
		t.Fatalf("expected tenant filter %q, got %q", testTenantID, repo.LastFilter.TenantID)
	}
}

func TestListDocuments_Empty(t *testing.T) {
	repo := &mocks.MockRepository{
		ListFn: func(context.Context, contracts.DocumentFilter) ([]dbmodels.Document, error) {
			return nil, nil
		},
	}
	svc := service.NewDocumentService(repo, nil, logger.Nop())

	resp, err := svc.ListDocuments(context.Background(), testTenantID, "", "")
	if err != nil {
		t.Fatalf("ListDocuments returned error: %v", err)
	}
	if resp.Documents == nil || resp.Total != 0 {
		t.Fatalf("expected an empty non-nil list, got %+v", resp)
	}
}

func TestDeleteDocument_Success(t *testing.T) {
	doc := &dbmodels.Document{
		DocID: "11111111-1111-1111-1111-111111111111",
		S3Key: "uploads/a.pdf",
	}
	repo := &mocks.MockRepository{
		GetByIDFn: func(context.Context, string, string) (*dbmodels.Document, error) {
			return doc, nil
		},
	}
	uploader := &mocks.MockUploader{}
	svc := service.NewDocumentService(repo, uploader, logger.Nop())

	if err := svc.DeleteDocument(context.Background(), testTenantID, doc.DocID); err != nil {
		t.Fatalf("DeleteDocument returned error: %v", err)
	}
	if uploader.DeleteCalls != 1 || uploader.LastKey != doc.S3Key {
		t.Fatalf("expected the S3 object to be deleted")
	}
	if repo.DeleteCalls != 1 || repo.LastDeletedID != doc.DocID {
		t.Fatalf("expected the repository row to be deleted")
	}
}

func TestDeleteDocument_InvalidID(t *testing.T) {
	svc := service.NewDocumentService(&mocks.MockRepository{}, nil, logger.Nop())

	err := svc.DeleteDocument(context.Background(), testTenantID, "123")
	if !errors.Is(err, service.ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest, got %v", err)
	}
}

func TestDeleteDocument_NotFound(t *testing.T) {
	repo := &mocks.MockRepository{
		GetByIDFn: func(context.Context, string, string) (*dbmodels.Document, error) {
			return nil, repository.ErrNotFound
		},
	}
	svc := service.NewDocumentService(repo, nil, logger.Nop())

	err := svc.DeleteDocument(context.Background(), testTenantID, "11111111-1111-1111-1111-111111111111")
	if !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestDeleteDocument_UploaderError(t *testing.T) {
	doc := &dbmodels.Document{
		DocID: "11111111-1111-1111-1111-111111111111",
		S3Key: "uploads/a.pdf",
	}
	repo := &mocks.MockRepository{
		GetByIDFn: func(context.Context, string, string) (*dbmodels.Document, error) {
			return doc, nil
		},
	}
	uploader := &mocks.MockUploader{
		DeleteObjectFn: func(context.Context, string) error { return errors.New("s3 down") },
	}
	svc := service.NewDocumentService(repo, uploader, logger.Nop())

	err := svc.DeleteDocument(context.Background(), testTenantID, doc.DocID)
	if err == nil || !strings.Contains(err.Error(), "s3 down") {
		t.Fatalf("expected the S3 error to be returned, got %v", err)
	}
	if repo.DeleteCalls != 0 {
		t.Fatalf("repository delete should not run when the S3 delete fails")
	}
}
