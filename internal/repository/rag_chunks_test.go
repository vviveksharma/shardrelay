package repository_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"gorm.io/datatypes"
)

const reingestDocID = "44444444-4444-4444-4444-444444444444"

func TestSaveIndexedDocumentReplacesChunksForDocID(t *testing.T) {
	repo, mock := newTestRepository(t)
	chunks := []dbmodels.DocumentChunk{
		{
			ChunkID:    "55555555-5555-5555-5555-555555555555",
			DocID:      reingestDocID,
			ChunkIndex: 0,
			Content:    "new chunk text",
			Embedding:  "[0.1,0.2]",
			Metadata:   datatypes.JSON(`{"doc_id":"` + reingestDocID + `","extractor":"pdftotext"}`),
		},
	}

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "document_chunks" WHERE doc_id = \$1`).
		WithArgs(reingestDocID).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`INSERT INTO "document_chunks"`).
		WithArgs(chunks[0].ChunkID, reingestDocID, 0, "new chunk text", "[0.1,0.2]", chunks[0].Metadata).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`UPDATE "documents" SET`).
		WithArgs(1, nil, "INDEXED", sqlmock.AnyArg(), reingestDocID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.SaveIndexedDocument(context.Background(), reingestDocID, chunks); err != nil {
		t.Fatalf("SaveIndexedDocument error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestSaveIndexedDocumentRejectsMismatchedDocID(t *testing.T) {
	repo, _ := newTestRepository(t)
	chunks := []dbmodels.DocumentChunk{
		{ChunkID: "55555555-5555-5555-5555-555555555555", DocID: "66666666-6666-6666-6666-666666666666"},
	}
	err := repo.SaveIndexedDocument(context.Background(), reingestDocID, chunks)
	if err == nil {
		t.Fatalf("expected doc_id mismatch error")
	}
}

func TestMarkNeedsReviewDeletesChunksAndUpdatesStatus(t *testing.T) {
	repo, mock := newTestRepository(t)

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "document_chunks" WHERE doc_id = \$1`).
		WithArgs(reingestDocID).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`UPDATE "documents" SET`).
		WithArgs(0, "garbled text", "needs_review", sqlmock.AnyArg(), reingestDocID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.MarkNeedsReview(context.Background(), reingestDocID, "garbled text"); err != nil {
		t.Fatalf("MarkNeedsReview error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestSearchSimilarChunksDocIDFilter(t *testing.T) {
	repo, mock := newTestRepository(t)
	rows := sqlmock.NewRows([]string{"chunk_id", "doc_id", "chunk_index", "content", "metadata", "similarity"}).
		AddRow("55555555-5555-5555-5555-555555555555", reingestDocID, 0, "text", datatypes.JSON(`{}`), 0.9)

	mock.ExpectQuery(`AND dc\.doc_id = \$5::uuid`).
		WithArgs("[0.1]", testTenantID, "[0.1]", 0.45, reingestDocID, "[0.1]", 3).
		WillReturnRows(rows)
	// The count and top similarity debug queries also carry the doc filter.
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM document_chunks`).
		WithArgs(testTenantID, reingestDocID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT 1 - \(dc\.embedding <=> \?::vector\) AS similarity`).
		WithArgs("[0.1]", testTenantID, reingestDocID, "[0.1]").
		WillReturnRows(sqlmock.NewRows([]string{"similarity"}).AddRow(0.9))

	results, err := repo.SearchSimilarChunks(context.Background(), testTenantID, "[0.1]", reingestDocID, 3, 0.45)
	if err != nil {
		t.Fatalf("SearchSimilarChunks error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != reingestDocID {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestSearchSimilarChunksRejectsBadDocID(t *testing.T) {
	repo, _ := newTestRepository(t)
	_, err := repo.SearchSimilarChunks(context.Background(), testTenantID, "[0.1]", "bad", 3, 0.45)
	if err == nil {
		t.Fatalf("expected invalid doc_id error")
	}
}

var _ = repository.ErrNotFound
