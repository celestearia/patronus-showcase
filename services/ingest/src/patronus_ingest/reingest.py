"""Single-slot re-ingest job supervisor for the admin Document-Cleaner panel.

BUSINESS PURPOSE: let an operator surface newly-described figures (and any re-cleaned documents) without
dropping to a shell — the same `ingest-docs <artifacts>/*.md` re-ingest run by hand, kicked off and observed
from the admin panel. The ingest runs as an ISOLATED subprocess with its own LanceDB connection — exactly
the topology used today — so a re-ingest write never contends with the live worker's retrieval reads. The
subprocess's STDERR progress (`[i/total] …`) is streamed into a cursored ring buffer so the admin console
can render it live (the operator monitors the job in the terminal), while STDOUT (the final JSON summary)
is captured for the counts.

CRITICALITY: HIGH — mutates the corpus. Guarantees:
  - SINGLE-SLOT: at most one re-ingest runs at a time; a second start is rejected, not queued.
  - SERVER-BUILT COMMAND: the argv is assembled here from server paths (glob of the artifacts dir + the
    configured DB). No client input reaches the command line — there is no injection surface.
  - CONTENT-SAFE STATUS: success exposes counts only (docs / chunks / skipped), never document text or the
    db path. The streamed log is the ingest's own progress lines (doc titles may appear) — the operator owns
    the corpus on their own machine; a failure exposes a bounded stderr tail.
"""

from __future__ import annotations

import subprocess
import sys
import threading
import time
from collections.abc import Callable
from pathlib import Path
from typing import Any

# States a job can be in. A fresh supervisor is IDLE; it never queues, so at most one of these is live.
IDLE = "idle"
RUNNING = "running"
DONE = "done"
FAILED = "failed"

# Cap the streamed log so a very chatty run can't grow the buffer without bound; old lines are trimmed and
# the absolute cursor advances, so a client that fell behind simply resumes from the oldest retained line.
LOG_MAX_LINES = 2000

# Injection seam for tests: run a command, calling on_line for each live STDERR line, and return
# (returncode, stdout, stderr). The default spawns the ingest subprocess; tests pass a fake.
Runner = Callable[[list[str], Callable[[str], None]], "tuple[int, str, str]"]
Clock = Callable[[], float]


def _default_runner(
    cmd: list[str], on_line: Callable[[str], None]
) -> tuple[int, str, str]:
    """Spawn the command, stream STDERR line-by-line (the ingest CLI's `[i/total] …` progress) to on_line,
    and capture STDOUT (the final JSON summary). Keeping the streams separate means progress never corrupts
    the summary parse, and neither pipe can deadlock (STDERR is drained by a reader thread)."""
    proc = subprocess.Popen(
        cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, bufsize=1
    )
    err_lines: list[str] = []

    def pump_stderr() -> None:
        assert proc.stderr is not None
        for raw in proc.stderr:
            line = raw.rstrip("\n")
            err_lines.append(line)
            on_line(line)

    reader = threading.Thread(target=pump_stderr, daemon=True)
    reader.start()
    assert proc.stdout is not None
    stdout = (
        proc.stdout.read()
    )  # the final JSON block (small); blocks until the child closes stdout
    reader.join(timeout=5)
    proc.wait()
    return proc.returncode, stdout, "\n".join(err_lines)


def _parse_counts(stdout: str) -> dict[str, int] | None:
    """Pull the ingest result counts out of the child's STDOUT (which carries only `json.dumps(result)` —
    docs/chunks/skipped/dim/db). Keep the three counts, DROP the db path. Robust to any stray text: parse
    from the first `{` to the last `}`."""
    import json

    start, end = stdout.find("{"), stdout.rfind("}")
    if start < 0 or end <= start:
        return None
    try:
        data = json.loads(stdout[start : end + 1])
    except json.JSONDecodeError:
        return None
    if not isinstance(data, dict):
        return None
    return {
        k: int(data[k])
        for k in ("docs", "chunks", "skipped")
        if isinstance(data.get(k), int)
    }


def _tail(text: str, limit: int = 400) -> str:
    """Last `limit` characters of a diagnostic stream, trimmed — bounds what a failure surfaces."""
    stripped = (text or "").strip()
    return stripped[-limit:] if len(stripped) > limit else stripped


class ReingestJob:
    """Supervises at most one re-ingest subprocess. Thread-safe: `start`, `status`, and `logs_since` may be
    called concurrently from many HTTP handler threads; the single lock guards every state transition and
    the streamed log buffer."""

    def __init__(
        self,
        artifacts_dir: Path | str,
        db_path: str,
        *,
        python_exe: str | None = None,
        runner: Runner | None = None,
        clock: Clock | None = None,
    ) -> None:
        self._artifacts = Path(artifacts_dir)
        self._db = db_path
        self._python = python_exe or sys.executable
        self._runner = runner or _default_runner
        self._clock = clock or time.time
        self._lock = threading.Lock()
        self._state = IDLE
        self._started_at: float | None = None
        self._finished_at: float | None = None
        self._returncode: int | None = None
        self._result: dict[str, int] | None = None
        self._error: str | None = None
        self._log: list[str] = []  # recent streamed progress lines (bounded)
        self._log_base = (
            0  # absolute index of self._log[0] (advances as old lines are trimmed)
        )

    def start(self) -> tuple[bool, str]:
        """Kick off a re-ingest. Returns (started, reason). Rejects — without disturbing a live job — when
        one is already RUNNING (single-slot) or the artifacts dir holds no cleaned `.md` files."""
        md = sorted(str(p) for p in self._artifacts.glob("*.md"))
        if not md:
            return False, "no cleaned documents to ingest"
        with self._lock:
            if self._state == RUNNING:
                return False, "a re-ingest is already running"
            self._state = RUNNING
            self._started_at = self._clock()
            self._finished_at = None
            self._returncode = None
            self._result = None
            self._error = None
            self._log = []
            self._log_base = 0
        cmd = [
            self._python,
            "-m",
            "patronus_ingest",
            "ingest-docs",
            *md,
            "--db",
            self._db,
        ]
        threading.Thread(target=self._run, args=(cmd,), daemon=True).start()
        return True, "started"

    def _append_log(self, line: str) -> None:
        with self._lock:
            self._log.append(line)
            if len(self._log) > LOG_MAX_LINES:
                drop = len(self._log) - LOG_MAX_LINES
                del self._log[:drop]
                self._log_base += drop

    def _run(self, cmd: list[str]) -> None:
        returncode, result, error = 1, None, None
        try:
            returncode, stdout, stderr = self._runner(cmd, self._append_log)
            if returncode == 0:
                result = _parse_counts(stdout or "")
            else:
                error = _tail(stderr or stdout or "")
        except Exception as exc:  # noqa: BLE001 — record any spawn/OS failure as a failed job, never crash the worker
            error = _tail(str(exc))
        with self._lock:
            self._returncode = returncode
            self._result = result
            self._error = error
            self._finished_at = self._clock()
            self._state = DONE if returncode == 0 else FAILED

    def status(self) -> dict[str, Any]:
        """Content-safe snapshot of the current/last job for the admin panel."""
        with self._lock:
            snap: dict[str, Any] = {
                "state": self._state,
                "started_at": self._started_at,
                "finished_at": self._finished_at,
                "returncode": self._returncode,
            }
            if self._result is not None:
                snap["result"] = dict(self._result)
            if self._error:
                snap["error"] = self._error
            return snap

    def logs_since(self, cursor: int) -> dict[str, Any]:
        """The streamed progress lines with absolute index >= cursor, plus the new cursor (total lines
        emitted). A client polls with its last cursor to render only what's new. A cursor older than the
        retained window resumes from the oldest retained line rather than erroring."""
        with self._lock:
            total = self._log_base + len(self._log)
            start = max(cursor, self._log_base)
            offset = start - self._log_base
            lines = self._log[offset:] if 0 <= offset <= len(self._log) else []
            return {"lines": list(lines), "cursor": total}
