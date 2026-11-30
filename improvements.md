# Improvements: model speed & efficiency

Everything we changed or investigated to make answers faster and cheaper to
generate, with the measurements behind each claim. Measurements are from this
machine (10 cores, CPU inference via Ollama, `qwen2.5:3b-instruct` +
`nomic-embed-text`, 13 chunks indexed).

## 0. Where the time actually goes

| Stage | Measured cost | Share of a warm request |
|---|---|---|
| Embed the question | 10–22 ms | ~1% |
| pgvector HNSW search | ~1–5 ms | <1% |
| **Prompt prefill (749 tokens, 3 chunks)** | **1176 ms cold / 39 ms cached** | **~40% cold, ~1% warm** |
| Model load | 828 ms cold / 1 ms warm | 28% cold only |
| **Generation** | 21 tokens/sec (72 tokens ≈ 3.5 s) | ~50–95% |

Two conclusions drive everything below:

1. **Retrieval is already free.** Caching it saves tens of milliseconds. Any
   "make retrieval faster" work is not where the win is.
2. **A request costs prefill + generation.** Prefill scales with the number of
   context tokens you send; generation scales with the number of tokens you ask
   for. Those are the only two levers on the critical path.

Observed end to end: blocking `/chat` 5.53 s cold / 2.95 s warm; streaming first
token at 2.08 s with `done` at 6.07 s.

---

## 1. Implemented

### 1.1 Token streaming (SSE) — perceived latency
`POST /api/v1/chat/stream` emits `citations` → repeated `token` → `done`.
Retrieval completes before the first event, so sources render while the model is
still generating. Measured: entire blocking answer arrived after **4.9 s of
silence**; streaming delivered its first token at **2.08 s** with the same final
text. Nothing got faster — the wait stopped being empty.

`AnswerQuestion` and `AnswerQuestionStream` share `prepareAnswer`, so
embed → search → prompt cannot drift between the two paths.

### 1.2 Keep the model resident (`OLLAMA_KEEP_ALIVE`, default `30m`)
Ollama unloads an idle model after 5 minutes; the next request then pays
**828 ms of load plus a cold prefill**. `keep_alive` is now sent on every chat
request and configurable without a rebuild. Measured effect on two identical
requests back to back:

```
call 1: load_ms=828  prefill_ms=1176  total_ms=5473
call 2: load_ms=1    prefill_ms=39    total_ms=2918
```

### 1.3 KV-cache visibility and reuse
A KV cache is Ollama's, not ours: it reuses the computed attention state of the
*identical prompt prefix* it served last. Nothing to implement — but it was
invisible, so a cache hit looked like a mystery speedup. Every chat now logs:

```
msg="ollama: chat timings" prefix_cached=true prefill_tokens=749 prefill_ms=39
  prefill_tokens_per_sec=19251 gen_tokens=59 gen_ms=2869 tokens_per_sec=21
  load_ms=1 done_reason=stop elapsed_ms=2919
```

`prefix_cached` is derived from prompt-evaluation throughput: a cold prefill on
this host runs ~480–640 tokens/sec, a cache hit ~16,000–19,000, so 2,000 is the
threshold. Warm prefill dropped **1176 ms → 39 ms** (30×) on an unchanged prompt.

Practical rule: the cache only hits when the prefix is byte-identical, so it
helps repeated questions and follow-ups on the same document. Varying retrieved
chunks reorder the prompt and miss. That is why the next item matters.

### 1.4 Stable prompt layout
The system prompt (static) comes first and the question (volatile) last, so any
prefix reuse that is possible is preserved. Do not add timestamps, request ids or
user names to the system prompt — one changed character invalidates the cache for
everything after it.

### 1.5 Chunk size and overlap (900 / 150)
~230 tokens per chunk at this setting: 3 chunks + system + question landed at
**749 prompt tokens**, comfortably inside `num_ctx: 4096`, and each chunk is
large enough to carry a complete argument. The 150-rune overlap keeps a sentence
that straddles a boundary visible to retrieval.

### 1.6 Model choice
`qwen2.5:3b-instruct` is the right default here: instruction-tuned (follows the
"cite [Source N], do not invent" prompt), 3B parameters is what CPU inference at
21 tokens/sec can sustain, and it is fast enough that prefill, not the model,
dominates cold latency. (Also fixed the `qwen2.5:3b-instruct-instruct` typo in
the docs and pull commands.)

### 1.7 Thread count follows the hardware
`num_thread = runtime.NumCPU()`, and the container sees all 10 host cores
(`nproc` inside `rag-api` = 10). Leaving Ollama to guess undershoots on some
builds; pinning it removes one source of variance.

### 1.8 Batched embedding at index time
The worker embeds all chunks of a document in one `/api/embed` call with an input
array, and inserts them with `CreateInBatches(..., 100)`. One HTTP round trip and
one transaction per document instead of one per chunk.

### 1.9 HNSW instead of a sequential scan
`CREATE INDEX ... USING hnsw (embedding vector_cosine_ops)`, queried as
`ORDER BY embedding <=> $1 LIMIT k`. Keeps search flat as the corpus grows, and
is the reason retrieval is single-digit milliseconds today.

### 1.10 Model warm-up at boot
`main.go` sends a greeting prompt to Ollama at startup, which loads the model
before the first user question. Combined with `keep_alive`, the 828 ms load is
paid by the process, not by a user.

### 1.11 Truncation is now detectable
`done_reason == "length"` logs a warning that `num_predict` cut the answer off,
instead of silently returning a half sentence. Also reported per request:
`gen_tokens`, `gen_ms`, `tokens_per_sec` — the numbers to watch before changing
generation settings.

This immediately paid off: both routing test questions returned
`done_reason=length` with `gen_tokens=256`, i.e. real answers were being truncated
at the old `num_predict: 256`. Fixed in §1.13.

### 1.12 Model routing (`CHAT_MODEL_FAST`)
Generation, not prefill, is the bulk of a warm request, so the model is the
biggest lever left. A per-request router now sends **short, single-part, lookup
style** questions to `CHAT_MODEL_FAST` and everything else to `CHAT_MODEL`:

- fast model only if the question has 2–12 words, a single `?`, and none of the
  synthesis cues (`why`, `compare`, `explain`, `summarize`, `analyze`, `design`,
  `how does`, `trade-off`, `step by step`, …);
- anything longer, multi-part or reasoning-heavy stays on the main model — a
  wrong cheap answer costs more than the tokens it saves;
- empty or equal-to-`CHAT_MODEL` value disables routing, so the default
  behaviour is unchanged and one model stays in memory.

Verified live: `"What is the GIA?"` → `model=qwen3.5:4b`, `"Why are the five
tests of the GIA important and how do they compare to other assessments?"` →
`model=qwen2.5:3b-instruct`. (The 4B test model was simply the other model
already pulled on this host — it is not a recommendation for the fast tier.)

Caveats: enabling routing loads two models (RAM) and splits the KV cache across
them; the classifier is a keyword/size heuristic, not a learned router.

### 1.13 Generation budget: 768 main / 384 fast
`num_predict: 256` was hard-truncating real answers — every routing test returned
`done_reason=length` with `gen_tokens=256`. The budget is now per tier
(`NUM_PREDICT`, default 768; `NUM_PREDICT_FAST`, default 384) and is selected from
the routed model, so the fast tier cannot spend main-model token counts on a
lookup. Every request logs the budget it ran under.

Verified: a broad question ("Describe the GIA assessment and every test …") now
returns **521 generated tokens with `done_reason=stop`** and a complete closing
sentence, where the same class of question previously stopped at 256. The fast
tier was verified with routing enabled: `model=qwen3.5:4b num_predict=384`.

Cost: generation is linear in tokens (~20 tok/s on this host), so an answer that
fills 768 tokens takes ~38 s on CPU versus ~13 s at 256. That trade is only
acceptable because streaming shows the answer while it grows; without streaming
this change would feel like a regression.

The budget is also capped by the prompt: `num_predict = min(tier budget,
num_ctx - estimated prompt tokens)`. A large `top_k` therefore shrinks the answer
budget instead of silently truncating. Verified with `top_k=15`: 2,658 prompt
tokens, budget reduced from 768 to **461**, answer finished at 403 generated
tokens with `done_reason=stop` — prompt and answer together stayed inside 4,096.

---

## 2. Open items, ranked

### P0 — correctness of what the model sees

**2.1 Chunk boundaries are cut mid-word.** `chunkText` slices raw runes at
`start+chunkSize` with no regard for content, so a chunk can begin
"…d systems rely on" and the overlap duplicates half a word. Embeddings of such
chunks are slightly worse and citations point at text that starts mid-sentence.
Fix: walk backwards from the target offset to the nearest `"\n\n"`, then `". "`,
then a space (and never further back than ~half the chunk). Content-level change
→ requires re-indexing to take effect.

**2.2 The `0.45` similarity threshold is unvalidated.** At one point the best
score on a real question was **0.3984**, below the threshold, which made `/chat`
answer "I couldn't find relevant information" for a question the document did
cover. Re-checked later against the same query and index, the top chunks score
**0.7852 / 0.7646 / 0.7173**, so that observation no longer reproduces — the
effect was most likely the pre-re-index chunk set, not the threshold. Keep the
threshold in mind as a tuning knob rather than a bug, and pick its value from a
small evaluation set (does a genuinely unanswerable question score lower than an
answerable one?) instead of guesswork.

One real, documented gap remains: `nomic-embed-text` expects task prefixes
(`search_document: ` on chunks, `search_query: ` on questions) and neither is
applied today. Omitting them is not an error, but it compresses the similarity
range and costs retrieval precision. Adding them changes the stored vectors →
**re-index required**, so decide before the corpus gets large.

**2.3 Omitting `doc_id` crashes.** `SearchSimilarChunks` builds
`WHERE (? = '' OR doc_id = ?)`; with an empty string Postgres raises
`invalid input syntax for type uuid: "" (SQLSTATE 22P02)`. The contract says
`doc_id` is optional, so this breaks the documented default of searching all
documents. Fix: build the predicate conditionally (append `AND doc_id = ?::uuid`
only when set) and validate with `uuid.Parse` in the handler to return 400
instead of 500.

**2.4 Prompt-size estimate is byte-based.** `num_predict` is capped using
~3.5 bytes/token, which over-estimates English prompts (good: it never steals
generation room) but under-counts dense non-English text, where tokens per byte
is much higher. The logs already carry `prompt_eval_count`, so the estimate can
be calibrated from real traffic — or replaced by Ollama's own tokenizer if a
`/api/tokenize` round trip is acceptable.

### P1 — latency and resource use

**2.5 `top_k` vs `num_ctx`.** At ~230 tokens/chunk, `top_k: 15` needs ~3.5k
tokens of context plus system and question — right at the 4096 limit, and
anything beyond is silently dropped by Ollama. Either cap `top_k` at 8 for
`num_ctx: 4096`, or raise `num_ctx` to 8192 and accept the larger KV cache
(more RAM, slower prefill). Prefer the cap: more context usually adds noise, not
answer quality.

**2.6 `MAX_CONCURRENT` does nothing.** `Sem` is built in `New` and never
acquired, so every request hits Ollama concurrently. With one CPU model instance
the requests serialize inside Ollama anyway, and parallel slots evict each other's
cached prefix. Either acquire the semaphore around the Ollama call, or delete it
and set `OLLAMA_NUM_PARALLEL=1` with a queue in front.

**2.7 Prompt ordering for cache reuse.** Retrieved chunks are ordered by
similarity, so two questions that return the same set in a different order lose
the whole prefix. Sorting chunks deterministically (e.g. `doc_id, chunk_index`)
before building the prompt would raise the hit rate on document-scoped chat.
Trade-off: the most relevant chunk is no longer adjacent to the question, which
models weight slightly — measure before committing.

**2.8 Duplicate text from overlap.** Consecutive chunks shipped in one prompt
repeat their overlapping 150 runes. Deduplicating the overlap when formatting
context blocks would cut prompt tokens by roughly the overlap share at no quality
cost.

**2.9 Router quality.** The heuristic router (§1.12) is deliberately
conservative and easy to beat: replace the word-count/keyword test with an
embedding-similarity router (cluster past questions by which model answered them
well, then pick by nearest cluster) or learn the boundary from logged
`reason`/quality pairs. Also worth measuring: how many real questions actually
land on the fast model, and whether their answers pass review.

### P2 — worth doing after the above

**2.10 Answer cache (semantic, then exact).** Cache `question → {answer,
citations}` keyed on a normalized question hash first; add embedding-similarity
lookup above ~0.95 later. Cuts generation to zero for repeats. Must be
invalidated when a document is re-indexed or deleted. Do not confuse this with
KV caching: KV reuse saves prefill on an identical *prompt*, an answer cache saves
the whole model call.

**2.11 Query-embedding cache.** ~10–20 ms per request. Only worth it as a
side-effect of the answer cache (you need the embedding to look up the cache
anyway).

**2.12 Reranking.** Retrieve `top_k: 10–20` cheaply, rerank to the best 3 with a
cross-encoder or a small LLM call. Improves precision (which mostly offsets
2.2/2.5), but *adds* latency — only adopt with the retrieval stage measured
against an evaluation set.

**2.13 pgvector `ef_search`.** As the chunk count grows past tens of thousands,
default HNSW search can miss neighbours; tune `hnsw.ef_search` per query
(`SET LOCAL hnsw.ef_search = 100`) against recall. Irrelevant at 13 chunks, plan
for it before production volume.

**2.14 Per-stage latency logging.** Today only total `elapsed_ms` plus Ollama's
counters are logged. Timing `prepareAnswer` (embed vs search) separately would
make it obvious if retrieval ever stops being negligible.

---

## 3. What will not help (avoid)

- **KV caching for retrieval** — different subsystem. Ollama already caches; the
  cache only affects prefill of an identical prompt prefix.
- **Caching retrieval results** — 25 ms total. Any cache you add costs more
  than it saves.
- **More workers** — 5 SQS pollers already exceed `MAX_CONCURRENT`; they make
  ingestion throughput better and single-request latency worse (cache thrash).
- **Bigger `num_predict`** with no other change — makes each answer slower;
  raise it only when `done_reason=length` shows truncation.
- **More context (`top_k` ↑, `num_ctx` ↑)** — more prefill, more RAM, usually
  worse answers beyond ~5 chunks.

---

## 4. Verification recipes

Check whether the KV cache is hitting (look for `prefix_cached=true` and a
`prefill_ms` in the tens):

```bash
docker logs rag-api 2>&1 | grep "chat timings" | tail -5
```

Compare against a cold run (model unloaded first):

```bash
curl -s http://localhost:11434/api/chat -d '{"model":"qwen2.5:3b-instruct","keep_alive":0,"messages":[{"role":"user","content":"hi"}],"stream":false}' >/dev/null
```

Measure the real similarity ceiling of a question (this is how both the 0.3984
and 0.7852 figures above were obtained) — embed the question, then:

```sql
SELECT chunk_index, 1 - (embedding <=> '<vector>'::vector) AS similarity
FROM document_chunks ORDER BY similarity DESC LIMIT 5;
```

---

## 5. Data hygiene

`doc_id 92bfb22f-0846-4566-830b-7ecfb6beaeab` is named
`distributed-systems.pdf` but its 13 indexed chunks are a Thomas International
GIA report. Retrieval quality measurements above are valid — they were taken
against the chunks that are actually stored — but the file/row mismatch means at
least one upload bound its bytes to the wrong key. Worth confirming
`uploads/<doc_id>/<filename>` matches the payload the client sent before trusting
any answer about a specific filename.
