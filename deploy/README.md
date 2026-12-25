# Deploy

Kubernetes manifests and helpers to run **shardrelay** outside Docker Compose — primarily **Minikube** on a developer machine.

[![Kubernetes](https://img.shields.io/badge/Kubernetes-Minikube-326CE5?style=flat-square&logo=kubernetes&logoColor=white)](https://minikube.sigs.k8s.io/)
[![Namespace](https://img.shields.io/badge/namespace-shardrelay-4C4C4C?style=flat-square)](/deploy/k8s/infrastructure/namespace.yaml)

**Full stack guide:** [`k8s/README.md`](k8s/README.md) · **Project README:** [`../README.md`](../README.md)

---

## What's in this folder

| Path | Use when |
|------|----------|
| [`k8s/`](k8s/README.md) | You want Postgres, LocalStack, migrate job, pdf-extractor, API, and Prometheus on Minikube |
| [`k8s/deploy.sh`](k8s/deploy.sh) | One command: build images → load into Minikube → apply manifests in order |
| [`k8s/teardown.sh`](k8s/teardown.sh) | Remove the entire `shardrelay` namespace |
| [`newPod.yaml`](newPod.yaml) | **Smoke test only** — API container in isolation (no DB/SQS/Ollama wiring) |

---

## Choose a path

```mermaid
flowchart LR
  compose[docker_compose]
  k8s[deploy_k8s]
  pod[newPod_yaml]

  compose -->|fastest_local_dev| laptop[Laptop]
  k8s -->|k8s_practice_full_stack| laptop
  pod -->|image_pull_policy_debug| laptop
```

| Goal | Command |
|------|---------|
| Local dev (recommended default) | `docker compose up -d --build` from repo root |
| Minikube full stack | `./deploy/k8s/deploy.sh` from repo root |
| Tear down Minikube stack | `./deploy/k8s/teardown.sh` |

---

## Minikube at a glance

Prerequisites: **Minikube**, **Docker**, **Ollama on the host** (models: `nomic-embed-text`, `llama3.1:8b`, optional `qwen2.5:3b-instruct` for fast routing).

```bash
chmod +x deploy/k8s/deploy.sh deploy/k8s/teardown.sh
./deploy/k8s/deploy.sh
```

**Call the API** (Mac Docker driver — use port-forward, not `localhost:30080`):

```bash
kubectl -n shardrelay port-forward svc/shardrelay-api 8080:8080
curl -s http://127.0.0.1:8080/readyz | jq
```

NodePorts, presigned S3 URLs, secrets, and manual `kubectl` order: **[`k8s/README.md`](k8s/README.md)**.

---

## `newPod.yaml` (minimal pod)

Does **not** replace the full stack. The API expects Postgres, LocalStack, pdf-extractor, and Ollama; `/readyz` will fail without them.

Typical flow:

1. Create namespace: `kubectl apply -f deploy/k8s/infrastructure/namespace.yaml`
2. Build and load image: `docker compose build app && minikube image load order-purchase-pipeline-app:latest`
3. Apply pod: `kubectl apply -f deploy/newPod.yaml`

For day-to-day development, use **[`k8s/deploy.sh`](k8s/deploy.sh)** instead.