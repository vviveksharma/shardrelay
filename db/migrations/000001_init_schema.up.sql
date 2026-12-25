CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE tenant_tbl (
    id UUID PRIMARY KEY,
    user_name TEXT NOT NULL UNIQUE,
    password TEXT NOT NULL,
    api_key TEXT,
    api_key_lookup TEXT,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_tenant_tbl_api_key_lookup
    ON tenant_tbl (api_key_lookup)
    WHERE api_key_lookup IS NOT NULL;

CREATE TABLE tenant_sessions (
    session_id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenant_tbl(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tenant_sessions_tenant_id ON tenant_sessions (tenant_id);
CREATE INDEX IF NOT EXISTS idx_tenant_sessions_token_hash ON tenant_sessions (token_hash);

CREATE TABLE documents (
    doc_id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenant_tbl(id) ON DELETE CASCADE,
    s3_key TEXT NOT NULL UNIQUE,
    filename TEXT NOT NULL,
    checksum TEXT NOT NULL DEFAULT '',
    status VARCHAR(20) NOT NULL,
    chunk_count INT DEFAULT 0,
    namespace TEXT NOT NULL DEFAULT 'default',
    error_message TEXT,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_documents_tenant_id ON documents (tenant_id);

CREATE TABLE document_chunks (
    chunk_id UUID PRIMARY KEY,
    doc_id UUID REFERENCES documents(doc_id) ON DELETE CASCADE,
    chunk_index INT NOT NULL,
    content TEXT NOT NULL,
    embedding vector(768),
    metadata JSONB
);

CREATE INDEX ON document_chunks USING hnsw (embedding vector_cosine_ops);

CREATE TABLE rag_audit_logs (
    request_id TEXT PRIMARY KEY,
    question_type TEXT NOT NULL,
    model TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('ok', 'aborted', 'error')),
    retrieval_ms DOUBLE PRECISION,
    ollama_total_ms DOUBLE PRECISION,
    ollama_load_ms DOUBLE PRECISION,
    prompt_eval_ms DOUBLE PRECISION,
    eval_ms DOUBLE PRECISION,
    rag_total_ms DOUBLE PRECISION NOT NULL,
    prompt_tokens INTEGER NOT NULL DEFAULT 0,
    cached_prompt_tokens INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    total_tokens INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_rag_audit_logs_question_type_created_at
    ON rag_audit_logs (question_type, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_tenant_id ON tenant_tbl (id);