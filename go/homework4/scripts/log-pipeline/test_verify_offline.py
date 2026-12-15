#!/usr/bin/env python3
"""Offline self-tests for verify_kafka_order.py and verify_loki_batch.py."""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

HERE = Path(__file__).resolve().parent
KAFKA_VERIFY = HERE / "verify_kafka_order.py"
LOKI_VERIFY = HERE / "verify_loki_batch.py"


def run(cmd: list[str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(cmd, text=True, capture_output=True, check=False)


MANIFEST = {
    "mode": "fixture",
    "batch_id": "fixture",
    "expected_total": 4,
    "requests": {"trace-123": [1, 2], "req-2": [1]},
    "controls": [{"kind": "non_json", "marker": "control-non-json", "expect_key": False}],
    "control_samples": {"non_json": 1},
}

EXPORT_LINES = [
    'Partition:0|trace-123|{"request_id":"trace-123","seq":1,"batch_id":"fixture"}',
    'Partition:0|trace-123|{"request_id":"trace-123","seq":2,"batch_id":"fixture"}',
    'Partition:1|req-2|{"request_id":"req-2","seq":1,"batch_id":"fixture"}',
    'Partition:2|null|{"parse_error":true,"message":"control-non-json: plain text line not json"}',
]


class KafkaVerifyTest(unittest.TestCase):
    def run_verify(self, lines: list[str], extra: list[str] | None = None) -> subprocess.CompletedProcess[str]:
        with tempfile.TemporaryDirectory() as tmp:
            manifest_path = Path(tmp) / "manifest.json"
            export_path = Path(tmp) / "export.txt"
            manifest_path.write_text(json.dumps(MANIFEST), encoding="utf-8")
            export_path.write_text("\n".join(lines) + "\n", encoding="utf-8")
            return run([sys.executable, str(KAFKA_VERIFY), "--export", str(export_path),
                        "--manifest", str(manifest_path)] + (extra or []))

    def test_ok_and_failures(self) -> None:
        ok = self.run_verify(EXPORT_LINES, ["--sentinel", "LP_UNLABELED"])
        self.assertEqual(ok.returncode, 0, ok.stderr)

        duplicate = self.run_verify(EXPORT_LINES + [EXPORT_LINES[0]])
        self.assertNotEqual(duplicate.returncode, 0)
        duplicate_allowed = self.run_verify(EXPORT_LINES + [EXPORT_LINES[0]], ["--allow-duplicates"])
        self.assertEqual(duplicate_allowed.returncode, 0, duplicate_allowed.stderr)

        wrong_partition = list(EXPORT_LINES)
        wrong_partition[1] = wrong_partition[1].replace("Partition:0", "Partition:1")
        self.assertNotEqual(self.run_verify(wrong_partition).returncode, 0)

        missing = self.run_verify(EXPORT_LINES[:2] + EXPORT_LINES[3:])
        self.assertNotEqual(missing.returncode, 0)

        bad_key = list(EXPORT_LINES)
        bad_key[2] = 'Partition:1|wrong-key|' + bad_key[2].split("|", 2)[2]
        self.assertNotEqual(self.run_verify(bad_key).returncode, 0)

        sentinel = list(EXPORT_LINES)
        sentinel[3] = sentinel[3].replace("plain text", "LP_UNLABELED plain text")
        self.assertNotEqual(self.run_verify(sentinel, ["--sentinel", "LP_UNLABELED"]).returncode, 0)

        no_controls = self.run_verify(EXPORT_LINES[:3])
        self.assertNotEqual(no_controls.returncode, 0)


class FakeLoki:
    def __init__(self) -> None:
        self.bad_labels = False
        self.reverse_stream_values = False
        entries = [
            (1_000_000_000, "api", {"request_id": "trace-123", "seq": 1, "service": "api",
                                    "level": "INFO", "msg": "http_request", "component": "api",
                                    "time": "2026-12-15T00:00:00.000001Z"}),
            (1_000_000_001, "api", {"request_id": "trace-123", "seq": 2, "service": "api",
                                    "level": "INFO", "msg": "service", "component": "api",
                                    "time": "2026-12-15T00:00:00.000002Z"}),
            (1_000_000_002, "worker", {"request_id": "req-2", "seq": 1, "service": "worker"}),
            (1_000_000_003, "synthetic", {"parse_error": True, "message": "control-non-json: plain text"}),
        ]
        self.entries = [(ts, svc, json.dumps(obj)) for ts, svc, obj in entries]
        state = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args) -> None:  # noqa: A002
                pass

            def _send(self, payload: dict) -> None:
                body = json.dumps(payload).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_GET(self) -> None:  # noqa: N802
                parsed = urllib.parse.urlparse(self.path)
                qs = urllib.parse.parse_qs(parsed.query)
                if parsed.path == "/loki/api/v1/labels":
                    labels = ["job", "service"]
                    if state.bad_labels:
                        labels.append("request_id")
                    self._send({"status": "success", "data": labels})
                    return
                if parsed.path == "/loki/api/v1/label/service/values":
                    self._send({"status": "success", "data": ["api", "worker", "synthetic"]})
                    return
                if parsed.path == "/loki/api/v1/query_range":
                    query = qs.get("query", [""])[0]
                    start = int(qs.get("start", ["0"])[0])
                    end = int(qs.get("end", ["9999999999999999999"])[0])
                    limit = int(qs.get("limit", ["100"])[0])
                    selected = [
                        (ts, svc, line) for ts, svc, line in sorted(state.entries)
                        if start <= ts <= end
                        and ('request_id="trace-123"' not in query or '"trace-123"' in line)
                    ][:limit]
                    streams: dict[str, list[list[str]]] = {}
                    for ts, svc, line in selected:
                        streams.setdefault(svc, []).append([str(ts), line])
                    if state.reverse_stream_values:
                        for values in streams.values():
                            values.reverse()
                    result = [
                        {"stream": {"job": "blog", "service": svc}, "values": values}
                        for svc, values in streams.items()
                    ]
                    self._send({"status": "success", "data": {"resultType": "streams", "result": result}})
                    return
                self.send_error(404)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()


class LokiVerifyTest(unittest.TestCase):
    def setUp(self) -> None:
        self.loki = FakeLoki()
        self.addCleanup(self.loki.close)

    def run_verify(self, manifest: dict, extra: list[str] | None = None,
                   limit: int = 2) -> subprocess.CompletedProcess[str]:
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "manifest.json"
            path.write_text(json.dumps(manifest), encoding="utf-8")
            base = [sys.executable, str(LOKI_VERIFY), "--loki-url", self.loki.url,
                    "--manifest", str(path), "--start", "0", "--end", "9999999999", "--limit", str(limit)]
            return run(base + (extra or []))

    def test_pagination_labels_trace_and_failures(self) -> None:
        ok = self.run_verify(MANIFEST, ["--check-labels", "--trace-id", "trace-123", "--sentinel", "LP_UNLABELED"])
        self.assertEqual(ok.returncode, 0, ok.stderr)

        self.loki.entries.append((1_000_000_004, "api", json.dumps({"message": "LP_UNLABELED sentinel"})))
        sentinel = self.run_verify(MANIFEST, ["--sentinel", "LP_UNLABELED"])
        self.assertNotEqual(sentinel.returncode, 0)
        self.loki.entries.pop()

        missing = json.loads(json.dumps(MANIFEST))
        missing["requests"]["req-2"] = [1, 2]
        self.assertNotEqual(self.run_verify(missing).returncode, 0)

        dup_manifest = json.loads(json.dumps(MANIFEST))
        dup_manifest["requests"]["trace-123"] = [1, 1, 2]
        self.assertNotEqual(self.run_verify(dup_manifest).returncode, 0)

        self.loki.bad_labels = True
        bad = self.run_verify(MANIFEST, ["--check-labels"])
        self.assertNotEqual(bad.returncode, 0)

    def test_pagination_duplicate_timestamp_boundary(self) -> None:
        manifest = {
            "mode": "batch",
            "batch_id": "dup-ts",
            "expected_total": 6,
            "requests": {"req-a": [1, 2, 3], "req-b": [1, 2, 3]},
            "controls": [],
            "control_samples": {},
        }
        rows = [
            ("api", {"request_id": "req-a", "seq": 1}),
            ("api", {"request_id": "req-a", "seq": 2}),
            ("api", {"request_id": "req-a", "seq": 3}),
            ("api", {"request_id": "req-b", "seq": 1}),
            ("api", {"request_id": "req-b", "seq": 2}),
            ("api", {"request_id": "req-b", "seq": 3}),
        ]
        timestamps = [1_000_000_000, 1_000_000_000, 1_000_000_001,
                      1_000_000_001, 1_000_000_001, 1_000_000_002]
        self.loki.entries = [
            (ts, svc, json.dumps(obj)) for ts, (svc, obj) in zip(timestamps, rows)
        ]
        ok = self.run_verify(manifest, limit=4)
        self.assertEqual(ok.returncode, 0, ok.stderr)
        self.assertIn("entries=6", ok.stdout)

    def test_trace_order_uses_app_time_within_same_ms(self) -> None:
        manifest = {
            "mode": "fixture",
            "batch_id": "fixture",
            "expected_total": 3,
            "requests": {"trace-123": [1, 2, 3]},
            "controls": [],
            "control_samples": {},
        }
        rows = [
            (1_000_000_000, "api", {"request_id": "trace-123", "seq": seq, "service": "api",
                                    "level": "INFO", "msg": f"m{seq}", "component": "api",
                                    "time": f"2026-12-15T00:00:00.00000{seq}Z"})
            for seq in (1, 2, 3)
        ]
        self.loki.entries = [(ts, svc, json.dumps(obj)) for ts, svc, obj in rows]
        self.loki.reverse_stream_values = True
        ok = self.run_verify(manifest, ["--trace-id", "trace-123"], limit=10)
        self.assertEqual(ok.returncode, 0, ok.stderr)

        swapped = json.loads(json.dumps(rows))
        swapped[1][2]["time"], swapped[2][2]["time"] = swapped[2][2]["time"], swapped[1][2]["time"]
        self.loki.entries = [(ts, svc, json.dumps(obj)) for ts, svc, obj in swapped]
        bad = self.run_verify(manifest, ["--trace-id", "trace-123"], limit=10)
        self.assertNotEqual(bad.returncode, 0)


if __name__ == "__main__":
    unittest.main()
