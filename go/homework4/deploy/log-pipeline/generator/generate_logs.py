#!/usr/bin/env python3
"""Deterministic stdout-only log generator for the isolated log pipeline drill.

Only log lines are written to stdout. Startup/error summaries go to stderr.
The manifest is written to MANIFEST_PATH (inside the drill manifest volume).
"""

from __future__ import annotations

import json
import os
import re
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from pathlib import Path

BATCH_ID_RE = re.compile(r"^[A-Za-z0-9._-]{1,32}$")
STAGES = ["http_request", "service", "repo", "response"]
SERVICE_WHITELIST = {"api", "worker"}


def _env_int(name: str, default: int) -> int:
    raw = os.environ.get(name, str(default))
    try:
        value = int(raw)
    except ValueError as exc:
        raise SystemExit(f"{name} must be an integer, got {raw!r}") from exc
    if value < 1:
        raise SystemExit(f"{name} must be >= 1, got {value}")
    return value


def _env_float(name: str, default: float) -> float:
    raw = os.environ.get(name, str(default))
    try:
        value = float(raw)
    except ValueError as exc:
        raise SystemExit(f"{name} must be a number, got {raw!r}") from exc
    if value < 0:
        raise SystemExit(f"{name} must be >= 0, got {value}")
    return value


class Emitter:
    def __init__(self, rate_lines_per_sec: float = 0.0) -> None:
        self._lock = threading.Lock()
        self._counter = 0
        self._base = datetime.now(timezone.utc)
        self._rate = rate_lines_per_sec
        self._pace_start = time.monotonic()
        self.lines = 0

    def _pace_unlocked(self) -> None:
        if self._rate <= 0 or self.lines % 50 != 0:
            return
        target = self._pace_start + self.lines / self._rate
        delay = target - time.monotonic()
        if delay > 0:
            time.sleep(delay)

    def _next_time_unlocked(self) -> str:
        # 1 microsecond per output line keeps timestamps unique and ordered.
        ts = self._base + timedelta(microseconds=self._counter)
        self._counter += 1
        return ts.strftime("%Y-%m-%dT%H:%M:%S.") + f"{ts.microsecond:06d}Z"

    def emit_json(self, fields: dict) -> None:
        with self._lock:
            fields = dict(fields)
            fields["time"] = self._next_time_unlocked()
            line = json.dumps(fields, ensure_ascii=False, separators=(",", ":"))
            sys.stdout.write(line + "\n")
            sys.stdout.flush()
            self.lines += 1
            self._pace_unlocked()

    def emit_raw(self, line: str) -> None:
        with self._lock:
            sys.stdout.write(line + "\n")
            sys.stdout.flush()
            self.lines += 1
            self._pace_unlocked()


def _request_line(request_id: str, seq: int, batch_id: str) -> dict:
    return {
        "level": "INFO",
        "msg": STAGES[(seq - 1) % len(STAGES)],
        "component": "api",
        "service": "api",
        "request_id": request_id,
        "seq": seq,
        "batch_id": batch_id,
    }


def _write_manifest(path: Path, manifest: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(path.name + ".tmp")
    tmp.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def run_fixture(emitter: Emitter, manifest_path: Path) -> dict:
    requests: dict[str, list[int]] = {}
    controls: list[dict] = []

    # 固定 trace-123 请求链：4 行有序日志。
    requests["trace-123"] = [1, 2, 3, 4]
    for seq in range(1, 5):
        emitter.emit_json(_request_line("trace-123", seq, "fixture"))

    def add_json_control(kind: str, marker: str, request_id=None, *, expect_key: bool,
                         include_request_id: bool = True, **extra) -> None:
        fields = {
            "level": "INFO",
            "msg": marker,
            "component": "api",
            "service": extra.pop("service", "api"),
            "seq": 1,
            "batch_id": "fixture",
        }
        if include_request_id:
            fields["request_id"] = request_id
        fields.update(extra)
        emitter.emit_json(fields)
        controls.append({"kind": kind, "marker": marker, "expect_key": expect_key})
        if expect_key and isinstance(request_id, str):
            requests[request_id] = [1]

    # 非 JSON 与截断/畸形 JSON：shipper 必须包装带 parse_error，不丢。
    non_json_line = "control-non-json: plain text line not json"
    emitter.emit_raw(non_json_line)
    controls.append({"kind": "non_json", "marker": "control-non-json", "expect_key": False})
    malformed = '{"control_kind":"malformed_json","marker":"control-malformed-json","broken":'
    emitter.emit_raw(malformed)
    controls.append({"kind": "malformed_json", "marker": "control-malformed-json", "expect_key": False})

    # 合法 JSON 但 request_id 缺失/空/非法：不允许产生 Kafka key。
    add_json_control("missing_request_id", "control-missing-request-id", include_request_id=False, expect_key=False)
    add_json_control("empty_request_id", "control-empty-request-id", "", expect_key=False)
    add_json_control("invalid_request_id_space", "control-invalid-request-id-space", "bad id with space", expect_key=False)
    add_json_control("invalid_request_id_long", "control-invalid-request-id-long", "x" * 65, expect_key=False)

    # 正常 JSON 边界样本：未知字段、Unicode、长行、缺失 time、未知 service。
    add_json_control("unknown_fields", "control-unknown-fields", "control-unknown-fields", expect_key=True,
                     unknown_extra={"nested": "kept"})
    add_json_control("unicode", "control-unicode-marker: unicode 日志 ✓ 中文", "control-unicode", expect_key=True)
    add_json_control("long_line", "control-long-line-marker:" + "x" * 8000, "control-long-line", expect_key=True)
    missing_time = {
        "level": "INFO",
        "msg": "control-missing-time",
        "component": "api",
        "service": "api",
        "request_id": "control-missing-time",
        "seq": 1,
        "batch_id": "fixture",
    }
    # 绕过 emit_json 的 time 注入，验证 shipper 时间回退。
    with emitter._lock:
        emitter._counter += 1
        line = json.dumps(missing_time, ensure_ascii=False, separators=(",", ":"))
        sys.stdout.write(line + "\n")
        sys.stdout.flush()
        emitter.lines += 1
    controls.append({"kind": "missing_time", "marker": "control-missing-time", "expect_key": True})
    requests["control-missing-time"] = [1]
    add_json_control("unknown_service", "control-unknown-service", "control-unknown-service", expect_key=True,
                     service="evil-cardinality")

    expected_total = emitter.lines
    return {
        "mode": "fixture",
        "batch_id": "fixture",
        "expected_total": expected_total,
        "requests": requests,
        "controls": controls,
        "control_samples": {c["kind"]: 1 for c in controls},
    }


def run_batch(emitter: Emitter, manifest_path: Path, batch_id: str, requests: int,
              lines_per_request: int, concurrency: int) -> dict:
    if not BATCH_ID_RE.match(batch_id):
        raise SystemExit(f"BATCH_ID must match {BATCH_ID_RE.pattern}, got {batch_id!r}")
    width = max(4, len(str(requests)))
    ids = [f"drill-{batch_id}-{i:0{width}d}" for i in range(1, requests + 1)]

    def emit_request(request_id: str) -> None:
        for seq in range(1, lines_per_request + 1):
            emitter.emit_json(_request_line(request_id, seq, batch_id))
            time.sleep(0)

    with ThreadPoolExecutor(max_workers=max(1, min(concurrency, requests))) as pool:
        list(pool.map(emit_request, ids))

    expected_total = requests * lines_per_request
    manifest_requests = {rid: list(range(1, lines_per_request + 1)) for rid in ids}
    return {
        "mode": "batch",
        "batch_id": batch_id,
        "expected_total": expected_total,
        "requests": manifest_requests,
        "controls": [],
        "control_samples": {},
        "concurrency": concurrency,
    }


def main() -> int:
    mode = os.environ.get("MODE", "fixture").strip().lower()
    batch_id = os.environ.get("BATCH_ID", "fixture").strip() or "fixture"
    manifest_path = Path(os.environ.get("MANIFEST_PATH", "/manifests/manifest.json"))
    hold_seconds = _env_float("HOLD_SECONDS", 10.0)
    rate_lines_per_sec = _env_float("RATE_LINES_PER_SEC", 0.0)
    release_path = os.environ.get("RELEASE_PATH", "").strip()
    release_timeout = _env_float("RELEASE_TIMEOUT_SECONDS", 180.0)
    emitter = Emitter(rate_lines_per_sec)
    if release_path:
        # 清除同一批次上次运行遗留的释放标记，避免生成器提前退出。
        Path(release_path).unlink(missing_ok=True)

    if mode == "fixture":
        manifest = run_fixture(emitter, manifest_path)
    elif mode == "batch":
        manifest = run_batch(
            emitter,
            manifest_path,
            batch_id,
            _env_int("REQUESTS", 8),
            _env_int("LINES_PER_REQUEST", 4),
            _env_int("CONCURRENCY", 4),
        )
    else:
        print(f"unsupported MODE={mode!r}; expected fixture or batch", file=sys.stderr)
        return 2

    if emitter.lines != manifest["expected_total"]:
        print(f"internal error: emitted {emitter.lines} != expected {manifest['expected_total']}", file=sys.stderr)
        return 2
    _write_manifest(manifest_path, manifest)
    print(
        f"generated mode={mode} batch_id={batch_id} lines={emitter.lines} manifest={manifest_path}",
        file=sys.stderr,
    )
    if release_path:
        release = Path(release_path)
        deadline = time.monotonic() + release_timeout if release_timeout > 0 else None
        while not release.exists():
            if deadline is not None and time.monotonic() >= deadline:
                print(
                    f"timed out after {release_timeout:.1f}s waiting for release file {release_path}",
                    file=sys.stderr,
                )
                return 3
            time.sleep(0.05)
    elif hold_seconds:
        time.sleep(hold_seconds)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
