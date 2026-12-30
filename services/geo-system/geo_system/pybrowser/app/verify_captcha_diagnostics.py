"""本地离线验证验证码诊断链路；不访问外网、不提交真实验证码。"""

from __future__ import annotations

import argparse
import json
import tempfile
from pathlib import Path

from .metric_devtest import _dump_failure_bundle
from .prober.failure_debug import FailureRecorder


class _Context:
    async def cookies(self):
        return []


class _Page:
    context = _Context()
    frames = []

    def on(self, event, handler):
        return None

    async def content(self):
        return "<html><body>offline verification</body></html>"

    async def evaluate(self, script):
        return {}

    async def query_selector(self, selector):
        return None


async def run(out_arg: str) -> int:
    out = Path(out_arg) if out_arg else Path(tempfile.mkdtemp(prefix="captcha-diagnostics-"))
    out.mkdir(parents=True, exist_ok=True)
    trace = {
        "phase": "submit",
        "reason": "submit_still_disabled",
        "criterion": "存在于古代的生物",
        "shot_source": "grid",
        "model_cells": [1, 5],
        "drag_attempts": [
            {
                "order": 1,
                "cell": 1,
                "drop_before": {"child_count": 0},
                "drop_after": {"child_count": 1},
                "submit_after": {"enabled": False},
            },
            {
                "order": 2,
                "cell": 5,
                "drop_before": {"child_count": 1},
                "drop_after": {"child_count": 2},
                "submit_after": {"enabled": False},
            },
        ],
        "submit": {"found": True, "enabled": False, "clicked": False},
        "vision_input_png": b"offline-input",
        "before_drag_png": b"offline-before",
        "drag_01_png": b"offline-drag-1",
        "drag_02_png": b"offline-drag-2",
        "after_drag_png": b"offline-after",
    }
    recorder = FailureRecorder(_Page())
    bundle = await recorder.build_bundle_b64(
        platform_code="doubao",
        question="offline verification",
        error_code="captcha",
        detail="offline diagnostic fixture",
        vision_trace=trace,
    )
    count = _dump_failure_bundle(bundle, out)
    attempt_path = out / "failure-debug" / "vision_attempt.json"
    attempt = json.loads(attempt_path.read_text(encoding="utf-8"))
    evidence = {
        "output": str(out),
        "bundle_entries": count,
        "phase": attempt.get("phase"),
        "reason": attempt.get("reason"),
        "model_cells": attempt.get("model_cells"),
        "drag_attempts": len(attempt.get("drag_attempts") or []),
        "submit": attempt.get("submit"),
        "artifacts": sorted(p.name for p in (out / "failure-debug").glob("vision_*")),
    }
    print(json.dumps(evidence, ensure_ascii=False, indent=2))
    return 0


def main() -> None:
    parser = argparse.ArgumentParser(prog="python -m app.verify_captcha_diagnostics")
    parser.add_argument("--out", default="", help="验证产物目录；空则用临时目录")
    args = parser.parse_args()
    import asyncio

    raise SystemExit(asyncio.run(run(args.out)))


if __name__ == "__main__":
    main()
