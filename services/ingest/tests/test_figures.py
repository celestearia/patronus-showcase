"""Adversarial tests for image-as-unit ingestion (figures.py).

Unit tests are pure (no LanceDB / Ollama). The final integration test proves the fingerprint folds in
figure descriptions — re-describing an image re-embeds its doc — and is skipped where LanceDB is absent.
All fixtures are synthetic; no real customer images.
"""

from __future__ import annotations

import json
import pathlib

import pytest
from patronus_ingest.figures import (
    figure_chunks,
    figures_fingerprint_text,
    sidecar_path,
)
from patronus_ingest.models import NormalizedDoc


def _doc() -> NormalizedDoc:
    return NormalizedDoc(
        id="doc:manual",
        source="document",
        title="Aspen Manual",
        text="# Aspen Manual\nbody",
        metadata={"doc_slug": "aspen-manual"},
        uri="/docs/aspen.md",
    )


def _sidecar(tmp_path: pathlib.Path, images: list[dict]) -> str:
    md = tmp_path / "Aspen_Manual.md"
    md.write_text("# Aspen Manual\n", encoding="utf-8")
    (tmp_path / "Aspen_Manual.json").write_text(
        json.dumps({"title": "Aspen Manual", "images": images}), encoding="utf-8"
    )
    return str(md)


def test_sidecar_path_swaps_extension() -> None:
    assert sidecar_path("/a/b/Foo.md") == "/a/b/Foo.json"


def test_described_images_become_chunks(tmp_path: pathlib.Path) -> None:
    md = _sidecar(
        tmp_path,
        [
            {
                "filename": "f1.png",
                "page": 12,
                "ollama_analysis": "Wiring diagram of the HV connector.",
                "caption": "HV wiring",
            },
            {
                "filename": "f2.png",
                "page": 13,
                "ollama_analysis": "",
            },  # undescribed → skipped
            {"filename": "f3.png", "page": 14},  # no field → skipped
        ],
    )
    chunks = figure_chunks(md, _doc())
    assert len(chunks) == 1
    c = chunks[0]
    assert c.doc_id == "doc:manual"
    assert c.id == "doc:manual#fig0"
    assert c.metadata["source"] == "document.figure"
    assert c.metadata["title"] == "Aspen Manual"
    assert c.metadata["page"] == 12
    assert "Wiring diagram of the HV connector." in c.text
    assert "page 12" in c.text and "Aspen Manual" in c.text


def test_byte_identical_images_dedup_to_one_chunk(tmp_path: pathlib.Path) -> None:
    # The same screenshot extracted from two pages under different filenames: one figure unit, not two.
    (tmp_path / "assets").mkdir()
    same = b"\x89PNG identical bytes for both pages"
    (tmp_path / "assets" / "d-p37.png").write_bytes(same)
    (tmp_path / "assets" / "d-p38.png").write_bytes(same)
    (tmp_path / "assets" / "other.png").write_bytes(b"a genuinely different image")
    md = _sidecar(
        tmp_path,
        [
            {
                "filename": "d-p37.png",
                "page": 37,
                "ollama_analysis": "The clock settings dialog.",
            },
            {
                "filename": "d-p38.png",
                "page": 38,
                "ollama_analysis": "The clock settings dialog.",
            },
            {
                "filename": "other.png",
                "page": 40,
                "ollama_analysis": "A different diagram.",
            },
        ],
    )
    chunks = figure_chunks(md, _doc())
    assets = [c.metadata["figure_asset"] for c in chunks]
    assert len(chunks) == 2, f"byte-identical images must collapse: {assets}"
    assert "other.png" in assets and ("d-p37.png" in assets) != ("d-p38.png" in assets)


def test_missing_assets_fall_back_to_filename_dedup(tmp_path: pathlib.Path) -> None:
    # No asset files on disk (synthetic) -> can't hash -> dedup by filename; distinct names both kept.
    md = _sidecar(
        tmp_path,
        [
            {"filename": "a.png", "ollama_analysis": "one"},
            {"filename": "b.png", "ollama_analysis": "two"},
        ],
    )
    assert len(figure_chunks(md, _doc())) == 2


def test_no_sidecar_returns_empty(tmp_path: pathlib.Path) -> None:
    md = tmp_path / "Orphan.md"
    md.write_text("# Orphan\n", encoding="utf-8")
    assert figure_chunks(str(md), _doc()) == []


def test_malformed_sidecar_returns_empty(tmp_path: pathlib.Path) -> None:
    md = tmp_path / "Bad.md"
    md.write_text("# Bad\n", encoding="utf-8")
    (tmp_path / "Bad.json").write_text("{not valid json", encoding="utf-8")
    assert figure_chunks(str(md), _doc()) == []


def test_images_not_a_list_returns_empty(tmp_path: pathlib.Path) -> None:
    md = tmp_path / "Weird.md"
    md.write_text("# Weird\n", encoding="utf-8")
    (tmp_path / "Weird.json").write_text(
        json.dumps({"images": "oops"}), encoding="utf-8"
    )
    assert figure_chunks(str(md), _doc()) == []


def test_non_dict_and_whitespace_entries_ignored(tmp_path: pathlib.Path) -> None:
    md = _sidecar(
        tmp_path,
        [
            "a string",
            42,
            None,
            {"ollama_analysis": "   "},
            {"ollama_analysis": "\n\t "},
        ],
    )
    assert figure_chunks(md, _doc()) == []


def test_description_is_pii_scrubbed(tmp_path: pathlib.Path) -> None:
    md = _sidecar(
        tmp_path,
        [
            {
                "filename": "s.png",
                "ollama_analysis": "Serial label; contact tech@example.com for RMA.",
            }
        ],
    )
    chunks = figure_chunks(md, _doc())
    assert len(chunks) == 1
    assert (
        "tech@example.com" not in chunks[0].text
    )  # emails removed, same policy as the doc body


def test_clean_false_preserves_raw(tmp_path: pathlib.Path) -> None:
    md = _sidecar(
        tmp_path, [{"filename": "s.png", "ollama_analysis": "email a@b.com here"}]
    )
    chunks = figure_chunks(md, _doc(), clean=False)
    assert "a@b.com" in chunks[0].text


def test_long_caption_truncated(tmp_path: pathlib.Path) -> None:
    md = _sidecar(
        tmp_path,
        [{"filename": "s.png", "ollama_analysis": "desc", "caption": "Z" * 5000}],
    )
    text = figure_chunks(md, _doc())[0].text
    assert text.count("Z") == 300  # _MAX_CAPTION_CHARS


def test_chunk_ids_are_unique(tmp_path: pathlib.Path) -> None:
    md = _sidecar(
        tmp_path,
        [{"filename": f"f{i}.png", "ollama_analysis": f"figure {i}"} for i in range(5)],
    )
    ids = [c.id for c in figure_chunks(md, _doc())]
    assert len(ids) == len(set(ids)) == 5


def test_fingerprint_text_tracks_descriptions(tmp_path: pathlib.Path) -> None:
    md = _sidecar(
        tmp_path,
        [
            {"ollama_analysis": "alpha"},
            {"ollama_analysis": ""},
            {"ollama_analysis": "beta"},
        ],
    )
    fp = figures_fingerprint_text(md)
    assert "alpha" in fp and "beta" in fp
    # Changing a description changes the fingerprint text (so the doc re-embeds); dropping all → empty.
    md2 = _sidecar(
        tmp_path, [{"ollama_analysis": "alpha CHANGED"}, {"ollama_analysis": "beta"}]
    )
    assert figures_fingerprint_text(md2) != fp
    md3 = _sidecar(tmp_path, [{"ollama_analysis": ""}])
    assert figures_fingerprint_text(md3) == ""


def test_fingerprint_text_no_sidecar_is_empty(tmp_path: pathlib.Path) -> None:
    assert figures_fingerprint_text(str(tmp_path / "nope.md")) == ""


# --- integration: figure descriptions reach the corpus and drive incremental re-embed ---

lancedb = pytest.importorskip("lancedb")
from patronus_ingest import store
from patronus_ingest.pipeline import ingest_documents


def _doc_with_sidecar(
    docs: pathlib.Path, name: str, body: str, images: list[dict]
) -> None:
    (docs / f"{name}.md").write_text(
        f"# {name}\n\n## Content & Text Body\n{body}\n", encoding="utf-8"
    )
    (docs / f"{name}.json").write_text(
        json.dumps({"title": name, "images": images}), encoding="utf-8"
    )


def test_figures_ingest_and_reembed_on_redescription(tmp_path: pathlib.Path) -> None:
    docs = tmp_path / "docs"
    docs.mkdir()
    db = str(tmp_path / "corpus.lance")
    _doc_with_sidecar(
        docs,
        "manual",
        "Power down before service.",
        [
            {
                "filename": "hv.png",
                "page": 7,
                "ollama_analysis": "Diagram of the high voltage connector.",
            }
        ],
    )
    glob = [str(docs / "*.md")]

    first = ingest_documents(glob, db, backend="hash")
    assert first["docs"] == 1
    table = store.connect(db).open_table("chunks")
    figs = table.search().where("source = 'document.figure'").limit(50).to_list()
    assert len(figs) == 1 and "high voltage connector" in figs[0]["text"]

    # Re-run unchanged → skipped (figure fingerprint stable).
    again = ingest_documents(glob, db, backend="hash")
    assert again["docs"] == 0 and again["skipped"] == 1

    # Re-describe the image (body unchanged) → the doc re-embeds; the figure chunk carries the new text.
    _doc_with_sidecar(
        docs,
        "manual",
        "Power down before service.",
        [
            {
                "filename": "hv.png",
                "page": 7,
                "ollama_analysis": "Close-up of the electrode chamber seal.",
            }
        ],
    )
    changed = ingest_documents(glob, db, backend="hash")
    assert changed["docs"] == 1 and changed["skipped"] == 0
    figs2 = (
        store.connect(db)
        .open_table("chunks")
        .search()
        .where("source = 'document.figure'")
        .limit(50)
        .to_list()
    )
    assert len(figs2) == 1 and "electrode chamber seal" in figs2[0]["text"]

    # Drop the description entirely → the figure unit disappears (no orphan).
    _doc_with_sidecar(
        docs,
        "manual",
        "Power down before service.",
        [{"filename": "hv.png", "page": 7, "ollama_analysis": ""}],
    )
    dropped = ingest_documents(glob, db, backend="hash")
    assert dropped["docs"] == 1
    figs3 = (
        store.connect(db)
        .open_table("chunks")
        .search()
        .where("source = 'document.figure'")
        .limit(50)
        .to_list()
    )
    assert len(figs3) == 0


# --- figure envelope helper (pure) ---


def test_figures_envelope_dedups_and_filters() -> None:
    from patronus_ingest.rag import _figures

    hits = [
        {
            "source": "document",
            "image": "",
            "text": "prose",
            "title": "Doc",
        },  # not a figure
        {
            "source": "document.figure",
            "image": "a.png",
            "text": "diagram A",
            "title": "Manual",
        },
        {
            "source": "document.figure",
            "image": "a.png",
            "text": "diagram A again",
            "title": "Manual",
        },  # dup asset
        {
            "source": "document.figure",
            "image": "",
            "text": "no asset",
            "title": "Manual",
        },  # no image
        {
            "source": "document.figure",
            "image": "b.png",
            "text": "diagram B",
            "title": "Manual",
        },
    ]
    figs = _figures(hits)
    assert [f["image"] for f in figs] == [
        "a.png",
        "b.png",
    ]  # de-duped, order-stable, text chunks excluded
    assert [f["label"] for f in figs] == [
        "Figure 1",
        "Figure 2",
    ]  # labels match what the model saw
    assert figs[0]["caption"].startswith("diagram A")


def test_figures_sort_in_sequence_within_same_doc() -> None:
    from patronus_ingest.rag import _figures

    hits = [
        {
            "id": "doc:ginkgo#fig48",
            "doc_id": "doc:ginkgo",
            "source": "document.figure",
            "image": "step2.png",
            "text": "Figure from Ginkgo, page 46.\nStep 2 dialog.",
            "title": "Ginkgo",
        },
        {
            "id": "doc:ginkgo#fig47",
            "doc_id": "doc:ginkgo",
            "source": "document.figure",
            "image": "step1.png",
            "text": "Figure from Ginkgo, page 46.\nStep 1 menu.",
            "title": "Ginkgo",
        },
    ]
    figs = _figures(hits)
    assert len(figs) == 2
    assert figs[0]["label"] == "Figure 1" and figs[0]["image"] == "step1.png"
    assert figs[1]["label"] == "Figure 2" and figs[1]["image"] == "step2.png"


def test_figure_description_strips_provenance_and_page_context() -> None:
    from patronus_ingest.rag import _figure_description

    text = "Figure from Aspen Manual, page 12.\nThe optics configuration dialog with CY3 filters.\nContext: noisy running page text"
    assert (
        _figure_description(text) == "The optics configuration dialog with CY3 filters."
    )
    # Degenerate single-line text falls back to the whole thing.
    assert _figure_description("just a description") == "just a description"


def test_build_context_labels_figures_for_inline_reference() -> None:
    from patronus_ingest.rag import _build_context

    hits = [
        {
            "source": "document",
            "text": "Power down the instrument.",
            "title": "Manual",
            "case_number": "",
            "context": "",
        },
        {
            "source": "document.figure",
            "image": "hv.png",
            "text": "Diagram of the HV connector.",
            "title": "Manual",
            "case_number": "",
            "context": "",
        },
    ]
    ctx = _build_context(hits)
    assert "Power down the instrument." in ctx  # prose chunk present
    assert (
        "[Figure 1] Diagram of the HV connector." in ctx
    )  # figure labeled for inline reference
    assert "Figures available" in ctx


def test_corpus_stats_counts_docs_figures_chunks(tmp_path: pathlib.Path) -> None:
    docs = tmp_path / "docs"
    docs.mkdir()
    db = str(tmp_path / "corpus.lance")
    _doc_with_sidecar(
        docs,
        "manual",
        "Power down before service.",
        [
            {
                "filename": "hv.png",
                "page": 7,
                "ollama_analysis": "Diagram of the HV connector.",
            }
        ],
    )
    ingest_documents([str(docs / "*.md")], db, backend="hash")
    stats = store.corpus_stats(store.connect(db))
    assert stats["docs"] == 1
    assert stats["figures"] == 1
    assert stats["chunks"] >= 2  # at least one text chunk + the figure unit
    assert stats["cases"] == 0


def test_corpus_stats_empty_db(tmp_path: pathlib.Path) -> None:
    stats = store.corpus_stats(store.connect(str(tmp_path / "empty.lance")))
    assert stats == {"docs": 0, "chunks": 0, "figures": 0, "cases": 0}
