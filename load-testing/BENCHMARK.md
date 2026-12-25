# RAG load benchmark

## Run

```bash
export RAG_API_KEY='...'
export RAG_BASE_URL='http://127.0.0.1:8080'   # after kubectl port-forward

python load-testing.py run -f your.pdf --workers 1 --top-k 3
python load-testing.py plot
```

## Read server timings (Direct vs Multi-hop)

With `LOG_LEVEL=debug` or `info`, each chat request logs one line:

```text
msg="ollama: chat timings" model=... question_type=... route_reason=...
  prefill_ms=... gen_ms=... done_reason=... tokens_per_sec=...
```

Compare:

- **Direct** — expect fast model or low `prefill_ms` when `route_reason=strong_single_chunk`
- **Multi-hop** — usually `route_reason` synthesis cues / `multi_chunk_synthesis`; higher `prefill_ms` + `gen_ms`

API logs (K8s):

```bash
kubectl -n shardrelay logs -l app=shardrelay-api -f | grep 'ollama: chat timings'
```

## Config aligned with this repo

- Main chat model on CPU: `qwen2.5:3b-instruct` (see `deploy/k8s/app/shardrelay-config.yaml`, `docker-compose.yml`)
- Default benchmark `top_k`: 3
- Optional host tuning: `OLLAMA_NUM_THREAD` (physical cores), `OLLAMA_KEEP_ALIVE=30m`