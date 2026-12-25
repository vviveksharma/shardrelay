// Package dbmodels holds the GORM models; API contracts live in internal/models.
package dbmodels

import (
	"time"

	"gorm.io/datatypes"
)

// Document maps to the documents table.
type Document struct {
	DocID        string    `gorm:"column:doc_id;primaryKey"`
	TenantID     string    `gorm:"column:tenant_id;not null;index"`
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

// Tenant maps to the tenant_tbl table; Password and ApiKey are bcrypt hashes.
// APIKeyLookup is the deterministic (sha256) form the middleware indexes on, so
// a request never has to bcrypt-compare against every tenant.
type Tenant struct {
	Id           string    `gorm:"column:id;primaryKey"`
	UserName     string    `gorm:"column:user_name;uniqueIndex;not null"`
	Password     string    `gorm:"column:password;not null"`
	ApiKey       string    `gorm:"column:api_key"`
	APIKeyLookup string    `gorm:"column:api_key_lookup;uniqueIndex"`
	CreatedAt    time.Time `gorm:"column:created_at;autoCreateTime"`
	UpdatedAt    time.Time `gorm:"column:updated_at;autoUpdateTime"`
}

func (Tenant) TableName() string {
	return "tenant_tbl"
}

// TenantSession maps to tenant_sessions and tracks every issued login token.
type TenantSession struct {
	SessionID string     `gorm:"column:session_id;primaryKey"`
	TenantID  string     `gorm:"column:tenant_id;not null;index"`
	TokenHash string     `gorm:"column:token_hash;not null;uniqueIndex"`
	ExpiresAt time.Time  `gorm:"column:expires_at;not null"`
	RevokedAt *time.Time `gorm:"column:revoked_at"`
	CreatedAt time.Time  `gorm:"column:created_at;autoCreateTime"`
}

func (TenantSession) TableName() string {
	return "tenant_sessions"
}

// RAGAuditLog maps to rag_audit_logs, written by the batched audit consumer
// and read by GET /metrics/rag.
type RAGAuditLog struct {
	RequestID          string    `gorm:"column:request_id;primaryKey"`
	QuestionType       string    `gorm:"column:question_type;not null"`
	Model              string    `gorm:"column:model;not null"`
	Status             string    `gorm:"column:status;not null"`
	RetrievalMS        *float64  `gorm:"column:retrieval_ms"`
	OllamaTotalMS      *float64  `gorm:"column:ollama_total_ms"`
	OllamaLoadMS       *float64  `gorm:"column:ollama_load_ms"`
	PromptEvalMS       *float64  `gorm:"column:prompt_eval_ms"`
	EvalMS             *float64  `gorm:"column:eval_ms"`
	RagTotalMS         float64   `gorm:"column:rag_total_ms;not null"`
	PromptTokens       int       `gorm:"column:prompt_tokens;not null;default:0"`
	CachedPromptTokens int       `gorm:"column:cached_prompt_tokens;not null;default:0"`
	CompletionTokens   int       `gorm:"column:completion_tokens;not null;default:0"`
	TotalTokens        int       `gorm:"column:total_tokens;not null;default:0"`
	CreatedAt          time.Time `gorm:"column:created_at"`
}

func (RAGAuditLog) TableName() string {
	return "rag_audit_logs"
}
