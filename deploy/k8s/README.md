# Minikube — shardrelay full stack

Run the same logical services as [`docker-compose.yml`](../../docker-compose.yml) on a local Kubernetes cluster: **Postgres (pgvector)**, **LocalStack**, **DB migrate Job**, **pdf-extractor**, **shardrelay API**, and **Prometheus**.

**Quick Start** · [**Architecture**](#architecture) · [**Access**](#access-the-api) · [**Config**](#configuration) · [**Troubleshooting**](#troubleshooting)

---

## Why use this instead of Compose?

- Exercise **Kubernetes** manifests, probes, Jobs, and NodePorts before a real cluster.
- Run **Prometheus** beside the API without extra Compose services.
- Keep **Ollama on the host** (GPU/RAM) while the app runs inside Minikube.

For the fastest loop, [`docker compose`](../../docker-compose.yml) is still the default — see [`../README.md`](../README.md).

---

## Prerequisites

| Requirement | Notes |
|-------------|--------|
| [Minikube](https://minikube.sigs.k8s.io/docs/start/) | `minikube start` (≈ **6 GB** RAM node is tight; **8 GB+** safer with LocalStack + Postgres) |
| Docker | Builds images used by `deploy.sh` |
| `kubectl` | Bundled with Minikube |
| Ollama on **host** | `ollama serve` on port **11434** |

Pull models on the host:

```bash
ollama pull nomic-embed-text
ollama pull llama3.1:8b
ollama pull qwen2.5:3b-instruct
```

The API uses `OLLAMA_BASE_URL=http://host.minikube.internal:11434` ([`app/shardrelay-config.yaml`](app/shardrelay-config.yaml)) — works on Minikube **Mac/Windows**; Linux may need a different host URL.

---

## Quick start (3 steps)

From the **repository root**:

**1. Run the deploy script**

```bash
chmod +x deploy/k8s/deploy.sh deploy/k8s/teardown.sh
./deploy/k8s/deploy.sh
```

**2. Port-forward the API** (recommended on **Docker driver**)

```bash
kubectl -n shardrelay port-forward svc/shardrelay-api 8080:8080
```

**3. Verify**

```bash
curl -s http://127.0.0.1:8080/healthz
curl -s http://127.0.0.1:8080/readyz | jq
```

`readyz` must show DB, S3 (LocalStack), and Ollama healthy. If Ollama fails, start it on the host and re-check.

**Expected script output (end):**

```text
Deploy complete.
  API:         http://<minikube-ip>:30080  (or: minikube service shardrelay-api -n shardrelay --url)
  ...
```

---

## Architecture

```mermaid
flowchart TB
  subgraph infra [infrastructure namespace shardrelay]
    pg[postgres_pgvector]
    ls[localstack_S3_SNS_SQS]
  end
  subgraph app [app workloads]
    mig[Job_db_migrate]
    pdf[pdf_extractor]
    api[shardrelay_api]
    prom[prometheus]
  end
  host[Ollama_host_11434]

  mig --> pg
  pdf --> api
  ls --> api
  pg --> api
  api --> host
  prom -.->|self_scrape| prom
```

### Layout

| Directory | Manifests |
|-----------|-----------|
| [`infrastructure/`](infrastructure/) | `namespace`, Postgres Secret + Deployment, LocalStack init ConfigMap + Deployment (NodePort **30466**) |
| [`app/`](app/) | ConfigMap + Secret, migrate **Job**, pdf-extractor, API (NodePort **30080**), Prometheus (**30090**) |
| [`deploy.sh`](deploy.sh) | Build → `minikube image load` → apply → wait → migrate → roll out |
| [`teardown.sh`](teardown.sh) | `kubectl delete namespace shardrelay` |

### Apply order (what `deploy.sh` does)

1. Infrastructure secrets + Postgres + LocalStack  
2. `shardrelay-config` + `shardrelay-secret`  
3. ConfigMap `db-migrations` from [`db/migrations`](../../db/migrations)  
4. Wait for Postgres + LocalStack ready  
5. Job `db-migrate` (golang-migrate)  
6. pdf-extractor → shardrelay-api → Prometheus  

---

## Access the API

| Method | When to use | Example |
|--------|-------------|---------|
| **Port-forward** | Docker driver on macOS (NodePort not on `127.0.0.1`) | `kubectl -n shardrelay port-forward svc/shardrelay-api 8080:8080` → `http://127.0.0.1:8080/api/v1/...` |
| **`minikube service`** | Quick tunnel; **keep terminal open** | `minikube service shardrelay-api -n shardrelay --url` → curl the printed URL (e.g. `http://127.0.0.1:49194`) |
| **NodePort** | Drivers that expose node IP ports | `http://$(minikube ip):30080/healthz` |

**Do not** assume `http://127.0.0.1:30080` works on the Docker driver — NodePort is on the Minikube node, not localhost.

### Other services

| Service | NodePort | Port-forward |
|---------|----------|--------------|
| LocalStack | `30466` | `kubectl -n shardrelay port-forward svc/localstack 4566:4566` |
| Prometheus UI | `30090` | `kubectl -n shardrelay port-forward svc/prometheus 9090:9090` |

Health (no auth): `GET /healthz`, `GET /readyz` · RAG metrics (JSON): `GET /metrics/rag`

<details>
<summary><strong>Example API call after port-forward</strong></summary>

Use an API key from tenant registration (see main [README](../../README.md#end-to-end-example)):

```bash
curl -s -X POST http://127.0.0.1:8080/api/v1/chat \
  -H 'Content-Type: application/json' \
  -H "X-API-Key: YOUR_KEY" \
  -d '{"question":"Hello","top_k":3}'
```

Omit `doc_id` to search all indexed documents for the tenant.

</details>

---

## Images

Built from the same Dockerfiles as Compose:

| Image | Service |
|-------|---------|
| `order-purchase-pipeline-app:latest` | `shardrelay-api` |
| `order-purchase-pipeline-pdf-extractor:latest` | `pdf-extractor` |

Override:

```bash
APP_IMAGE=myregistry/shardrelay:v1 PDF_IMAGE=myregistry/pdf:v1 ./deploy/k8s/deploy.sh
```

Manual load after `docker compose build app pdf-extractor`:

```bash
minikube image load order-purchase-pipeline-app:latest
minikube image load order-purchase-pipeline-pdf-extractor:latest
```

Set `imagePullPolicy: IfNotPresent` in manifests (already set) so Minikube uses loaded images.

---

## Configuration

### Non-secret env — [`app/shardrelay-config.yaml`](app/shardrelay-config.yaml)

| Key | Purpose |
|-----|---------|
| `AWS_ENDPOINT_URL` | In-cluster LocalStack: `http://localstack:4566` |
| `AWS_PUBLIC_ENDPOINT_URL` | Host-reachable URL inside **presigned S3 URLs** (default `http://127.0.0.1:30466`) |
| `PDF_EXTRACTOR_URL` | `http://pdf-extractor:8000/extract` |
| `OLLAMA_BASE_URL` | `http://host.minikube.internal:11434` |
| `CHAT_MODEL` / `CHAT_MODEL_FAST` | Align with models pulled on host |

### Secrets — examples in git, real files local only

| Committed template | Local file (gitignored) | Contents |
|--------------------|-------------------------|----------|
| [`infrastructure/postgres-secret.yaml.example`](infrastructure/postgres-secret.yaml.example) | `postgres-secret.yaml` | `raguser` / `ragpassword` / `ragdb` |
| [`app/shardrelay-secret.yaml.example`](app/shardrelay-secret.yaml.example) | `shardrelay-secret.yaml` | `DATABASE_URL`, `JWT_SECRET`, AWS test keys |
| [`infrastructure/localstack-secret.yaml`](infrastructure/localstack-secret.yaml) | — | Optional empty `LOCALSTACK_AUTH_TOKEN` |

[`deploy.sh`](deploy.sh) copies each `*.yaml.example` to its gitignored YAML on first run, then applies it.

`deploy.sh` overwrites the LocalStack secret from root [`.env`](../../.env) when `LOCALSTACK_AUTH_TOKEN` is set.

**Do not commit** `postgres-secret.yaml`, `shardrelay-secret.yaml`, or production credentials.

### Presigned uploads failing?

Browsers must reach LocalStack at the host in presigned URLs. Patch public endpoint to match how **you** access LocalStack:

```bash
kubectl -n shardrelay patch configmap shardrelay-config --type merge \
  -p '{"data":{"AWS_PUBLIC_ENDPOINT_URL":"http://'"$(minikube ip)"':30466"}}'
kubectl -n shardrelay rollout restart deployment/shardrelay-api
```

Or port-forward LocalStack and set `AWS_PUBLIC_ENDPOINT_URL=http://127.0.0.1:4566`.

---

## Manual apply (without script)

```bash
cp deploy/k8s/infrastructure/postgres-secret.yaml.example deploy/k8s/infrastructure/postgres-secret.yaml
cp deploy/k8s/app/shardrelay-secret.yaml.example deploy/k8s/app/shardrelay-secret.yaml
kubectl apply -f deploy/k8s/infrastructure/
kubectl apply -f deploy/k8s/app/shardrelay-config.yaml
kubectl apply -f deploy/k8s/app/shardrelay-secret.yaml
kubectl -n shardrelay create configmap db-migrations \
  --from-file=db/migrations --dry-run=client -o yaml | kubectl apply -f -

kubectl -n shardrelay wait --for=condition=available deployment/postgres --timeout=180s
kubectl -n shardrelay wait --for=condition=available deployment/localstack --timeout=300s

kubectl -n shardrelay delete job db-migrate --ignore-not-found
kubectl apply -f deploy/k8s/app/migrations-job.yaml
kubectl -n shardrelay wait --for=condition=complete job/db-migrate --timeout=180s

kubectl apply -f deploy/k8s/app/pdf-extractor.yaml
kubectl apply -f deploy/k8s/app/shardrelay-api.yaml
kubectl apply -f deploy/k8s/app/prometheus-config.yaml
kubectl apply -f deploy/k8s/app/prometheus.yaml
```

---

## Troubleshooting

| Symptom | Likely cause | Action |
|---------|----------------|--------|
| `curl: (7)` to `127.0.0.1:30080` | Docker driver NodePort | Use **port-forward** or `minikube service --url` |
| `minikube service` URL dies after Ctrl+C | Tunnel stopped | Re-run service command or use port-forward |
| `/readyz` 503 Ollama | Host Ollama down | `ollama serve`; verify `host.minikube.internal` |
| `/readyz` 503 AWS | LocalStack not ready | `kubectl -n shardrelay logs -l app=localstack` |
| `ImagePullBackOff` | Image not in Minikube | Re-run `deploy.sh` or `minikube image load ...` |
| Migrate job failed | Postgres not up or bad SQL | `kubectl -n shardrelay logs job/db-migrate` |
| S3 PUT from browser fails | Wrong `AWS_PUBLIC_ENDPOINT_URL` | Patch ConfigMap (see above) |
| API OOM / slow node | Low Minikube RAM | Increase memory or drop Prometheus for dev |

**Useful commands:**

```bash
kubectl -n shardrelay get pods,svc
kubectl -n shardrelay logs -l app=shardrelay-api --tail=100 -f
kubectl -n shardrelay describe pod -l app=shardrelay-api
```

---

## Teardown

```bash
./deploy/k8s/teardown.sh
```

Removes namespace `shardrelay` and all resources inside it. Does not delete Minikube itself or host Ollama models.

---

## Prometheus note

[`app/prometheus-config.yaml`](app/prometheus-config.yaml) scrapes Prometheus itself only. The API exposes **JSON** at `/metrics/rag`, not Prometheus text format — add an exporter or `/metrics` endpoint before scraping the API.

---

## Related

- [`../README.md`](../README.md) — deploy folder index + `newPod.yaml`
- [`../../README.md`](../../README.md) — application architecture and API
- [`../../docker-compose.yml`](../../docker-compose.yml) — equivalent local stack