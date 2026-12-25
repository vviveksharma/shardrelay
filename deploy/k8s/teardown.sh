#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
kubectl delete namespace shardrelay --ignore-not-found
echo "Removed namespace shardrelay (all Minikube stack resources)."