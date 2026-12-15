#!/usr/bin/env python3
"""Verify Kafka export from kafka-console-consumer against a drill manifest.

Input lines are expected to look like:
    Partition:0|trace-123|{"request_id":"trace-123","seq":1,...}
or with a null key:
    Partition:2|null|{"parse_error":true,...}
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from collections import defaultdict
from dataclasses import dataclass
from pathlib import Path

REQUEST_ID_RE = re.compile(r"^[A-Za-z0-9._-]{1,64}$")
LINE_RE = re.compile(r"^Partition:(\d+)\|([^|]*)\|(.*)$")


class VerifyError(Exception):
    pass


@dataclass
class Record:
    partition: int
    key: str | None
    raw_value: str
    value: dict


def load_manifest(path: str) -> dict:
    try:
        return json.loads(Path(path).read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise VerifyError(f"读取 manifest 失败: {exc}") from exc


def parse_export(path: str) -> list[Record]:
    text = sys.stdin.read() if path == "-" else Path(path).read_text(encoding="utf-8")
    records: list[Record] = []
    errors: list[str] = []
    for lineno, line in enumerate(text.splitlines(), 1):
        if not line.strip():
            continue
        if line.startswith("Processed a total of "):
            continue
        match = LINE_RE.match(line)
        if not match:
            errors.append(f"line {lineno}: unexpected export line: {line[:120]!r}")
            continue
        partition = int(match.group(1))
        key_text = match.group(2)
        key = None if key_text in ("", "null") else key_text
        raw_value = match.group(3)
        try:
            value = json.loads(raw_value)
        except json.JSONDecodeError as exc:
            errors.append(f"line {lineno}: value is not valid JSON: {exc}")
            continue
        if not isinstance(value, dict):
            errors.append(f"line {lineno}: value JSON is not an object")
            continue
        records.append(Record(partition=partition, key=key, raw_value=raw_value, value=value))
    if errors:
        raise VerifyError("; ".join(errors[:10]))
    return records


def verify(records: list[Record], manifest: dict, sentinel: str | None,
           min_partitions: int, allow_duplicates: bool, batch_total: bool) -> dict:
    errors: list[str] = []
    requests = manifest.get("requests", {})
    controls = manifest.get("controls", [])
    request_ids = set(requests)

    for record in records:
        value = record.value
        raw_request_id = value.get("request_id")
        if record.key is not None and not REQUEST_ID_RE.match(record.key):
            errors.append(f"partition {record.partition}: 非法 Kafka key {record.key!r}")
        if raw_request_id is not None:
            if not isinstance(raw_request_id, str) or not REQUEST_ID_RE.match(raw_request_id):
                errors.append(f"partition {record.partition}: value 保留非法 request_id {raw_request_id!r}")
            elif record.key != raw_request_id:
                errors.append(
                    f"partition {record.partition}: key={record.key!r} 与 value.request_id={raw_request_id!r} 不一致"
                )
        elif record.key is not None:
            errors.append(
                f"partition {record.partition}: 无 request_id/非法 ID 的日志不应有 key，实际 key={record.key!r}"
            )
        if sentinel and (sentinel in record.raw_value or (record.key and sentinel in record.key)):
            errors.append(f"partition {record.partition}: 发现无标签哨兵 {sentinel!r}")

    by_request: dict[str, list[Record]] = defaultdict(list)
    for record in records:
        rid = record.value.get("request_id")
        if isinstance(rid, str) and rid in request_ids:
            by_request[rid].append(record)

    duplicate_count = 0
    matched_lines = 0
    for rid, expected_seqs in requests.items():
        found = by_request.get(rid, [])
        if not found:
            errors.append(f"缺失请求 {rid} 的全部日志")
            continue
        partitions = {r.partition for r in found}
        if len(partitions) != 1:
            errors.append(f"请求 {rid} 出现在多个分区: {sorted(partitions)}")
        seqs: list[int] = []
        for r in found:
            seq = r.value.get("seq")
            if not isinstance(seq, int):
                errors.append(f"请求 {rid} 的日志缺少整数 seq: {r.raw_value[:120]!r}")
                continue
            seqs.append(seq)
        expected = list(expected_seqs)
        matched_lines += len(found)
        if allow_duplicates:
            if set(seqs) != set(expected):
                errors.append(f"请求 {rid} seq 集合不符: got {seqs}, want {expected}")
            first_occurrence: list[int] = []
            for seq in seqs:
                if seq not in first_occurrence:
                    first_occurrence.append(seq)
            if first_occurrence != expected:
                errors.append(f"请求 {rid} 首次出现顺序不符: got {first_occurrence}, want {expected}")
            duplicate_count += len(seqs) - len(set(seqs))
        else:
            if seqs != expected:
                errors.append(f"请求 {rid} seq 顺序/完整性不符: got {seqs}, want {expected}")
        # 同一请求的日志 key 必须是该 request_id。
        for r in found:
            if r.key != rid:
                errors.append(f"请求 {rid} 的日志 key 为 {r.key!r}")

    for control in controls:
        marker = control["marker"]
        matching = [r for r in records if marker in r.raw_value]
        if not matching:
            errors.append(f"控制样本缺失: {control['kind']} marker={marker!r}")
            continue
        if control.get("expect_key"):
            if all(r.key is None for r in matching):
                errors.append(f"控制样本 {control['kind']} 应有有效 key，实际全为 null")
        else:
            bad_keys = [r.key for r in matching if r.key is not None]
            if bad_keys:
                errors.append(f"控制样本 {control['kind']} 不应有 key，实际 {bad_keys}")

    if min_partitions > 0:
        used = {r.partition for rid in request_ids for r in by_request.get(rid, [])}
        if len(used) < min_partitions:
            errors.append(f"manifest 请求只分布到 {len(used)} 个分区（{sorted(used)}），要求至少 {min_partitions}")

    batch_actual = None
    if batch_total:
        batch_id = manifest.get("batch_id")
        batch_actual = sum(1 for r in records if r.value.get("batch_id") == batch_id)
        if batch_actual != manifest["expected_total"]:
            errors.append(
                f"batch_id={batch_id!r} 实际记录数 {batch_actual} != manifest.expected_total {manifest['expected_total']}"
            )

    if errors:
        raise VerifyError("; ".join(errors[:20]))
    return {
        "records": len(records),
        "matched_lines": matched_lines,
        "requests": len(requests),
        "controls": len(controls),
        "duplicates": duplicate_count,
        "partitions": len({r.partition for rid in request_ids for r in by_request.get(rid, [])}),
        "batch_actual": batch_actual,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--export", required=True, help="kafka-console-consumer 输出文件，- 表示 stdin")
    parser.add_argument("--manifest", required=True)
    parser.add_argument("--sentinel", default=None, help="必须不出现在任何记录中的无标签哨兵")
    parser.add_argument("--min-partitions", type=int, default=0)
    parser.add_argument("--allow-duplicates", action="store_true")
    parser.add_argument("--batch-total", action="store_true", help="按 batch_id 统计并严格比对 expected_total")
    args = parser.parse_args()

    try:
        manifest = load_manifest(args.manifest)
        records = parse_export(args.export)
        summary = verify(records, manifest, args.sentinel, args.min_partitions,
                         args.allow_duplicates, args.batch_total)
    except VerifyError as exc:
        print(f"FAIL: {exc}", file=sys.stderr)
        return 1
    print(
        "OK: records={records} matched_lines={matched_lines} requests={requests} "
        "controls={controls} duplicates={duplicates} partitions={partitions}"
        .format(**summary)
        + (f" batch_actual={summary['batch_actual']}" if summary["batch_actual"] is not None else "")
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
