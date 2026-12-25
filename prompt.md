Upgrade model routing in `internal/ollama/ollama.go` so that routing between `fastModel` (`qwen2.5:3b-instruct`) and `chatModel` (`llama3.1:8b`) uses post-retrieval chunk similarity signals, `question_type`, and word/phrase boundary matching instead of pre-retrieval substring matching alone.

First, inspect `internal/ollama/ollama.go`, `internal/models` (`QueryRequest`, `Citation`, chunk structs), `internal/telemetry`, and existing tests before modifying files.

### 1. Run Routing After Retrieval (`prepareAnswer` -> `route`)

- In both `AnswerQuestion` and `AnswerQuestionStream`, run `prepareAnswer(ctx, req)` first (after trimming `req.Question` and `req.DocID`) so the retrieved chunks and similarity scores are available to the router.
- If `len(prepared.citations) == 0`, return `noContextAnswer` immediately without calling Ollama `/api/chat` (and record `"none"` or skipped status in telemetry as appropriate).
- Otherwise, pass a `routingInput` struct into `s.route(routingInput{...})` containing:
  - `question`: trimmed `req.Question`
  - `questionType`: normalized `req.QuestionType` (check `QueryRequest` or request context if `QuestionType` is stored there)
  - `chunks`: retrieved chunks / citations with their `Similarity` scores, `DocID`, and `ChunkIndex`

### 2. Multi-Signal Routing Rules (`chooseModel`)

Implement deterministic, explainable routing in `chooseModel(in routingInput) (model, reason string)` that returns `c.chatModel` (`llama3.1:8b`) or `c.fastModel` (`qwen2.5:3b-instruct`) with a clear `reason` string:

1. **Disabled routing:** If `c.fastModel == "" || c.fastModel == c.chatModel`, return `c.chatModel, "routing_disabled"`.
2. **Explicit `question_type` signal:**
   - If `questionType` is `multi_hop`, `comparison`, `summarization`, or `synthesis`, route to `c.chatModel` (`"question_type:" + questionType`).
   - If `questionType` is `factual` and the query passes the retrieval confidence check below without multi-part/synthesis structure, prefer `c.fastModel` (`"question_type:factual"`).
3. **Clean word/phrase boundary matching (no raw substring false positives):**
   - Replace partial substrings like `"analy"` or `"synth"` with exact token/phrase matching (e.g., tokenizing lowercase words and checking explicit single-word cues like `compare`, `contrast`, `difference`, `versus`, `vs`, `tradeoff`, `design`, `architect`, `implement`, `derive`, `prove`, `summarize`, `analyze`, `evaluate`, `critique`, `recommend` plus multi-word phrases like `trade-off`, `step by step`, `in detail`, `walk me through`).
   - Route to `c.chatModel` with `"cue:" + matchedCue` when matched.
4. **Question structure:**
   - Route to `c.chatModel` if `strings.Count(q, "?") > 1` (`"multi_part_question"`) or word count > `routingMaxWords` (e.g., `16`, `"long_question"`).
5. **Retrieval similarity & dispersion signals (using `citations` / retrieved chunks):**
   - Compute `topSim` (highest similarity score), `secondSim` (second-highest similarity score, `0` if only 1 chunk), `spread = topSim - secondSim`, and `distinctDocs` (count of unique `DocID`s among retrieved chunks).
   - **Low retrieval confidence:** If `topSim < 0.62`, route to `c.chatModel` (`"low_top_similarity"`) because the heavy model handles noisy/borderline context more reliably.
   - **Multi-chunk / cross-document synthesis:** If `len(citations) >= 2` and `secondSim >= 0.58` and (`spread < 0.06` || `distinctDocs > 1`), route to `c.chatModel` (`"multi_chunk_synthesis"`) because multiple passages are competing or spanning sources.
   - **Strong single-passage match:** Otherwise, route to `c.fastModel` (`"strong_single_chunk"`).

### 3. Telemetry, Logging & Generation Budgets

- Call `telemetry.RecordModel(ctx, model)` once the routed model is selected so `rag_audit_logs` and `GET /metrics/rag` accurately track `qwen2.5:3b-instruct` vs. `llama3.1:8b`.
- Log `model`, `route_reason`, `top_similarity`, `similarity_spread`, `chunk_count`, and `question_type` in structured debug/info logs.
- Keep `generationBudget` applying `numPredictFast` (e.g., `90`) when `model == c.fastModel` and `numPredict` (e.g., `240`) when `model == c.chatModel`.

### 4. Unit Tests

- Add table-driven unit tests in `internal/ollama/ollama_test.go` covering:
  1. Single high-similarity chunk (`topSim: 0.82`, `secondSim: 0.51`) + short factual question -> `fastModel` (`"strong_single_chunk"`).
  2. Two close high-similarity chunks (`topSim: 0.74`, `secondSim: 0.71`) -> `chatModel` (`"multi_chunk_synthesis"`).
  3. Borderline similarity (`topSim: 0.50`) even on a short question -> `chatModel` (`"low_top_similarity"`).
  4. Explicit `question_type: "multi_hop"` -> `chatModel` (`"question_type:multi_hop"`).
  5. Word-boundary cue check confirming `"synthetic"` does NOT falsely trigger `"synth"`, while `"compare"` or `"trade-off"` routes to `chatModel`.
