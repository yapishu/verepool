#!/usr/bin/env python3
"""Send measured counters for one dedicated pool session. With no --pool, print the reports."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import sys
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit
from urllib.request import build_opener, HTTPRedirectHandler, Request


def count(obj, key):
    value = obj.get(key)
    if type(value) is not int or value < 0:
        raise ValueError(f"missing or invalid {key} counter")
    return value


def events(stream):
    for line in stream:
        if not line.strip():
            continue
        try:
            yield json.loads(line)
        except json.JSONDecodeError:
            # The worker may still be writing the last JSONL record.
            if not line.endswith("\n"):
                break
            raise ValueError("invalid JSONL record") from None


def codex(stream, expected):
    """Attribute increases in the rollout's cumulative meter to the active model."""
    totals = {}
    previous = (0, 0)
    model = session = None
    for event in events(stream):
        kind = event.get("type")
        p = event.get("payload") or {}
        if kind == "session_meta":
            if session or p.get("forked_from_id"):
                raise ValueError("select a dedicated, unforked pool rollout")
            session = p["id"]
            if expected and session != expected:
                raise ValueError("rollout does not match the requested thread")
        elif kind == "turn_context":
            model = p.get("model")
        elif kind == "event_msg" and p.get("type") == "token_count":
            usage = (p.get("info") or {}).get("total_token_usage")
            if usage is None:
                continue
            if not model or not session:
                raise ValueError("rollout lacks session or model context")
            now = count(usage, "input_tokens"), count(usage, "output_tokens")
            i, o = now[0] - previous[0], now[1] - previous[1]
            if min(i, o) < 0:
                raise ValueError("session counters reset; select a single counter series")
            previous = now
            a, b = totals.get(model, (0, 0))
            totals[model] = a + i, b + o
    for model, (i, o) in totals.items():
        yield session, model, i, o


def claude(stream):
    """Each result carries cumulative modelUsage for its session."""
    for event in events(stream):
        if event.get("type") != "result":
            continue
        for model, usage in (event.get("modelUsage") or {}).items():
            i = count(usage, "inputTokens")
            for key in ("cacheReadInputTokens", "cacheCreationInputTokens"):
                if key in usage:
                    i += count(usage, key)
            yield event["session_id"], model, i, count(usage, "outputTokens")


def hash_value(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True).encode()).hexdigest()


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", choices=["codex", "claude"])
    parser.add_argument("file", nargs="?", help="Codex rollout JSONL or Claude stream-json output. Claude defaults to stdin.")
    parser.add_argument("--pool", help="pool origin to receive counts, using VEREPOOL_TOKEN")
    args = parser.parse_args()
    token = os.getenv("VEREPOOL_TOKEN")
    if args.pool:
        u = urlsplit(args.pool)
        if not token or not u.hostname or u.username or u.password or u.path.strip("/") or u.query or u.fragment:
            raise ValueError("supply the pool origin and export VEREPOOL_TOKEN")
        if u.scheme != "https" and not (u.scheme == "http" and u.hostname in ("localhost", "127.0.0.1", "::1")):
            raise ValueError("use HTTPS for a remote pool")

    expected = None
    if args.source == "codex" and not args.file:
        expected = os.getenv("CODEX_THREAD_ID", "")
        if not re.fullmatch(r"[0-9a-fA-F-]{36}", expected):
            raise ValueError("supply the current pool rollout path or set CODEX_THREAD_ID")
        root = Path(os.getenv("CODEX_HOME") or Path.home() / ".codex") / "sessions"
        matches = list(root.glob("*/*/*/rollout-*-" + expected + ".jsonl"))
        if len(matches) != 1:
            raise ValueError("could not locate this thread's rollout; supply its path")
        args.file = matches[0]
    stream = open(args.file, encoding="utf-8") if args.file else sys.stdin
    opener = build_opener(NoRedirect())
    reports = 0
    with stream:
        snapshots = codex(stream, expected) if args.source == "codex" else claude(stream)
        for session, model, i, o in snapshots:
            if not isinstance(session, str) or not session or not isinstance(model, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._:/@+\-]{0,127}", model):
                raise ValueError("missing session or public model ID")
            data = {"session": hash_value([args.source, session, model]), "model": model, "input_tokens": i, "output_tokens": o}
            if args.pool:
                req = Request(args.pool.rstrip("/") + "/api/v1/commands",
                              data=json.dumps({"op": "report_usage", "data": data}).encode(),
                              headers={"Authorization": "Bearer " + token, "Content-Type": "application/json",
                                       "Idempotency-Key": hash_value(data), "User-Agent": "VerepoolUsage/1.0"})
                with opener.open(req, timeout=15) as response:
                    if json.load(response).get("id") is None:
                        raise ValueError("pool did not acknowledge the report")
            print(json.dumps(data), flush=True)
            reports += 1
    if not reports:
        raise ValueError("no measured counters available; retry after a completed response")


if __name__ == "__main__":
    try:
        main()
    except HTTPError as error:
        sys.exit(f"usage report rejected (HTTP {error.code}); check credential, session and counters")
    except (OSError, URLError, KeyError, ValueError) as error:
        sys.exit(f"usage report: {error}")
