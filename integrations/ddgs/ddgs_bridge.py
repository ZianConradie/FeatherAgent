#!/usr/bin/env python3
"""Minimal DDGS bridge for FeatherAgent.

Two one-shot commands are supported:

  ddgs_bridge.py search --query TEXT --limit N [--recency-days N]
  ddgs_bridge.py extract --url URL   (HTML on stdin)

The process prints one JSON document on stdout and exits. It never starts a
background service. Failures go to stderr with a non-zero exit status.
"""

from __future__ import annotations

import argparse
import json
import sys


def fail(message: str, code: int = 1) -> "None":
    print(message, file=sys.stderr)
    raise SystemExit(code)


def timelimit_for(days: int) -> "str | None":
    if days <= 0:
        return None
    if days <= 1:
        return "d"
    if days <= 7:
        return "w"
    if days <= 31:
        return "m"
    if days <= 365:
        return "y"
    fail("recency beyond 365 days is not supported by the DDGS backend")


def search(query: str, limit: int, recency_days: int) -> None:
    try:
        from ddgs import DDGS
    except Exception as exc:  # pragma: no cover - dependency error path
        fail(f"ddgs is not installed: {exc}")

    try:
        with DDGS() as client:
            rows = client.text(
                query,
                max_results=max(1, min(limit, 20)),
                timelimit=timelimit_for(recency_days),
            )
    except Exception as exc:
        fail(f"DDGS search failed: {exc}")

    results = []
    for row in rows or []:
        results.append(
            {
                "title": row.get("title", ""),
                "href": row.get("href") or row.get("url", ""),
                "body": row.get("body") or row.get("snippet", ""),
            }
        )
    json.dump(results, sys.stdout, ensure_ascii=False)
    sys.stdout.write("\n")


def extract(url: str) -> None:
    try:
        import trafilatura
    except Exception as exc:  # pragma: no cover - dependency error path
        fail(f"trafilatura is not installed: {exc}")

    html = sys.stdin.buffer.read()
    if not html:
        fail("no HTML received on stdin")
    try:
        text = trafilatura.extract(
            html,
            url=url,
            output_format="markdown",
            include_links=True,
            include_tables=True,
            include_formatting=True,
            favor_recall=True,
        )
    except Exception as exc:
        fail(f"page extraction failed: {exc}")
    if not text or not text.strip():
        fail("page contained no extractable content")
    sys.stdout.write(text)
    if not text.endswith("\n"):
        sys.stdout.write("\n")


def main() -> None:
    parser = argparse.ArgumentParser(description="FeatherAgent DDGS bridge")
    sub = parser.add_subparsers(dest="command", required=True)

    search_parser = sub.add_parser("search")
    search_parser.add_argument("--query", required=True)
    search_parser.add_argument("--limit", type=int, default=5)
    search_parser.add_argument("--recency-days", type=int, default=0)

    extract_parser = sub.add_parser("extract")
    extract_parser.add_argument("--url", required=True)

    args = parser.parse_args()
    if args.command == "search":
        search(args.query, args.limit, args.recency_days)
    else:
        extract(args.url)


if __name__ == "__main__":
    main()
