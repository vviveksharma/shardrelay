CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE documents (
    doc_id UUID PRIMARY KEY,
    s3_key TEXT NOT NULL UNIQUE,
    filename TEXT NOT NULL,
    checksum TEXT NOT NULL,
    status VARCHAR(20) NOT NULL, -- PENDING, INDEXED, FAILED
    chunk_count INT DEFAULT 0,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE TABLE document_chunks (
    chunk_id UUID PRIMARY KEY,
    doc_id UUID REFERENCES documents(doc_id) ON DELETE CASCADE,
    chunk_index INT NOT NULL,
    content TEXT NOT NULL,
    embedding vector(768),
    metadata JSONB
);

CREATE INDEX ON document_chunks USING hnsw (embedding vector_cosine_ops);