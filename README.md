# shardrelay

**Multi-tenant RAG API:** presigned PDF upload → async chunk + embed → tenant-scoped vector search → grounded answers with citations (JSON or SSE).

[![Go](https://img.shields.io/badge/go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![Fiber](https://img.shields.io/badge/http-Fiber%20v3-000000?style=flat-square)](https://gofiber.io/)
[![pgvector](https://img.shields.io/badge/store-Postgres%20%2B%20pgvector-336791?style=flat-square&logo=postgresql&logoColor=white)](db/migrations/000001_init_schema.up.sql)
[![Ollama](https://img.shields.io/badge/models-Ollama-white?style=flat-square)](https://ollama.com/)

**Quick Start** · [**Architecture**](#architecture) · [**API**](#api-reference) · [**Configuration**](#configuration) · [**Deploy**](#deployment) · [**Docs**](#further-reading)

---

## Why this exists

- **Upload path that scales:** clients `PUT` bytes straight to S3; the API only mints presigned URLs and metadata rows.
- **Async indexing:** S3 → SNS → SQS workers extract text, chunk, embed, and atomically replace chunks per document.
- **Tenant isolation:** `X-API-Key` resolves `tenant_id`; vector search always joins `documents` so chunks never leak across tenants.
- **Corpus or single-doc chat:** omit `doc_id` to search **all indexed PDFs** for the tenant; pass `doc_id` to narrow to one file.
- **Optional fast/main routing:** when `CHAT_MODEL_FAST` is set, short high-confidence lookups can use a smaller model after retrieval.

---

## Quick start

**Prerequisites:** Docker, [Ollama](https://ollama.com/) on the host, models pulled:

```bash
ollama pull nomic-embed-text
ollama pull llama3.1:8b
ollama pull qwen2.5:3b-instruct   # optional; used when CHAT_MODEL_FAST is enabled in compose
```

**1. Start the stack**

```bash
docker compose up -d --build
```

**2. Check readiness** (DB, LocalStack S3, host Ollama)

```bash
curl -s http://localhost:8080/readyz | jq
```

**3. Create a tenant, API key, upload, ask** (see [end-to-end curls](#end-to-end-example) below)

Expected: `readyz` → `"status":"ok"` with all checks passing; after upload + worker, document `status` becomes `INDEXED`.

---

## Architecture

```mermaid
flowchart TB
  client[Client]
  api[shardrelay_api_Fiber_8080]
  s3[S3_raw_docs]
  sns[SNS_doc_events]
  sqs[SQS_rag_queue]
  worker[RAG_workers_x5]
  pdf[pdf_extractor]
  pg[(Postgres_pgvector)]
  ollama[Ollama_host]

  client -->|POST_documents_presign| api
  client -->|PUT_PDF| s3
  s3 -->|ObjectCreated| sns
  sns --> sqs
  sqs --> worker
  worker --> s3
  worker --> pdf
  worker --> ollama
  worker --> pg
  client -->|POST_chat_X_API_Key| api
  api --> ollama
  api --> pg
```

| Stage | What happens |
|--------|----------------|
| **Ingest** | `POST /documents` → `PENDING` row + presigned PUT; S3 event fans out to `rag-queue`. |
| **Worker** | Download PDF → extract (`PDF_EXTRACTOR_URL` and/or local fallbacks) → ~900-rune chunks / 150 overlap → `nomic-embed-text` → tx: delete old chunks, insert new, `INDEXED`. |
| **Query** | Embed question → HNSW cosine search (`similarity >= 0.45`) → prompt with `[Source N]` blocks → Ollama chat → answer + citations. |

Module: `github.com/vviveksharma/shardrelay` · OpenAPI: [`docs/openapi.yaml`](docs/openapi.yaml)

<details>
<summary><strong>Repository map</strong></summary>

| Area | Path |
|------|------|
| HTTP entry | `cmd/server/main.go` |
| Documents / chat | `internal/handlers/handlers.go` |
| Tenants / JWT | `internal/handlers/tenant-handler.go` |
| Vector search | `internal/repository/repository.go` |
| SQS workers | `internal/workers/workers.go`, `extract.go` |
| Ollama embed + chat | `internal/ollama/ollama.go` |
| Schema | `db/migrations/000001_init_schema.up.sql` |
| Local stack | `docker-compose.yml`, `init-aws.sh` |
| Kubernetes (Minikube) | [`deploy/k8s/`](deploy/k8s/README.md) |

</details>

---

## API reference

Base: `http://localhost:8080/api/v1` · Health: `GET /healthz`, `GET /readyz` (root, no `/api/v1`)

| Method | Path | Auth | Purpose |
|--------|------|------|---------|
| `POST` | `/tenants` | — | Register tenant |
| `POST` | `/tenants/login` | — | JWT session |
| `POST` | `/tenants/api-key` | Bearer | Issue / replace API key |
| `POST` | `/tenants/api-key/rotate` | body credentials | Rotate key without JWT |
| `POST` | `/tenants/logout` | Bearer | Revoke session |
| `GET` | `/tenants` | Bearer + admin | List tenants (`ADMIN_USER_NAMES`) |
| `POST` | `/documents` | `X-API-Key` | Create doc + presigned upload |
| `GET` | `/documents` | `X-API-Key` | List (`?namespace=`, `?status=`) |
| `GET` | `/documents/{id}` | `X-API-Key` | Poll indexing status |
| `DELETE` | `/documents/{id}` | `X-API-Key` | Delete doc, chunks, S3 object |
| `POST` | `/documents/{id}/reingest` | `X-API-Key` | Re-chunk and re-embed |
| `POST` | `/chat` | `X-API-Key` | Blocking answer |
| `POST` | `/chat/stream` | `X-API-Key` | SSE: citations → tokens → done |
| `GET` | `/metrics/rag` | — | Aggregated RAG telemetry (JSON) |

<details>
<summary><strong>Chat request body</strong></summary>

```json
{
  "question": "What are the five tests of the GIA?",
  "doc_id": "optional-uuid-single-document-filter",
  "top_k": 5,
  "question_type": "optional factual|multi_hop|summarization|..."
}
```

- **`doc_id`:** optional. **Omit** to search every indexed document for your tenant.
- **`top_k`:** default `3`, max `15` (clamped server-side).
- Tenant id comes only from `X-API-Key`, never the JSON body.

</details>

<details>
<summary><strong>Auth model (short)</strong></summary>

1. Passwords and API keys stored as **bcrypt**; `api_key_lookup` is SHA-256 for indexed lookup then bcrypt verify.
2. JWT sessions in `tenant_sessions`; logout sets `revoked_at`.
3. Document and chat routes require **`X-API-Key`**.
4. `POST /tenants`, `/login`, `/api-key/rotate` share a per-IP rate limit (10/min).

</details>

---

## End-to-end example

```bash
# Tenant + API key
curl -s -X POST http://localhost:8080/api/v1/tenants \
  -H 'Content-Type: application/json' \
  -d '{"user_name":"alice","password":"change-me"}'

TOKEN=$(curl -s -X POST http://localhost:8080/api/v1/tenants/login \
  -H 'Content-Type: application/json' \
  -d '{"user_name":"alice","password":"change-me"}' | jq -r '.token')

API_KEY=$(curl -s -X POST http://localhost:8080/api/v1/tenants/api-key \
  -H "Authorization: Bearer $TOKEN" | jq -r '.new_key')

# Document + upload
RESP=$(curl -s -X POST http://localhost:8080/api/v1/documents \
  -H 'Content-Type: application/json' -H "X-API-Key: $API_KEY" \
  -d '{"filename":"paper.pdf","content_type":"application/pdf"}')
DOC_ID=$(echo "$RESP" | jq -r '.doc_id')
UPLOAD_URL=$(echo "$RESP" | jq -r '.upload.url')

curl -f -X PUT "$UPLOAD_URL" -H 'Content-Type: application/pdf' --data-binary @./paper.pdf

# Wait for INDEXED
curl -s -H "X-API-Key: $API_KEY" "http://localhost:8080/api/v1/documents/$DOC_ID" | jq '{status,chunk_count}'

# Ask across entire tenant corpus (no doc_id)
curl -s -X POST http://localhost:8080/api/v1/chat \
  -H 'Content-Type: application/json' -H "X-API-Key: $API_KEY" \
  -d '{"question":"Summarize the main idea.","top_k":5}' | jq

# Stream
curl -N -X POST http://localhost:8080/api/v1/chat/stream \
  -H 'Content-Type: application/json' -H "X-API-Key: $API_KEY" \
  -d '{"question":"Summarize the main idea.","top_k":5}'
```

---

## Configuration

Defaults from [`internal/constants/constants.go`](internal/constants/constants.go) and [`docker-compose.yml`](docker-compose.yml). Override via `.env` or compose `environment`.

| Variable | Required | Default (code / compose) | Description |
|----------|----------|---------------------------|-------------|
| `PORT` | no | `8080` | HTTP listen port |
| `LOG_LEVEL` | no | `info` | Log verbosity |
| `DATABASE_URL` | yes* | compose DSN | Postgres connection string |
| `OLLAMA_BASE_URL` | no | `http://localhost:11434` | Ollama API (compose: `host.docker.internal:11434`) |
| `CHAT_MODEL` | no | `llama3.1:8b` | Main generation model |
| `CHAT_MODEL_FAST` | no | `qwen2.5:3b-instruct`† | Fast tier; empty env disables routing |
| `EMBED_MODEL` | no | `nomic-embed-text:latest` | 768-d embeddings |
| `NUM_PREDICT` | no | `240` | Token budget (main model) |
| `NUM_PREDICT_FAST` | no | `90` | Token budget (fast model) |
| `OLLAMA_KEEP_ALIVE` | no | `30m` | Keep models loaded in Ollama |
| `MAX_CONCURRENT` | no | `1` | Ollama client semaphore width |
| `PDF_EXTRACTOR_URL` | no | compose service | HTTP extract endpoint |
| `AWS_ENDPOINT_URL` | yes* | LocalStack | Internal S3/SNS/SQS |
| `AWS_PUBLIC_ENDPOINT_URL` | yes* | `http://localhost:4566` | Host in presigned URLs |
| `S3_BUCKET`, `RAG_QUEUE_NAME`, `AUDIT_QUEUE_NAME` | yes* | see compose | AWS resource names |
| `JWT_SECRET` | no | dev fallback | HS256 tenant JWTs |
| `ADMIN_USER_NAMES` | no | — | Comma-separated admins for `GET /tenants` |

\*Set by Docker Compose for local dev.  
†Routing runs only when `CHAT_MODEL_FAST` is non-empty and differs from `CHAT_MODEL`. After retrieval, routing uses question cues, length, and similarity spread (see `chooseModel` in `internal/ollama/ollama.go`).

<details>
<summary><strong>Model routing (when enabled)</strong></summary>

Fast model when **all** hold: no heavy `question_type`, no synthesis cues, single `?`, ≤16 words, strong top similarity, and not multi-chunk / multi-doc synthesis. Otherwise **main** model. Log line: `ollama: model routed` with `reason`.

</details>

---

## Development

```bash
go test ./...
go build -o server ./cmd/server
```

Request limits: 1 MiB JSON bodies, SSE write timeout 5 min, chat stream deadline 120 s — see `internal/constants`.

**Database:** single migration [`000001_init_schema`](db/migrations/000001_init_schema.up.sql) (tenants, sessions, documents, chunks, HNSW, `rag_audit_logs`).

---

## Deployment

| Target | Guide |
|--------|--------|
| Docker Compose | `docker compose up -d --build` (this repo root) |
| Minikube | [`deploy/k8s/README.md`](deploy/k8s/README.md) — Postgres, LocalStack, API, pdf-extractor, Prometheus; Ollama on host |

On Minikube with the Docker driver, prefer `kubectl port-forward svc/shardrelay-api 8080:8080 -n shardrelay` or the URL from `minikube service shardrelay-api -n shardrelay --url` (tunnel must stay open).

---

## Observability

- Chat: structured log `ollama: chat timings` (prefill, gen, `done_reason`, model).
- RAG aggregates: `GET /metrics/rag?window=24h` (optional `question_type`, `status`).
- Deeper tuning notes: [`improvements.md`](improvements.md).

---

## Known limitations

Fixed rune windows can split mid-sentence; similarity threshold `0.45` is not tuned on an eval set; routing is heuristic; in-memory rate limits. Full list and mitigations: [`improvements.md`](improvements.md).

---

## Further reading

| Doc | Contents |
|-----|----------|
| [`docs/openapi.yaml`](docs/openapi.yaml) | Full API schema |
| [`improvements.md`](improvements.md) | Performance, retrieval, and ops notes |
| [`deploy/README.md`](deploy/README.md) | Deploy entrypoints |

<!-- TODO: add demo GIF or screenshot of chat + citations UI -->