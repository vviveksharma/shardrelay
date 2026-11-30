# shardrelay

A document-indexing and retrieval-augmented generation (RAG) service in Go.

Upload a PDF, get it chunked and embedded into Postgres/pgvector via an
S3 → SNS → SQS pipeline, then ask questions about it and get answers grounded in
the document text with per-chunk citations. Answers are available as a plain
JSON response or as a Server-Sent Events token stream.

- Go module: `github.com/vviveksharma/shardrelay`
- HTTP: Fiber v3, port `8080`
- Vector store: Postgres 16 + `pgvector` (HNSW, cosine)
- Models: Ollama — `qwen2.5:3b-instruct` (chat) and `nomic-embed-text` (768-dim embeddings)
- Queue/bus: LocalStack S3, SNS, SQS

---

## 1. Architecture

```
                    ┌─────────────┐
  client ──1. POST /documents──────►  rag-api  ── creates PENDING row
             ◄──presigned PUT URL───┘      │
        ──2. PUT bytes ─────────────────► S3 (raw-docs)
                                             │  ObjectCreated:*
                                             ▼
                                            SNS (doc-events-topic)
                                             │  fan-out (RawMessageDelivery)
                              ┌──────────────┴──────────────┐
                              ▼                             ▼
                         SQS rag-queue                SQS audit-log-queue
                              │  long poll (5 workers, 20s wait)
                              ▼
                    ┌──────────────────────┐
                    │ RAG worker           │
                    │ download PDF from S3 │
                    │ extract text         │
                    │ chunk 900 / 150      │
                    │ embed (nomic)        │
                    │ tx: replace chunks   │──► Postgres (documents, document_chunks)
                    │     status=INDEXED   │      HNSW index on embedding
                    └──────────────────────┘
                              │ delete message (only after commit)

  client ──3. POST /chat ──────► rag-api ── embed question ──► nomic-embed-text
                                     │      HNSW cosine search (pgvector)
                                     │      build prompt from top-K chunks
                                     └─────► Ollama /api/chat (qwen2.5:3b) ──► answer + citations
```

### Components

| Component | Path | Responsibility |
|---|---|---|
| HTTP entrypoint | `cmd/server/main.go` | env wiring, DI, Fiber routes, worker pool startup |
| Handlers | `internal/handlers/handlers.go` | document CRUD, `/chat`, SSE `/chat/stream` |
| Service | `internal/service/service.go` | validation, namespace defaulting, presigned upload flow |
| Repository | `internal/repository/repository.go` | GORM access, `SaveIndexedDocument` tx, vector search SQL |
| Workers | `internal/workers/workers.go` | SQS pollers, PDF text extraction, chunking, embedding |
| Ollama client | `internal/ollama/ollama.go` | embed, blocking + streaming chat, prompt assembly, timing telemetry |
| Contracts | `internal/models/models.go` | request/response DTOs, S3/SNS event shapes |
| DB models | `internal/dbmodels/dbmodels.go` | GORM table models |
| AWS wiring | `aws/aws.go` | S3/SNS/SQS clients, presign, delete |
| Migrations | `db/migrations/*.sql` | schema, pgvector extension, HNSW index |

---

## 2. Complete flow

### 2.1 Ingestion (asynchronous)

1. **Create the document.** `POST /api/v1/documents` with `filename` and
   `content_type`. The service generates a `doc_id` (UUID), writes a `PENDING`
   row with `s3_key = uploads/<doc_id>/<filename>`, and returns a presigned
   `PutObject` URL valid for 15 minutes.
2. **Upload directly to S3.** The client `PUT`s the bytes to `upload.url` with
   the returned headers. The API server never proxies the file.
3. **S3 event.** The bucket's `s3:ObjectCreated:*` notification publishes to the
   static SNS topic `doc-events-topic`.
4. **Fan-out.** SNS copies the event into `rag-queue` and `audit-log-queue`
   (subscribed with `RawMessageDelivery=true`, so the body is the raw S3 event;
   the worker still unwraps an SNS envelope if one is present).
5. **Worker.** One of 5 long-pollers receives the message with a 180 s visibility
   timeout and:
   - decodes the S3 key (`uploads/<doc_id>/<filename>`) into `doc_id` + filename;
   - downloads the object from S3;
   - extracts text with `ledongthuc/pdf`;
   - splits into ~900-rune chunks with 150-rune overlap;
   - embeds the chunk batch with `nomic-embed-text` (768 dims);
   - in **one transaction**: deletes existing chunks for `doc_id`, inserts the new
     ones, and sets `status = INDEXED`, `chunk_count = n`;
   - deletes the SQS message **only after** the transaction commits.
6. **Failure handling.** On any error the message is not deleted, so it is
   redelivered after the visibility timeout; after 3 receives it lands in
   `rag-dlq`. Ingestion is at-least-once, and the delete-then-insert transaction
   makes re-processing idempotent.

Poll `GET /api/v1/documents/{id}` until `status` is `INDEXED` before asking
questions; `chunk_count` tells you how much text made it in.

### 2.2 Query (blocking)

1. `POST /api/v1/chat` with `{question, doc_id?, top_k?}`.
2. The question is embedded with `nomic-embed-text` (~10–20 ms warm).
3. `document_chunks` is searched by cosine distance with the HNSW index; results
   are filtered to `similarity >= 0.45`, optionally restricted to `doc_id`, and
   limited to `top_k` (default 3, max 15).
4. Each hit becomes a `[Source N | filename | chunk i]` block; citations carry
   `doc_id`, `chunk_index`, `filename` and the rounded similarity.
5. The chat model answers from those blocks only, with a system prompt that
   requires inline `[Source N]` citations and forbids inventing facts. If no
   chunk clears the threshold, the fixed answer "I couldn't find relevant
   information in the uploaded documents to answer that." is returned with empty
   citations and the model is never called.
6. Response: `{answer, citations}`.

**Generation budget.** `num_predict` is `768` for the main model and `384` for
the fast tier (`NUM_PREDICT` / `NUM_PREDICT_FAST`), inside the fixed
`num_ctx: 4096` window. Each request's budget is capped by the space the prompt
leaves: prompt size is estimated from its byte length, and `num_predict` becomes
`min(tier budget, num_ctx - prompt)` — so a large `top_k` shrinks the budget
instead of silently truncating. The effective value is logged as
`num_predict=...`; `done_reason=length` means the answer still hit the cap.

**Model routing.** When `CHAT_MODEL_FAST` is set to a model other than
`CHAT_MODEL`, each question is routed: short (< 12 words), single-part questions
with no synthesis cues (`why`, `compare`, `explain`, `summarize`, `how does`, …)
go to the fast model; everything else stays on `CHAT_MODEL`. The decision is
logged (`ollama: model routed`) and the served model is visible in the timings
line. Leaving `CHAT_MODEL_FAST` empty disables routing entirely — identical
behaviour to a single-model setup. Both models are kept resident by
`OLLAMA_KEEP_ALIVE`, so enabling routing costs a second model in RAM.

### 2.3 Query (streaming)

`POST /api/v1/chat/stream` performs the identical retrieval step, then sends
Server-Sent Events:

```
event: citations
data: [{"doc_id":"...","chunk_index":4,"filename":"...","similarity":0.381}]

event: token
data: {"delta":"The five tests"}

event: token
data: {"delta":" of the GIA are ..."}

event: done
data: {"answer":"The five tests of the GIA are ...","citations":[...]}
```

- Citations are emitted before generation starts, so a UI can render sources
  immediately.
- Every token event is flushed; the final `done` event carries the same
  `{answer, citations}` body the blocking endpoint would have returned.
- Failures after the stream has started are reported as `event: error` with
  `{code, message}`; a client disconnect aborts generation so no CPU is spent on
  an answer nobody reads.
- A 120 s server-side deadline bounds one answer.

---

## 3. API contract

OpenAPI 3.0 specification: [`docs/openapi.yaml`](docs/openapi.yaml). Render it by
pasting the file into <https://editor.swagger.io>, or serve it locally:

```bash
docker run --rm -p 8081:8080 \
  -e URL=https://raw.githubusercontent.com/your-org/shardrelay/main/docs/openapi.yaml \
  swaggerapi/swagger-ui
```

Base URL: `http://localhost:8080/api/v1`

| Method | Path | Purpose | Success |
|---|---|---|---|
| `POST` | `/documents` | Create document + presigned upload URL | `201` `CreateDocumentResponse` |
| `GET` | `/documents` | List documents (`?namespace=`, `?status=`) | `200` `ListDocumentsResponse` |
| `GET` | `/documents/{id}` | Get one document (poll indexing status) | `200` `Document` |
| `DELETE` | `/documents/{id}` | Delete document, chunks and S3 object | `204` |
| `POST` | `/chat` | Ask a question, get the full answer | `200` `QueryResponse` |
| `POST` | `/chat/stream` | Ask a question, stream SSE tokens | `200` `text/event-stream` |

### Error format

Document routes return:

```json
{"error": {"code": "NOT_FOUND", "message": "document not found"}}
```

Codes: `INVALID_REQUEST` (400), `NOT_FOUND` (404), `INTERNAL_ERROR` (500).

Chat routes return a flat message instead, because Ollama/retrieval errors are
surfaced verbatim:

```json
{"error": "question is required"}
```

### Examples

**Create a document**

```bash
RESP=$(curl -s -X POST http://localhost:8080/api/v1/documents \
  -H 'Content-Type: application/json' \
  -d '{"filename":"distributed-systems.pdf","content_type":"application/pdf","namespace":"architecture-docs"}')

DOC_ID=$(echo "$RESP" | jq -r '.doc_id')
UPLOAD_URL=$(echo "$RESP" | jq -r '.upload.url')
```

```json
{
  "doc_id": "92bfb22f-0846-4566-830b-7ecfb6beaeab",
  "filename": "distributed-systems.pdf",
  "namespace": "architecture-docs",
  "status": "PENDING",
  "upload": {
    "method": "PUT",
    "url": "http://localhost:4566/raw-docs/uploads/...&X-Amz-Signature=...",
    "headers": {"Content-Type": ["application/pdf"]},
    "expires_in_seconds": 900
  }
}
```

**Upload the bytes** (no auth headers, no API involvement)

```bash
curl -i -f -X PUT "$UPLOAD_URL" \
  -H 'Content-Type: application/pdf' \
  --data-binary @./distributed-systems.pdf
```

**Poll until indexed**

```bash
curl -s "http://localhost:8080/api/v1/documents/$DOC_ID" | jq '{status, chunk_count, error_message}'
```

**Ask (blocking)**

```bash
curl -s -X POST http://localhost:8080/api/v1/chat \
  -H 'Content-Type: application/json' \
  -d '{"question":"What are the five tests of the GIA?","doc_id":"'"$DOC_ID"'","top_k":3}' | jq
```

```json
{
  "answer": "The five tests of the GIA are ... [Source 2] ...",
  "citations": [
    {"doc_id": "92bfb22f-...", "chunk_index": 4, "filename": "distributed-systems.pdf", "similarity": 0.381}
  ]
}
```

**Ask (streaming)**

```bash
curl -N -X POST http://localhost:8080/api/v1/chat/stream \
  -H 'Content-Type: application/json' \
  -d '{"question":"What are the five tests of the GIA?","doc_id":"'"$DOC_ID"'","top_k":3}'
```

Omit `doc_id` to search all documents. `top_k` above 15 is clamped to 15.

---

## 4. Running locally

Prerequisites: Docker, Ollama on the host with both models pulled.

```bash
ollama pull nomic-embed-text
ollama pull qwen2.5:3b-instruct
docker compose up -d --build
```

Compose brings up LocalStack (S3/SNS/SQS, provisioned by `init-aws.sh`),
Postgres+pgvector, the migrations job, and the API. The API talks to Ollama via
`host.docker.internal:11434`. First-time queue/topic/bucket creation by hand is
documented in [`cmds.md`](cmds.md).

### Configuration

| Env var | Default | Purpose |
|---|---|---|
| `PORT` | `8080` | HTTP listen port |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `DATABASE_URL` | — | Postgres DSN |
| `OLLAMA_BASE_URL` | `http://localhost:11434` | Ollama endpoint |
| `CHAT_MODEL` | `qwen2.5:3b-instruct` | Chat/generation model |
| `CHAT_MODEL_FAST` | — (routing disabled) | Smaller model for short lookup questions; must be pulled first |
| `NUM_PREDICT` | `768` | Generation budget (tokens) for `CHAT_MODEL` |
| `NUM_PREDICT_FAST` | `384` | Generation budget (tokens) for `CHAT_MODEL_FAST` |
| `EMBED_MODEL` | `nomic-embed-text` | Embedding model (768 dims) |
| `OLLAMA_KEEP_ALIVE` | `30m` | How long Ollama keeps the model (and its KV cache) resident |
| `MAX_CONCURRENT` | `2` | Semaphore width handed to the Ollama client |
| `AWS_ENDPOINT_URL` | — | LocalStack endpoint for S3/SNS/SQS |
| `AWS_PUBLIC_ENDPOINT_URL` | — | Host-reachable endpoint used inside presigned URLs |
| `S3_BUCKET`, `RAG_QUEUE_NAME`, `AUDIT_QUEUE_NAME` | — | Resource names |

### Database

`documents(doc_id, s3_key, filename, checksum, status, chunk_count, namespace, error_message, created_at, updated_at)`

`document_chunks(chunk_id, doc_id → documents ON DELETE CASCADE, chunk_index, content, embedding vector(768), metadata JSONB)`

`CREATE INDEX ... USING hnsw (embedding vector_cosine_ops)` — cosine distance,
queried as `1 - (embedding <=> query)`, ordered ascending by distance.

---

## 5. Observability

Every chat request logs one timing line taken from Ollama's own counters:

```
msg="ollama: chat timings" model=qwen2.5:3b-instruct prefix_cached=false
  prefill_tokens=749 prefill_ms=1176 prefill_tokens_per_sec=637
  gen_tokens=72 gen_ms=3462 tokens_per_sec=21 load_ms=828 total_ms=5473
  done_reason=stop elapsed_ms=5475
```

- `prefill_ms` is prompt-evaluation time — the dominant cost of time-to-first-token.
- `prefix_cached=true` means Ollama reused the KV cache for the prompt prefix
  (prefill runs at thousands of tokens/sec instead of hundreds).
- `done_reason=length` additionally logs a warning that `num_predict` truncated
  the answer.
- Streaming requests also log `handler: chat stream completed` with `elapsed_ms`.

Why and how to keep these numbers low is documented in
[`improvements.md`](improvements.md). Additional notes:
[`helpers/flow.md`](helpers/flow.md) (pipeline), [`helpers/response-faster.md`](helpers/response-faster.md)
(latency analysis), [`cmds.md`](cmds.md) (manual API/SQS/S3 commands).

---

## 6. Known limitations

- Chunk boundaries are cut at fixed rune offsets, so chunks can start mid-word.
  Widen the overlap or split on paragraph/sentence boundaries.
- The `0.45` similarity threshold has not been validated against an evaluation
  set, and `nomic-embed-text`'s `search_document:` / `search_query:` task prefixes
  are not applied, which costs retrieval precision.
- The prompt-token estimate behind the generation cap is byte-based (~3.5
  bytes/token), which is conservative for English but can under-count dense
  non-English text.
- Model routing is a word-count/keyword heuristic, not a learned classifier.
- Omitting `doc_id` is broken: the SQL `(? = '' OR doc_id = ?)` path fails on the
  empty string with `invalid input syntax for type uuid`.
- `MAX_CONCURRENT` is wired into a semaphore that is never acquired, so chat
  concurrency is unbounded.
- Pre-existing unit tests in `internal/service` panic on a nil `Presigner`
  (`&aws.Clients{}`); they do not exercise the code paths above.

The full list, with measured evidence and fixes, is in
[`improvements.md`](improvements.md).
