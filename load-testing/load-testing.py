#!/usr/bin/env python3
"""Stratified RAG load benchmark against shardrelay chat/stream API.

Setup:
  pip install -r requirements.txt
  export RAG_API_KEY='your-uuid-api-key'

Run (resolve doc_id by uploaded filename):
  python load-testing.py run --filename thomas_report.pdf

Plot:
  python load-testing.py plot
"""
from __future__ import annotations

import argparse
import csv
import json
import os
import re
import sys
import time
from concurrent.futures import ThreadPoolExecutor, as_completed
from pathlib import Path
from typing import Iterator
from urllib.parse import urljoin

import requests

SCRIPT_DIR = Path(__file__).resolve().parent
DEFAULT_QUESTIONS_FILE = SCRIPT_DIR / "load-testing.md"
DEFAULT_RESULTS = SCRIPT_DIR / "results.csv"
DEFAULT_CHARTS = SCRIPT_DIR / "charts"

FIELDS = [
    "run",
    "q",
    "category",
    "question",
    "filename",
    "doc_id",
    "status",
    "ttft_ms",
    "total_ms",
    "answer_len",
    "citations",
    "error",
]


def category(n: int) -> str:
    if n <= 15:
        return "Direct"
    if n <= 30:
        return "Section"
    if n <= 40:
        return "Multi-hop"
    if n <= 45:
        return "Paraphrase"
    return "Abstain"


def parse_questions(path: Path) -> list[tuple[int, str]]:
    if not path.is_file():
        raise FileNotFoundError(f"Questions file not found: {path}")
    out: list[tuple[int, str]] = []
    for line in path.read_text(encoding="utf-8").splitlines():
        m = re.match(r"^\s*(\d+)\.\s+(.*)", line)
        if not m:
            continue
        n = int(m[1])
        q = re.sub(r"\s*\*\([^)]*\)\*", "", m[2]).strip()
        if q:
            out.append((n, q))
    return out


def api_headers(api_key: str) -> dict[str, str]:
    return {"X-API-Key": api_key, "Content-Type": "application/json"}


def resolve_doc_id(base_url: str, api_key: str, filename: str) -> str:
    """Find INDEXED document doc_id whose filename matches (basename)."""
    want = Path(filename).name
    url = urljoin(base_url.rstrip("/") + "/", "api/v1/documents")
    params = {"status": "INDEXED"}
    r = requests.get(url, headers={"X-API-Key": api_key}, params=params, timeout=60)
    r.raise_for_status()
    docs = r.json().get("documents") or []
    matches = [d for d in docs if Path(d.get("filename", "")).name == want]
    if not matches:
        names = ", ".join(sorted({d.get("filename", "?") for d in docs})[:20])
        raise RuntimeError(
            f"No INDEXED document with filename {want!r}. "
            f"Indexed files (sample): {names or '(none)'}"
        )
    if len(matches) > 1:
        matches.sort(key=lambda d: d.get("updated_at") or "", reverse=True)
    doc_id = matches[0].get("doc_id")
    if not doc_id:
        raise RuntimeError(f"Document match missing doc_id: {matches[0]}")
    return doc_id


def stream_chat(
    base_url: str,
    api_key: str,
    question: str,
    *,
    doc_id: str | None,
    top_k: int,
) -> tuple[int, float, float, str, int, str]:
    """POST /api/v1/chat/stream; returns status, ttft_ms, total_ms, answer, citation_count, err."""
    url = urljoin(base_url.rstrip("/") + "/", "api/v1/chat/stream")
    body: dict = {"question": question, "top_k": top_k}
    if doc_id:
        body["doc_id"] = doc_id

    start = time.perf_counter()
    ttft_at: float | None = None
    parts: list[str] = []
    citations = 0
    err = ""

    try:
        with requests.post(
            url,
            json=body,
            headers=api_headers(api_key),
            stream=True,
            timeout=300,
        ) as resp:
            status = resp.status_code
            if status != 200:
                text = resp.text[:2000]
                end = time.perf_counter()
                return status, 0.0, (end - start) * 1000, text, 0, text

            event: str | None = None
            for raw in resp.iter_lines(decode_unicode=True):
                if raw is None:
                    continue
                line = raw.strip()
                if not line:
                    continue
                if line.startswith("event:"):
                    event = line.split(":", 1)[1].strip()
                    continue
                if not line.startswith("data:"):
                    continue
                payload = line.split(":", 1)[1].strip()
                if event == "citations":
                    try:
                        citations = len(json.loads(payload))
                    except json.JSONDecodeError:
                        pass
                elif event == "token":
                    if ttft_at is None:
                        ttft_at = time.perf_counter()
                    try:
                        parts.append(json.loads(payload).get("delta", ""))
                    except json.JSONDecodeError:
                        parts.append(payload)
                elif event == "done":
                    try:
                        done = json.loads(payload)
                        parts = [done.get("answer") or "".join(parts)]
                        citations = len(done.get("citations") or [])
                    except json.JSONDecodeError:
                        pass
                elif event == "error":
                    try:
                        err = json.loads(payload).get("message", payload)
                    except json.JSONDecodeError:
                        err = payload

    except requests.RequestException as exc:
        end = time.perf_counter()
        return 0, 0.0, (end - start) * 1000, "", 0, str(exc)

    end = time.perf_counter()
    answer = "".join(parts) if parts else ""
    ttft_ms = (ttft_at - start) * 1000 if ttft_at else (end - start) * 1000
    return 200, ttft_ms, (end - start) * 1000, answer, citations, err


def blocking_chat(
    base_url: str,
    api_key: str,
    question: str,
    *,
    doc_id: str | None,
    top_k: int,
) -> tuple[int, float, float, str, int, str]:
    url = urljoin(base_url.rstrip("/") + "/", "api/v1/chat")
    body: dict = {"question": question, "top_k": top_k}
    if doc_id:
        body["doc_id"] = doc_id
    start = time.perf_counter()
    try:
        r = requests.post(url, json=body, headers=api_headers(api_key), timeout=300)
        end = time.perf_counter()
        total = (end - start) * 1000
        if r.status_code != 200:
            return r.status_code, total, total, r.text[:2000], 0, r.text[:500]
        data = r.json()
        ans = data.get("answer") or ""
        cites = len(data.get("citations") or [])
        return 200, total, total, ans, cites, ""
    except requests.RequestException as exc:
        end = time.perf_counter()
        total = (end - start) * 1000
        return 0, total, total, "", 0, str(exc)


def ask(
    cfg: argparse.Namespace,
    doc_id: str | None,
    n: int,
    question: str,
) -> dict[str, str | int]:
    if cfg.blocking:
        status, ttft, total, answer, cites, err = blocking_chat(
            cfg.base_url, cfg.api_key, question, doc_id=doc_id, top_k=cfg.top_k
        )
    else:
        status, ttft, total, answer, cites, err = stream_chat(
            cfg.base_url, cfg.api_key, question, doc_id=doc_id, top_k=cfg.top_k
        )
    return {
        "run": cfg.run_id,
        "q": n,
        "category": category(n),
        "question": question,
        "filename": cfg.filename or "",
        "doc_id": doc_id or "",
        "status": status,
        "ttft_ms": round(ttft),
        "total_ms": round(total),
        "answer_len": len(answer),
        "citations": cites,
        "error": (err or "")[:500],
    }


def iter_jobs(cfg: argparse.Namespace, questions: list[tuple[int, str]]) -> Iterator[tuple[int, str]]:
    for n, q in questions:
        if cfg.only_category == "multi-hop" and not (31 <= n <= 40):
            continue
        yield n, q


def cmd_run(cfg: argparse.Namespace) -> None:
    api_key = cfg.api_key or os.environ.get("RAG_API_KEY")
    if not api_key:
        sys.exit("Set RAG_API_KEY or pass --api-key")

    questions = parse_questions(cfg.questions_file)
    if not questions:
        sys.exit(f"No numbered questions in {cfg.questions_file}")

    doc_id: str | None = None
    if cfg.filename:
        doc_id = resolve_doc_id(cfg.base_url, api_key, cfg.filename)
        print(f"Using doc_id={doc_id} for filename={Path(cfg.filename).name}")
    elif not cfg.corpus:
        sys.exit("Pass --filename <uploaded.pdf> or --corpus to search all tenant documents")

    cfg.api_key = api_key
    out_path = cfg.results
    out_path.parent.mkdir(parents=True, exist_ok=True)

    write_header = not out_path.exists() or cfg.append is False
    mode = "a" if cfg.append and out_path.exists() else "w"

    with out_path.open(mode, newline="", encoding="utf-8") as f:
        w = csv.DictWriter(f, fieldnames=FIELDS)
        if write_header:
            w.writeheader()

        for run in range(1, cfg.repeats + 1):
            cfg.run_id = run
            jobs = list(iter_jobs(cfg, questions))

            def one(item: tuple[int, str]) -> dict:
                n, q = item
                row = ask(cfg, doc_id, n, q)
                row["run"] = run
                return row

            if cfg.workers > 1:
                with ThreadPoolExecutor(max_workers=cfg.workers) as pool:
                    futures = {pool.submit(one, j): j for j in jobs}
                    for fut in as_completed(futures):
                        row = fut.result()
                        w.writerow(row)
                        f.flush()
                        print(
                            f"run {row['run']} Q{row['q']} [{row['category']}]: "
                            f"{row['status']} ttft={row['ttft_ms']}ms total={row['total_ms']}ms"
                        )
            else:
                for j in jobs:
                    row = one(j)
                    w.writerow(row)
                    f.flush()
                    print(
                        f"run {row['run']} Q{row['q']} [{row['category']}]: "
                        f"{row['status']} ttft={row['ttft_ms']}ms total={row['total_ms']}ms"
                    )

    print(f"Wrote {out_path}")


def pct(values: list[float], p: float) -> float:
    v = sorted(values)
    if not v:
        return 0.0
    k = (len(v) - 1) * p / 100
    lo = int(k)
    hi = min(lo + 1, len(v) - 1)
    return v[lo] + (v[hi] - v[lo]) * (k - lo)


def cmd_plot(cfg: argparse.Namespace) -> None:
    import matplotlib

    matplotlib.use("Agg")
    import matplotlib.pyplot as plt

    path = cfg.results
    if not path.is_file():
        sys.exit(f"Missing {path}; run `load-testing.py run` first")

    with path.open(encoding="utf-8") as f:
        rows = list(csv.DictReader(f))

    ok = [r for r in rows if str(r.get("status")) == "200"]
    print(f"{len(ok)}/{len(rows)} requests succeeded")
    if not ok:
        sys.exit("Nothing to plot")

    charts_dir = cfg.charts_dir
    charts_dir.mkdir(parents=True, exist_ok=True)
    cats = list(dict.fromkeys(r["category"] for r in ok))

    for key, title in [("ttft_ms", "Time to first token"), ("total_ms", "Total response time")]:
        plt.figure(figsize=(9, 5))
        for i, p in enumerate((50, 90, 95)):
            ys = [
                pct([float(r[key]) for r in ok if r["category"] == c], p)
                for c in cats
            ]
            x = [xi + (i - 1) * 0.27 for xi in range(len(cats))]
            plt.bar(x, ys, 0.27, label=f"p{int(p)}")
        plt.xticks(range(len(cats)), cats)
        plt.ylabel("ms")
        plt.title(title)
        plt.legend()
        plt.tight_layout()
        plt.savefig(charts_dir / f"{key}.png", dpi=150)
        plt.close()

    print(f"Charts saved in {charts_dir}/")


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="shardrelay RAG load benchmark")
    sub = p.add_subparsers(dest="command", required=True)

    run = sub.add_parser("run", help="Execute question suite against the API")
    run.add_argument(
        "--filename",
        "-f",
        help="Uploaded document filename (e.g. thomas_report.pdf); resolves doc_id via GET /documents",
    )
    run.add_argument(
        "--corpus",
        action="store_true",
        help="Omit doc_id; search all indexed documents for the tenant",
    )
    run.add_argument(
        "--base-url",
        default=os.getenv("RAG_BASE_URL", "http://localhost:51683"),
        help="API origin without trailing path (default: RAG_BASE_URL or localhost:51683)",
    )
    run.add_argument("--api-key", default=os.getenv("RAG_API_KEY"), help="X-API-Key (or RAG_API_KEY)")
    run.add_argument(
        "--questions-file",
        type=Path,
        default=DEFAULT_QUESTIONS_FILE,
        help="Markdown file with numbered questions",
    )
    run.add_argument("--results", type=Path, default=DEFAULT_RESULTS, help="CSV output path")
    run.add_argument("--append", action="store_true", help="Append to existing CSV")
    run.add_argument("--repeats", type=int, default=int(os.getenv("REPEATS", "1")), help="Full-suite repetitions")
    run.add_argument("--top-k", type=int, default=3, help="top_k sent to /chat (default 3 for smaller prompts)")
    run.add_argument(
        "--workers",
        type=int,
        default=1,
        help="Parallel question workers (raise for load; stress Category 3 with --only-category multi-hop)",
    )
    run.add_argument(
        "--only-category",
        choices=("multi-hop",),
        help="Run only Multi-hop questions (Q31–Q40) for p95 tail testing",
    )
    run.add_argument("--blocking", action="store_true", help="Use POST /chat instead of /chat/stream")
    run.set_defaults(func=cmd_run)

    plot = sub.add_parser("plot", help="Build latency charts from results.csv")
    plot.add_argument("--results", type=Path, default=DEFAULT_RESULTS)
    plot.add_argument("--charts-dir", type=Path, default=DEFAULT_CHARTS)
    plot.set_defaults(func=cmd_plot)

    return p


def main() -> None:
    parser = build_parser()
    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()