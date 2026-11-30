package mocks

import (
	"context"

	contracts "github.com/vviveksharma/shardrelay/internal/models"
)

// MockUploader is a configurable service.Presigner used in service tests.
type MockUploader struct {
	PresignUploadFn func(ctx context.Context, filename, docID string) (*contracts.PresignedUploadInfo, error)
	DeleteObjectFn  func(ctx context.Context, key string) error

	PresignCalls int
	DeleteCalls  int

	LastFilename string
	LastDocID    string
	LastKey      string
}

func (m *MockUploader) PresignUpload(ctx context.Context, filename, docID string) (*contracts.PresignedUploadInfo, error) {
	m.PresignCalls++
	m.LastFilename = filename
	m.LastDocID = docID
	if m.PresignUploadFn != nil {
		return m.PresignUploadFn(ctx, filename, docID)
	}
	return nil, ErrNotImplemented
}

func (m *MockUploader) DeleteObject(ctx context.Context, key string) error {
	m.DeleteCalls++
	m.LastKey = key
	if m.DeleteObjectFn != nil {
		return m.DeleteObjectFn(ctx, key)
	}
	return nil
}
