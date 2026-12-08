"""Go/Python/build parity for the embedding model -- the one value that MUST agree everywhere.

BUSINESS PURPOSE: the embedding model decides which latent space the corpus lives in. The gateway
refuses a snapshot whose stamp disagrees with its own config, but nothing checked that the places which
BUILD a corpus agree with it -- so docker-compose pinned bge-m3 while the Makefile and gateway used
qwen3, and a non-Makefile ingest silently wrote the wrong latent space (spike_29 s9.8).
CRITICALITY: HIGH. Every regex here asserts it matched EXACTLY the expected number of times: a parity
test that quietly passes once its anchor disappears is worse than no test at all.
"""

from __future__ import annotations

import pathlib
import re

REPO = pathlib.Path(__file__).resolve().parents[3]
CANONICAL = "qwen3-embedding:0.6b"


def _find_all(path: pathlib.Path, pattern: str, want: int) -> list[str]:
    """Return every capture group 1 for pattern in path, asserting the match count."""
    assert path.is_file(), f"parity anchor file is missing: {path}"
    found = re.findall(pattern, path.read_text(), re.MULTILINE)
    assert len(found) == want, (
        f"{path.relative_to(REPO)}: pattern {pattern!r} matched {len(found)} times, expected {want}. "
        "The anchor moved -- re-point this parity test rather than deleting it."
    )
    return found


def test_the_makefile_declares_the_canonical_embed_model():
    # The Makefile warns that `?=` takes the FIRST assignment, so a second EMBED_MODEL line is DEAD --
    # which is exactly how a stale bge-m3 line once won. Asserting exactly one match guards that too.
    (value,) = _find_all(REPO / "Makefile", r"^EMBED_MODEL \?= (.+)$", want=1)
    assert value.strip() == CANONICAL


def test_the_gateway_config_default_matches():
    (value,) = _find_all(
        REPO / "pkg" / "config" / "config.go",
        r'GoRAGEmbedModel:\s*"([^"]+)"',
        want=1,
    )
    assert value == CANONICAL


def test_docker_compose_matches_for_every_service():
    values = _find_all(
        REPO / "services" / "ingest" / "docker-compose.yml",
        r"EMBED_MODEL=\$\{EMBED_MODEL:-([^}]+)\}",
        want=2,  # the ingest service and the chat service
    )
    assert set(values) == {CANONICAL}, (
        f"compose services disagree on the embedder: {values}"
    )


def test_the_python_embedder_has_no_hardcoded_default():
    """The fail-closed half of parity: agreement is worthless if an unset env var silently supplies a
    fourth value. The default must be EMPTY so the embedder refuses instead of guessing."""
    (default,) = _find_all(
        REPO / "services" / "ingest" / "src" / "patronus_ingest" / "embed.py",
        r'EMBED_MODEL = os\.environ\.get\("EMBED_MODEL", "([^"]*)"\)',
        want=1,
    )
    assert default == "", (
        f"embed.py defaults EMBED_MODEL to {default!r}; it must be empty so a missing env var fails "
        "closed rather than embedding into the wrong latent space"
    )


def test_the_go_ingest_cli_has_no_hardcoded_default():
    (default,) = _find_all(
        REPO / "cmd" / "ingest" / "main.go",
        r'config\.StringFromEnv\("EMBED_MODEL", "([^"]*)"\)',
        want=1,
    )
    assert default == "", (
        f"cmd/ingest defaults --embed-model to {default!r}; it must be empty so the flag is required"
    )


def test_no_source_file_still_defaults_to_bge_m3():
    """Direct sweep for the specific regression: bge-m3 as a QUOTED STRING LITERAL in production source.

    A quoted literal is what a default looks like in both languages (os.environ.get(..., "bge-m3"),
    model = "bge-m3", StringFromEnv(..., "bge-m3")). Comment lines are skipped: a default can never live
    on one, and explaining the old behaviour is legitimate and often necessary -- a rule that forbade
    that would be tripped over and then weakened. Spikes and Docs are frozen records and excluded;
    editing them would falsify the record.
    """
    offenders: list[str] = []
    candidates = [REPO / "Makefile"]
    for root in (REPO / "pkg", REPO / "cmd", REPO / "services" / "ingest" / "src"):
        for suffix in ("*.go", "*.py"):
            candidates.extend(sorted(root.rglob(suffix)))
    for path in candidates:
        if not path.is_file() or "_test" in path.name or path.name.startswith("test_"):
            continue
        for number, line in enumerate(path.read_text().splitlines(), start=1):
            stripped = line.lstrip()
            if stripped.startswith(("//", "#")):
                continue  # prose about the old default, not a default
            if re.search(r"""['"]bge-m3['"]""", line):
                offenders.append(f"{path.relative_to(REPO)}:{number}: {line.strip()}")
    assert not offenders, (
        "bge-m3 appears as a quoted literal (i.e. a default) in production source:\n"
        + "\n".join(offenders)
    )
