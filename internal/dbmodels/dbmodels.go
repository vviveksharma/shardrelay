// Package dbmodels holds the GORM models; API contracts live in internal/models.
package dbmodels

import (
	"time"

	"gorm.io/datatypes"
)

// Document maps to the documents table.
type Document struct {
	DocID        string    `gorm:"column:doc_id;primaryKey"`
	S3Key        string    `gorm:"column:s3_key"`
	Filename     string    `gorm:"column:filename"`
	Checksum     string    `gorm:"column:checksum"`
	Namespace    string    `gorm:"column:namespace"`
	Status       string    `gorm:"column:status"`
	ChunkCount   int       `gorm:"column:chunk_count"`
	ErrorMessage *string   `gorm:"column:error_message"`
	CreatedAt    time.Time `gorm:"column:created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at"`
}

func (Document) TableName() string { return "documents" }

// DocumentChunk maps to the document_chunks table.
type DocumentChunk struct {
	ChunkID    string         `gorm:"column:chunk_id;type:uuid;primaryKey"`
	DocID      string         `gorm:"column:doc_id;type:uuid;not null;index"`
	ChunkIndex int            `gorm:"column:chunk_index;not null"`
	Content    string         `gorm:"column:content;type:text;not null"`
	Embedding  string         `gorm:"column:embedding;type:vector(768)"`
	Metadata   datatypes.JSON `gorm:"column:metadata;type:jsonb"`
}

func (DocumentChunk) TableName() string {
	return "document_chunks"
}

// RetrievedChunk is a read-only row returned by the similarity search query.
type RetrievedChunk struct {
	ChunkID    string         `gorm:"column:chunk_id"`
	DocID      string         `gorm:"column:doc_id"`
	ChunkIndex int            `gorm:"column:chunk_index"`
	Content    string         `gorm:"column:content"`
	Metadata   datatypes.JSON `gorm:"column:metadata"`
	Similarity float64        `gorm:"column:similarity"`
}
