"""Adversarial tests for the re-ingest job supervisor (reingest.py).

The supervisor spawns a subprocess in production; every test here injects a fake `runner`, so nothing
touches Ollama/LanceDB or the shell. They probe the invariants that matter: single-slot (never two jobs at
once, even under concurrent starts), content-safe status (counts only, db path dropped), failure capture
(non-zero exit + runner exception), live progress streaming (cursored log), and re-runnability.
"""

from __future__ import annotations

import threading

import pytest
from patronus_ingest.reingest import (
    DONE,
    FAILED,
    IDLE,
    LOG_MAX_LINES,
    RUNNING,
    ReingestJob,
    _parse_counts,
)

OK_STDOUT = (
    '{"docs": 3, "chunks": 12, "skipped": 1, "dim": 1024, "db": "/data/x.lance"}'
)


def _artifacts(tmp_path, names=("a.md", "b.md")):
    """A cleaned-artifacts dir holding some .md files (+ noise that must be ignored)."""
    for n in names:
        (tmp_path / n).write_text("# doc\n", encoding="utf-8")
    (tmp_path / "notes.txt").write_text("ignore me", encoding="utf-8")
    (tmp_path / ".vision_cache.json").write_text("{}", encoding="utf-8")
    return tmp_path


# A runner has signature (cmd, on_line) -> (returncode, stdout, stderr); on_line streams STDERR progress.
def _ok_runner(cmd, on_line):
    on_line("[1/2] doc a")
    on_line("[2/2] doc b")
    return 0, OK_STDOUT, ""


def _await(predicate, timeout=5.0):
    ev = threading.Event()
    for _ in range(int(timeout * 200)):
        if predicate():
            return
        ev.wait(0.005)
    raise AssertionError("condition not met in time")


def _await_state(job, state, timeout=5.0):
    _await(lambda: job.status()["state"] == state, timeout)


def test_start_rejected_when_no_markdown(tmp_path):
    job = ReingestJob(
        tmp_path, "/data/x.lance", runner=_ok_runner
    )  # empty dir — no .md
    started, reason = job.start()
    assert started is False
    assert "no cleaned documents" in reason
    assert job.status()["state"] == IDLE


def test_success_exposes_counts_and_never_the_db_path(tmp_path):
    captured = {}

    def runner(cmd, on_line):
        captured["cmd"] = cmd
        return _ok_runner(cmd, on_line)

    job = ReingestJob(_artifacts(tmp_path), "/data/secret.lance", runner=runner)
    assert job.start() == (True, "started")
    _await_state(job, DONE)

    snap = job.status()
    assert snap["state"] == DONE and snap["returncode"] == 0
    assert snap["result"] == {"docs": 3, "chunks": 12, "skipped": 1}  # dim + db dropped
    assert "db" not in snap["result"]
    assert "/data/secret.lance" not in str(snap.get("result"))
    assert captured["cmd"][-2:] == ["--db", "/data/secret.lance"]
    assert sum(1 for a in captured["cmd"] if a.endswith(".md")) == 2


def test_nonzero_exit_marks_failed_with_bounded_error(tmp_path):
    def runner(cmd, on_line):
        return 2, "", "boom " * 500

    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=runner)
    job.start()
    _await_state(job, FAILED)
    snap = job.status()
    assert snap["state"] == FAILED and snap["returncode"] == 2
    assert "result" not in snap
    assert 0 < len(snap["error"]) <= 400  # bounded tail, not the whole 2500-char stream


def test_runner_exception_is_a_failed_job_not_a_crash(tmp_path):
    def runner(cmd, on_line):
        raise OSError("no such executable")

    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=runner)
    job.start()
    _await_state(job, FAILED)
    assert "no such executable" in job.status()["error"]


def test_single_slot_rejects_a_concurrent_start(tmp_path):
    gate = threading.Event()
    launches = []

    def blocking_runner(cmd, on_line):
        launches.append(cmd)
        gate.wait(5)
        return 0, OK_STDOUT, ""

    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=blocking_runner)
    assert job.start()[0] is True
    assert job.status()["state"] == RUNNING
    started, reason = job.start()
    assert started is False and "already running" in reason
    gate.set()
    _await_state(job, DONE)
    assert len(launches) == 1


def test_many_threads_start_at_once_launch_exactly_one(tmp_path):
    gate = threading.Event()
    launches = []
    lock = threading.Lock()

    def blocking_runner(cmd, on_line):
        with lock:
            launches.append(cmd)
        gate.wait(5)
        return 0, OK_STDOUT, ""

    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=blocking_runner)
    wins = []
    barrier = threading.Barrier(12)

    def racer():
        barrier.wait()
        if job.start()[0]:
            wins.append(1)

    threads = [threading.Thread(target=racer) for _ in range(12)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()

    assert sum(wins) == 1
    gate.set()
    _await_state(job, DONE)
    assert len(launches) == 1


def test_job_is_runnable_again_after_completion(tmp_path):
    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=_ok_runner)
    job.start()
    _await_state(job, DONE)
    started, _ = job.start()
    assert started is True
    _await_state(job, DONE)


def test_status_result_is_a_defensive_copy(tmp_path):
    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=_ok_runner)
    job.start()
    _await_state(job, DONE)
    snap = job.status()
    snap["result"]["docs"] = -999
    assert job.status()["result"]["docs"] == 3


def test_streams_progress_lines_while_running(tmp_path):
    gate = threading.Event()

    def runner(cmd, on_line):
        on_line("[1/3] doc a")
        on_line("[2/3] doc b")
        gate.wait(5)
        on_line("[3/3] doc c")
        return 0, '{"docs": 3, "chunks": 9, "skipped": 0}', ""

    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=runner)
    job.start()
    _await(
        lambda: job.logs_since(0)["cursor"] >= 2
    )  # first two lines stream while RUNNING
    first = job.logs_since(0)
    assert first["lines"][:2] == ["[1/3] doc a", "[2/3] doc b"]
    assert first["cursor"] == 2
    assert job.logs_since(2)["lines"] == []  # cursored: nothing new yet

    gate.set()
    _await_state(job, DONE)
    tail = job.logs_since(2)
    assert tail["lines"] == ["[3/3] doc c"]
    assert tail["cursor"] == 3


def test_logs_since_trims_old_lines_and_resumes(tmp_path):
    def runner(cmd, on_line):
        for i in range(LOG_MAX_LINES + 50):
            on_line(f"line {i}")
        return 0, '{"docs": 1, "chunks": 1, "skipped": 0}', ""

    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=runner)
    job.start()
    _await_state(job, DONE)
    snap = job.logs_since(0)
    assert snap["cursor"] == LOG_MAX_LINES + 50  # total emitted (absolute)
    assert len(snap["lines"]) == LOG_MAX_LINES  # only the retained window
    assert snap["lines"][-1] == f"line {LOG_MAX_LINES + 49}"
    assert (
        snap["lines"][0] == "line 50"
    )  # a stale cursor resumes from the oldest retained line


def test_log_resets_on_each_run(tmp_path):
    def runner(cmd, on_line):
        on_line("run marker")
        return 0, '{"docs": 1, "chunks": 1, "skipped": 0}', ""

    job = ReingestJob(_artifacts(tmp_path), "/data/x.lance", runner=runner)
    job.start()
    _await_state(job, DONE)
    assert job.logs_since(0)["cursor"] == 1
    job.start()  # a new run resets the log + cursor
    _await_state(job, DONE)
    assert job.logs_since(0) == {"lines": ["run marker"], "cursor": 1}


@pytest.mark.parametrize(
    "stdout,expected",
    [
        (
            '{"docs": 1, "chunks": 2, "skipped": 0}',
            {"docs": 1, "chunks": 2, "skipped": 0},
        ),
        (
            'progress...\nlog line\n{"docs": 5, "chunks": 9, "skipped": 4, "db": "/x"}\n',
            {"docs": 5, "chunks": 9, "skipped": 4},
        ),
        ("no json here", None),
        ("", None),
        ('{"docs": "oops"}', {}),
    ],
)
def test_parse_counts_is_robust_to_noise(stdout, expected):
    assert _parse_counts(stdout) == expected
