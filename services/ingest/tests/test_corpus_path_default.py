"""The default LanceDB path is deterministic, wherever the process is started from.

BUSINESS PURPOSE: LANCE_DB had three different defaults (the Makefile, the code, and compose). The code
default was "/data/patronus.lance" -- the CONTAINER path, which only ever applies on a host, where it
does not exist. Replacing it with a CWD-relative path would be worse: lancedb.connect CREATES a missing
directory, so running the module from the wrong place would silently build a second, empty corpus rather
than fail. The default is therefore derived from the package's own location.
CRITICALITY: MED -- a silently empty corpus answers nothing and looks like a retrieval bug.
"""

from __future__ import annotations

import os
import pathlib

from patronus_ingest import store

REPO = pathlib.Path(__file__).resolve().parents[3]


def test_the_default_is_absolute():
    """An absolute path is the whole point: a relative one would resolve against the CWD."""
    assert os.path.isabs(store.DEFAULT_DB_PATH), (
        f"DEFAULT_DB_PATH must be absolute so the CWD cannot change it; got {store.DEFAULT_DB_PATH!r}"
    )


def test_the_default_points_at_the_ingest_service_data_dir():
    assert (
        pathlib.Path(store.DEFAULT_DB_PATH)
        == REPO / "services" / "ingest" / "data" / "patronus.lance"
    )


def test_the_default_resolves_to_the_same_store_from_any_working_directory(
    tmp_path, monkeypatch
):
    """The property that actually matters, and it must be tested by RESOLVING the path.

    An earlier version of this test compared the raw constant after an importlib.reload from a different
    CWD -- which a relative string literal passes trivially, because the string is the same string; only
    its RESOLUTION moves. Resolving is what distinguishes "/abs/path" from "services/ingest/data/...".
    """
    import importlib

    before = pathlib.Path(store.DEFAULT_DB_PATH).resolve()
    monkeypatch.chdir(tmp_path)
    after = pathlib.Path(importlib.reload(store).DEFAULT_DB_PATH).resolve()
    assert after == before, (
        f"the default store moved with the working directory ({before} -> {after}), so the module would "
        "connect to a different corpus depending on where it was launched -- and lancedb.connect would "
        "CREATE the wrong one rather than fail"
    )


def test_the_makefile_agrees_with_the_code_default():
    """The third of the three former defaults. The Makefile passes LANCE_DB explicitly, so a
    disagreement would send `make` and a direct invocation to different corpora."""
    makefile = (REPO / "Makefile").read_text()
    lines = [line for line in makefile.splitlines() if line.startswith("LANCE_DB")]
    assert len(lines) == 1, (
        f"expected exactly one LANCE_DB assignment in the Makefile, found {lines}"
    )
    # The Makefile spells it $(INGEST)/data/patronus.lance, relative to the repo root it runs from.
    assert lines[0].split("=", 1)[1].strip() == "$(INGEST)/data/patronus.lance"
    assert (
        pathlib.Path(store.DEFAULT_DB_PATH)
        == REPO / "services" / "ingest" / "data" / "patronus.lance"
    )
