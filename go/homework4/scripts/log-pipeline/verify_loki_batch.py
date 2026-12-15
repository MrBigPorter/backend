#!/usr/bin/env python3
"""Verify Loki contents against a drill manifest using paginated Loki HTTP API."""

from __future__ import annotations

import argparse
import json
import sys
import urllib.error
import urllib.parse
import urllib.request
from collections import defaultdict
from datetime import datetime, timedelta, timezone
from pathlib import Path

ALLOWED_LABELS = {"job", "service"}
ALLOWED_SERVICES = {"api", "worker", "synthetic", "unknown"}
MAX_PAGES = 10000


class VerifyError(Exception):
    pass


def _time_to_ns(value: str) -> int:
    if value.isdigit():
        return int(value)
    text = value.strip()
    if text.endswith("Z"):
        text = text[:-1] + "+00:00"
    try:
        dt = datetime.fromisoformat(text)
    except ValueError as exc:
        raise VerifyError(f"非法时间参数 {value!r}") from exc
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return int(dt.timestamp() * 1_000_000_000)


def _http_json(url: str) -> dict:
    try:
        with urllib.request.urlopen(url, timeout=30) as response:
            body = response.read().decode("utf-8")
    except urllib.error.HTTPError as exc:
        detail = exc.read().decode("utf-8", errors="replace")[:500]
        raise VerifyError(f"HTTP {exc.code} {url}: {detail}") from exc
    except urllib.error.URLError as exc:
        raise VerifyError(f"请求 Loki 失败 {url}: {exc}") from exc
    try:
        return json.loads(body)
    except json.JSONDecodeError as exc:
        raise VerifyError(f"Loki 返回非 JSON: {exc}") from exc


def query_all_entries(loki_url: str, query: str, start_ns: int, end_ns: int,
                      page_limit: int = 5000) -> list[tuple[int, str]]:
    """用 forward + limit 分页拉取时间窗内的全部条目，避免单次上限假丢失。"""
    entries: list[tuple[int, str]] = []
    start = start_ns
    seen: set[tuple[int, str]] = set()
    for _ in range(MAX_PAGES):
        if start > end_ns:
            break
        params = urllib.parse.urlencode({
            "query": query,
            "start": str(start),
            "end": str(end_ns),
            "limit": str(page_limit),
            "direction": "forward",
        })
        url = f"{loki_url.rstrip('/')}/loki/api/v1/query_range?{params}"
        payload = _http_json(url)
        if payload.get("status") != "success":
            raise VerifyError(f"Loki 查询失败: {payload}")
        result = payload.get("data", {}).get("result", [])
        page: list[tuple[int, str]] = []
        for stream in result:
            for ts_ns, line in stream.get("values", []):
                page.append((int(ts_ns), line))
        if not page:
            break
        page.sort(key=lambda item: item[0])
        new_items = 0
        for item in page:
            if item not in seen:
                seen.add(item)
                entries.append(item)
                new_items += 1
        last_ts = max(item[0] for item in page)
        if new_items == 0:
            if len(page) >= page_limit:
                raise VerifyError(
                    f"Loki 同一时间戳 {last_ts} 的条目超过单页上限 {page_limit}，无法继续分页"
                )
            break
        # Loki 查询结果的时间戳精度可能只到毫秒，同一时间戳可能跨页；
        # 游标必须包含 last_ts 本身，靠 seen 去重，不能 +1。
        if last_ts < start:
            break
        start = last_ts
    else:
        raise VerifyError(f"Loki 分页超过 {MAX_PAGES} 页，停止")
    entries.sort(key=lambda item: item[0])
    return entries


def verify_entries(entries: list[tuple[int, str]], manifest: dict,
                   allow_duplicates: bool, sentinel: str | None = None) -> tuple[int, int]:
    """返回 (matched_lines, duplicates)；按 manifest 校验请求 seq 与 controls。"""
    errors: list[str] = []
    requests = manifest.get("requests", {})
    controls = manifest.get("controls", [])
    request_ids = set(requests)

    per_request: dict[str, list[tuple[int, int]]] = defaultdict(list)
    parsed_count = 0
    for ts_ns, line in entries:
        try:
            obj = json.loads(line)
        except json.JSONDecodeError:
            errors.append(f"Loki 日志正文不是 JSON: {line[:120]!r}")
            continue
        if not isinstance(obj, dict):
            errors.append(f"Loki 日志正文不是 JSON 对象: {line[:120]!r}")
            continue
        parsed_count += 1
        rid = obj.get("request_id")
        if isinstance(rid, str) and rid in request_ids:
            seq = obj.get("seq")
            if not isinstance(seq, int):
                errors.append(f"请求 {rid} 缺少整数 seq: {line[:120]!r}")
                continue
            per_request[rid].append((ts_ns, seq))

    duplicates = 0
    matched_lines = 0
    for rid, expected_seqs in requests.items():
        found = sorted(per_request.get(rid, []))
        matched_lines += len(found)
        if not found:
            errors.append(f"Loki 缺失请求 {rid}")
            continue
        seqs = [seq for _, seq in found]
        expected = list(expected_seqs)
        if allow_duplicates:
            if set(seqs) != set(expected):
                errors.append(f"请求 {rid} Loki seq 集合不符: got {seqs}, want {expected}")
            first_occurrence: list[int] = []
            for seq in seqs:
                if seq not in first_occurrence:
                    first_occurrence.append(seq)
            if first_occurrence != expected:
                errors.append(f"请求 {rid} Loki 首次顺序不符: got {first_occurrence}, want {expected}")
            duplicates += len(seqs) - len(set(seqs))
        else:
            if seqs != expected:
                errors.append(f"请求 {rid} Loki seq 顺序/完整性不符: got {seqs}, want {expected}")

    joined = "\n".join(line for _, line in entries)
    if sentinel and sentinel in joined:
        errors.append(f"Loki 发现无标签哨兵 {sentinel!r}")

    for control in controls:
        marker = control["marker"]
        if marker not in joined:
            errors.append(f"Loki 控制样本缺失: {control['kind']} marker={marker!r}")

    if errors:
        raise VerifyError("; ".join(errors[:20]))
    return matched_lines, duplicates


def check_labels(loki_url: str, start_ns: int, end_ns: int) -> None:
    base = loki_url.rstrip("/")
    labels = _http_json(f"{base}/loki/api/v1/labels?start={start_ns}&end={end_ns}")
    names = set(labels.get("data", []))
    bad = sorted(names - ALLOWED_LABELS)
    if bad:
        raise VerifyError(f"Loki 出现非约定标签: {bad}; 实际 labels={sorted(names)}")
    services = _http_json(f"{base}/loki/api/v1/label/service/values?start={start_ns}&end={end_ns}")
    values = set(services.get("data", []))
    bad_services = sorted(values - ALLOWED_SERVICES)
    if bad_services:
        raise VerifyError(f"Loki service 标签值不在白名单: {bad_services}")


def _parse_app_time(value: object) -> datetime:
    if not isinstance(value, str) or not value:
        raise VerifyError(f"trace 日志缺少合法 time 字段: {value!r}")
    text = value.strip()
    if text.endswith("Z"):
        text = text[:-1] + "+00:00"
    try:
        dt = datetime.fromisoformat(text)
    except ValueError as exc:
        raise VerifyError(f"trace 日志 time 字段格式非法: {value!r}") from exc
    if dt.tzinfo is None:
        raise VerifyError(f"trace 日志 time 字段缺少时区: {value!r}")
    return dt


def verify_trace_query(loki_url: str, trace_id: str, manifest: dict,
                       start_ns: int, end_ns: int, page_limit: int) -> None:
    query = f'{{job="blog"}} | json | request_id="{trace_id}"'
    entries = query_all_entries(loki_url, query, start_ns, end_ns, page_limit)
    rows: list[tuple[int, datetime, int]] = []
    for ts_ns, line in entries:
        obj = json.loads(line)
        if obj.get("request_id") != trace_id:
            raise VerifyError(f"LogQL 查询返回非目标 request_id: {obj.get('request_id')!r}")
        seq = obj.get("seq")
        if not isinstance(seq, int):
            raise VerifyError(f"trace 日志缺少整数 seq: {obj!r}")
        for field in ("level", "msg", "component"):
            if field not in obj:
                raise VerifyError(f"trace 日志缺少字段 {field}: {obj!r}")
        # Loki 存储时间戳按毫秒截断，同一毫秒内返回的 stream 顺序不保证；
        # 用存储时间 + 应用微秒 time 字段还原请求链，再断言 seq 顺序。
        rows.append((ts_ns, _parse_app_time(obj.get("time")), seq))
    rows.sort(key=lambda item: (item[0], item[1]))
    seqs = [seq for _, _, seq in rows]
    expected = list(manifest.get("requests", {}).get(trace_id, []))
    if not expected:
        raise VerifyError(f"manifest 中没有 trace 请求 {trace_id}")
    if seqs != expected:
        raise VerifyError(f"LogQL trace 链不符: got {seqs}, want {expected}")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--loki-url", default="http://127.0.0.1:13100")
    parser.add_argument("--manifest", required=True)
    parser.add_argument("--query", default='{job="blog"}')
    parser.add_argument("--start", default=None, help="RFC3339 或纳秒时间戳；默认 now-1h")
    parser.add_argument("--end", default=None, help="RFC3339 或纳秒时间戳；默认 now+10m")
    parser.add_argument("--limit", type=int, default=5000)
    parser.add_argument("--allow-duplicates", action="store_true")
    parser.add_argument("--check-labels", action="store_true")
    parser.add_argument("--trace-id", default=None, help="额外执行 {job=\"blog\"} | json | request_id=... 查询")
    parser.add_argument("--sentinel", default=None, help="必须不出现在 Loki 的无标签哨兵")
    args = parser.parse_args()

    try:
        manifest = json.loads(Path(args.manifest).read_text(encoding="utf-8"))
        now = datetime.now(timezone.utc)
        start_ns = _time_to_ns(args.start) if args.start else int((now - timedelta(hours=1)).timestamp() * 1e9)
        end_ns = _time_to_ns(args.end) if args.end else int((now + timedelta(minutes=10)).timestamp() * 1e9)
        entries = query_all_entries(args.loki_url, args.query, start_ns, end_ns, args.limit)
        matched_lines, duplicates = verify_entries(entries, manifest, args.allow_duplicates, args.sentinel)
        if args.check_labels:
            check_labels(args.loki_url, start_ns, end_ns)
        if args.trace_id:
            verify_trace_query(args.loki_url, args.trace_id, manifest, start_ns, end_ns, args.limit)
    except (VerifyError, OSError, json.JSONDecodeError) as exc:
        print(f"FAIL: {exc}", file=sys.stderr)
        return 1
    print(
        f"OK: entries={len(entries)} matched_lines={matched_lines} requests={len(manifest.get('requests', {}))} "
        f"duplicates={duplicates} controls={len(manifest.get('controls', []))}"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
