#!/usr/bin/env python3
"""Offline tests for the stdout log generator (no Docker required)."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path

GENERATOR = Path(__file__).with_name("generate_logs.py")


class GeneratorTest(unittest.TestCase):
    def run_gen(self, env: dict[str, str]) -> tuple[list[str], dict, str]:
        with tempfile.TemporaryDirectory() as tmp:
            manifest_path = Path(tmp) / "manifest.json"
            run_env = os.environ.copy()
            run_env.update(env)
            run_env["MANIFEST_PATH"] = str(manifest_path)
            run_env.setdefault("HOLD_SECONDS", "0")
            proc = subprocess.run(
                [sys.executable, str(GENERATOR)],
                env=run_env,
                cwd=tmp,
                text=True,
                capture_output=True,
                check=False,
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            lines = proc.stdout.splitlines()
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            return lines, manifest, proc.stderr

    def test_fixture_controls_and_manifest(self) -> None:
        lines, manifest, _ = self.run_gen({"MODE": "fixture"})
        self.assertEqual(len(lines), manifest["expected_total"])
        self.assertEqual(manifest["mode"], "fixture")
        self.assertEqual(manifest["requests"]["trace-123"], [1, 2, 3, 4])

        parsed = []
        raw_controls = []
        for line in lines:
            try:
                parsed.append(json.loads(line))
            except json.JSONDecodeError:
                raw_controls.append(line)
        self.assertEqual(len(raw_controls), 2)
        self.assertIn("control-non-json", "\n".join(raw_controls))
        self.assertIn("control-malformed-json", "\n".join(raw_controls))

        trace = [obj for obj in parsed if obj.get("request_id") == "trace-123"]
        self.assertEqual([obj["seq"] for obj in trace], [1, 2, 3, 4])
        self.assertEqual(len({obj["time"] for obj in trace}), 4)

        markers = "\n".join(lines)
        for control in manifest["controls"]:
            self.assertIn(control["marker"], markers, control)
        # 缺失/空/非法 request_id 的合法 JSON 控制样本必须存在且没有合法 ID。
        missing = [obj for obj in parsed if obj.get("msg") == "control-missing-request-id"]
        self.assertEqual(len(missing), 1)
        self.assertNotIn("request_id", missing[0])
        empty = [obj for obj in parsed if obj.get("msg") == "control-empty-request-id"]
        self.assertEqual(empty[0]["request_id"], "")
        bad_space = [obj for obj in parsed if obj.get("msg") == "control-invalid-request-id-space"]
        self.assertEqual(bad_space[0]["request_id"], "bad id with space")
        bad_long = [obj for obj in parsed if obj.get("msg") == "control-invalid-request-id-long"]
        self.assertEqual(len(bad_long[0]["request_id"]), 65)
        self.assertNotIn("time", [obj for obj in parsed if obj.get("msg") == "control-missing-time"][0])

    def test_batch_concurrent_lines_and_manifest(self) -> None:
        env = {
            "MODE": "batch",
            "BATCH_ID": "unit",
            "REQUESTS": "24",
            "LINES_PER_REQUEST": "4",
            "CONCURRENCY": "6",
        }
        lines, manifest, _ = self.run_gen(env)
        self.assertEqual(len(lines), 96)
        self.assertEqual(manifest["expected_total"], 96)
        self.assertEqual(manifest["mode"], "batch")
        self.assertEqual(len(manifest["requests"]), 24)

        by_request: dict[str, list[int]] = {}
        times: list[str] = []
        for line in lines:
            obj = json.loads(line)  # 任意半行/损坏都会失败
            by_request.setdefault(obj["request_id"], []).append(obj["seq"])
            self.assertEqual(obj["batch_id"], "unit")
            times.append(obj["time"])
        self.assertEqual(len(times), len(set(times)))
        self.assertEqual(sorted(by_request), sorted(manifest["requests"]))
        for request_id, seqs in manifest["requests"].items():
            self.assertEqual(by_request[request_id], seqs)

    def test_invalid_mode_and_batch_id_fail(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            for extra in ({"MODE": "nope"}, {"MODE": "batch", "BATCH_ID": "bad id"}):
                env = os.environ.copy()
                env.update({"HOLD_SECONDS": "0", "MANIFEST_PATH": str(Path(tmp) / "m.json")})
                env.update(extra)
                proc = subprocess.run([sys.executable, str(GENERATOR)], env=env, text=True, capture_output=True)
                self.assertNotEqual(proc.returncode, 0, extra)

    def test_release_file_unblocks_generator_and_clears_stale_marker(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            manifest_path = Path(tmp) / "manifest.json"
            release_path = Path(tmp) / "manifest.json.release"
            release_path.write_text("stale\n", encoding="utf-8")
            env = os.environ.copy()
            env.update({
                "MODE": "fixture",
                "HOLD_SECONDS": "0",
                "MANIFEST_PATH": str(manifest_path),
                "RELEASE_PATH": str(release_path),
                "RELEASE_TIMEOUT_SECONDS": "10",
            })
            proc = subprocess.Popen(
                [sys.executable, str(GENERATOR)],
                env=env,
                cwd=tmp,
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
            )
            try:
                deadline = time.monotonic() + 5
                while not manifest_path.exists():
                    if proc.poll() is not None:
                        self.fail("generator exited before writing manifest")
                    if time.monotonic() > deadline:
                        self.fail("manifest not written in time")
                    time.sleep(0.02)
                # 启动时清除了遗留 release 标记，必须等到新的 touch 才退出。
                self.assertFalse(release_path.exists())
                self.assertIsNone(proc.poll())
                release_path.touch()
                stdout, stderr = proc.communicate(timeout=5)
            finally:
                if proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=5)
            self.assertEqual(proc.returncode, 0, stderr)
            lines = stdout.splitlines()
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            self.assertEqual(len(lines), manifest["expected_total"])
            self.assertIn("generated mode=fixture", stderr)

    def test_release_timeout_returns_nonzero(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            manifest_path = Path(tmp) / "manifest.json"
            env = os.environ.copy()
            env.update({
                "MODE": "fixture",
                "HOLD_SECONDS": "0",
                "MANIFEST_PATH": str(manifest_path),
                "RELEASE_PATH": str(Path(tmp) / "missing.release"),
                "RELEASE_TIMEOUT_SECONDS": "0.2",
            })
            proc = subprocess.run(
                [sys.executable, str(GENERATOR)],
                env=env,
                cwd=tmp,
                text=True,
                capture_output=True,
                timeout=5,
            )
            self.assertEqual(proc.returncode, 3, proc.stderr)
            self.assertIn("timed out", proc.stderr)
            # 超时前仍应写完 manifest 与 stdout。
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            self.assertEqual(len(proc.stdout.splitlines()), manifest["expected_total"])


if __name__ == "__main__":
    unittest.main()
