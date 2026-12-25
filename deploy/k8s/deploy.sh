#!/usr/bin/env bash
# Build app images, load them into Minikube, and apply the full stack.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
INFRA="${ROOT}/deploy/k8s/infrastructure"
APP="${ROOT}/deploy/k8s/app"
NS=shardrelay

apply_secret_from_example() {
  local example="$1"
  local target="${example%.example}"
  if [[ ! -f "${target}" ]]; then
    cp "${example}" "${target}"
    echo "Created $(basename "${target}") from $(basename "${example}") (edit for non-default credentials)."
  fi
  kubectl apply -f "${target}"
}

if ! command -v minikube >/dev/null 2>&1; then
  echo "minikube is not installed or not on PATH" >&2
  exit 1
fi
if ! minikube status >/dev/null 2>&1; then
  echo "Starting Minikube..."
  minikube start
fi

APP_IMAGE="${APP_IMAGE:-order-purchase-pipeline-app:latest}"
PDF_IMAGE="${PDF_IMAGE:-order-purchase-pipeline-pdf-extractor:latest}"

echo "Building Docker images (same Dockerfiles as docker-compose)..."
docker compose -f "${ROOT}/docker-compose.yml" build app pdf-extractor

echo "Loading images into Minikube..."
minikube image load "${APP_IMAGE}"
minikube image load "${PDF_IMAGE}"

echo "Applying infrastructure..."
kubectl apply -f "${INFRA}/namespace.yaml"
apply_secret_from_example "${INFRA}/postgres-secret.yaml.example"
kubectl apply -f "${INFRA}/postgres.yaml"
kubectl apply -f "${INFRA}/localstack-init-configmap.yaml"
kubectl apply -f "${INFRA}/localstack-secret.yaml"
kubectl apply -f "${INFRA}/localstack.yaml"

if [[ -f "${ROOT}/.env" ]] && grep -q '^LOCALSTACK_AUTH_TOKEN=' "${ROOT}/.env"; then
  TOKEN="$(grep '^LOCALSTACK_AUTH_TOKEN=' "${ROOT}/.env" | cut -d= -f2-)"
  if [[ -n "${TOKEN}" ]]; then
    kubectl -n "${NS}" create secret generic localstack \
      --from-literal=LOCALSTACK_AUTH_TOKEN="${TOKEN}" \
      --dry-run=client -o yaml | kubectl apply -f -
  fi
fi

echo "Applying app configuration..."
kubectl apply -f "${APP}/shardrelay-config.yaml"
apply_secret_from_example "${APP}/shardrelay-secret.yaml.example"

echo "Publishing SQL migrations as ConfigMap db-migrations..."
kubectl -n "${NS}" create configmap db-migrations \
  --from-file="${ROOT}/db/migrations" \
  --dry-run=client -o yaml | kubectl apply -f -

echo "Waiting for Postgres and LocalStack..."
kubectl -n "${NS}" wait --for=condition=available deployment/postgres --timeout=180s
kubectl -n "${NS}" wait --for=condition=available deployment/localstack --timeout=300s

echo "Running database migrations..."
kubectl -n "${NS}" delete job db-migrate --ignore-not-found
kubectl apply -f "${APP}/migrations-job.yaml"
kubectl -n "${NS}" wait --for=condition=complete job/db-migrate --timeout=180s

echo "Starting application workloads..."
kubectl apply -f "${APP}/pdf-extractor.yaml"
kubectl apply -f "${APP}/shardrelay-api.yaml"
kubectl apply -f "${APP}/prometheus-config.yaml"
kubectl apply -f "${APP}/prometheus.yaml"

kubectl -n "${NS}" rollout status deployment/pdf-extractor --timeout=180s
kubectl -n "${NS}" rollout status deployment/shardrelay-api --timeout=300s

MINIKUBE_IP="$(minikube ip)"
echo ""
echo "Deploy complete."
echo "  API:         http://${MINIKUBE_IP}:30080  (or: minikube service shardrelay-api -n ${NS} --url)"
echo "  LocalStack:  http://${MINIKUBE_IP}:30466  (set AWS_PUBLIC_ENDPOINT_URL if presigned uploads fail)"
echo "  Prometheus:  http://${MINIKUBE_IP}:30090"
echo "  Ollama:      must be running on the host at port 11434 (OLLAMA_BASE_URL=host.minikube.internal)"
echo ""
echo "Logs: kubectl -n ${NS} logs -l app=shardrelay-api -f"