package repository_test

import (
	"context"
	"errors"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	applogger "github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var documentColumns = []string{
	"doc_id", "tenant_id", "s3_key", "filename", "checksum", "namespace",
	"status", "chunk_count", "error_message", "created_at", "updated_at",
}

const testTenantID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

func newTestRepository(t *testing.T) (*repository.Repository, sqlmock.Sqlmock) {
	t.Helper()

	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sqlmock: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	gormDB, err := gorm.Open(postgres.New(postgres.Config{
		Conn:                 sqlDB,
		PreferSimpleProtocol: true,
	}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open gorm: %v", err)
	}

	return repository.NewRepository(gormDB, applogger.Nop()), mock
}

func TestCreate(t *testing.T) {
	repo, mock := newTestRepository(t)
	doc := &dbmodels.Document{
		DocID:     "11111111-1111-1111-1111-111111111111",
		TenantID:  testTenantID,
		S3Key:     "uploads/11111111-1111-1111-1111-111111111111/a.pdf",
		Filename:  "a.pdf",
		Namespace: "docs",
		Status:    "PENDING",
	}

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO "documents"`).
		WithArgs(doc.DocID, doc.TenantID, doc.S3Key, doc.Filename, "", doc.Namespace, doc.Status, 0, nil, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.Create(context.Background(), doc); err != nil {
		t.Fatalf("Create returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestGetByID(t *testing.T) {
	repo, mock := newTestRepository(t)
	docID := "11111111-1111-1111-1111-111111111111"
	now := time.Now().UTC().Truncate(time.Second)

	rows := sqlmock.NewRows(documentColumns).
		AddRow(docID, testTenantID, "uploads/"+docID+"/a.pdf", "a.pdf", "", "docs", "INDEXED", 3, nil, now, now)
	mock.ExpectQuery(`SELECT \* FROM "documents" WHERE doc_id = \$1 AND tenant_id = \$2`).
		WithArgs(docID, testTenantID, 1).
		WillReturnRows(rows)

	doc, err := repo.GetByID(context.Background(), testTenantID, docID)
	if err != nil {
		t.Fatalf("GetByID returned error: %v", err)
	}
	if doc.DocID != docID || doc.Status != "INDEXED" || doc.ChunkCount != 3 {
		t.Fatalf("unexpected document: %+v", doc)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestGetByID_NotFound(t *testing.T) {
	repo, mock := newTestRepository(t)
	docID := "22222222-2222-2222-2222-222222222222"

	mock.ExpectQuery(`SELECT \* FROM "documents" WHERE doc_id = \$1 AND tenant_id = \$2`).
		WithArgs(docID, testTenantID, 1).
		WillReturnRows(sqlmock.NewRows(documentColumns))

	_, err := repo.GetByID(context.Background(), testTenantID, docID)
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestList_WithFilters(t *testing.T) {
	repo, mock := newTestRepository(t)
	now := time.Now().UTC().Truncate(time.Second)

	rows := sqlmock.NewRows(documentColumns).
		AddRow("id-1", testTenantID, "uploads/id-1/a.pdf", "a.pdf", "", "docs", "INDEXED", 1, nil, now, now).
		AddRow("id-2", testTenantID, "uploads/id-2/b.md", "b.md", "", "docs", "INDEXED", 2, "boom", now, now)
	mock.ExpectQuery(`SELECT \* FROM "documents" WHERE tenant_id = \$1 AND namespace = \$2 AND status = \$3 ORDER BY created_at DESC`).
		WithArgs(testTenantID, "docs", "INDEXED").
		WillReturnRows(rows)

	docs, err := repo.List(context.Background(), contracts.DocumentFilter{TenantID: testTenantID, Namespace: "docs", Status: "INDEXED"})
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if len(docs) != 2 {
		t.Fatalf("expected 2 documents, got %d", len(docs))
	}
	if docs[1].ErrorMessage == nil || *docs[1].ErrorMessage != "boom" {
		t.Fatalf("expected error_message pointer to be populated, got %+v", docs[1].ErrorMessage)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestDelete(t *testing.T) {
	repo, mock := newTestRepository(t)
	docID := "11111111-1111-1111-1111-111111111111"

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "documents" WHERE doc_id = \$1 AND tenant_id = \$2`).
		WithArgs(docID, testTenantID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.Delete(context.Background(), testTenantID, docID); err != nil {
		t.Fatalf("Delete returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestDelete_NotFound(t *testing.T) {
	repo, mock := newTestRepository(t)
	docID := "33333333-3333-3333-3333-333333333333"

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "documents" WHERE doc_id = \$1 AND tenant_id = \$2`).
		WithArgs(docID, testTenantID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	err := repo.Delete(context.Background(), testTenantID, docID)
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
