"""Convert the OpenFlexure Microscope documentation into a Patronus demo corpus.

BUSINESS PURPOSE: the public showcase needs real screenshots of Patronus answering real questions, and the
repository names no real customer. The OpenFlexure Microscope (https://openflexure.org) is open hardware whose
assembly, wiring and troubleshooting documentation is published under the CERN Open Hardware Licence v2 —
Strongly Reciprocal (CERN-OHL-S-2.0). It is a good stand-in for an instrument service manual: configurations,
numbered procedures, parts, warnings. The documentation is FETCHED by `make demo-corpus`, never vendored here.

What it does: reads the GitBuilding Markdown under <repo>/docs, resolves GitBuilding's templating into plain
prose for ONE configuration (the motorised high-resolution microscope; see CONFIGURATION), turns callouts into
Note/Tip/Warning lines, keeps link text and drops link targets, and writes one cleaned document per page in the
shape `cmd/ingest` reads ("# Title", "Document Overview", body). Each page's images that exist in the
repository become FIGURES: copied to <out>/assets and listed in a sidecar <page>.json whose description is the
authors' alt text (or the heading the image sits under) — nothing is invented — for `cmd/ingest --figures`.

Usage: python3 -I demo/openflexure/build_corpus.py <openflexure-repo> <out-dir>
CRITICALITY: LOW (demo data only). DEPENDENCIES: stdlib.
"""

from __future__ import annotations

import json
import re
import sys
from pathlib import Path

VAR = re.compile(
    r"\{\{\s*(var_[a-z_]+)\s*(?:,\s*default:\s*([^{}]*?))?\s*\}\}"
)  # default optional
INCLUDE = re.compile(
    r'\{\{\s*includetext:\s*"((?:[^"\\]|\\.)*)"\s*,\s*if:\s*([^{}]*?)\s*\}\}'
)
CONDITION = re.compile(r"^(var_[a-z_]+)\s+is\s+(not\s+)?(\S+)$")
ANY_TEMPLATE = re.compile(r"\{\{[^{}]*\}\}")
ANNOTATION = re.compile(
    r"\{(?:qty|cat|note|pagestep|previewpage|step|output|bom|noicon)[^{}]*\}",
    re.IGNORECASE,
)
REF_DEF = re.compile(r"^\s*\[[^\]]+\]:\s*\S+.*$", re.MULTILINE)
IMAGE = re.compile(r"!\[([^\]]*)\]\(([^)\s]*)[^)]*\)")
HEADING = re.compile(r"^#{1,6}\s+(.+?)\s*$", re.MULTILINE)
LINK_REF_INLINE = re.compile(r"\[([^\]]+)\]\[[^\]]*\]\([^)]*\)")  # [text][ref](url)
STEP_LINK = re.compile(
    r"\[\.\]\((?:[^)]*/)?([^)/]+)\.md\)"
)  # [.](printing.md): a step named by its page
LINK_INLINE = re.compile(r"\[([^\]]+)\]\([^)]*\)")
LINK_REF = re.compile(r"\[([^\]]+)\]\[[^\]]*\]")
CALLOUTS = {
    ">!!": "> **Warning:**",
    ">!": "> **Warning:**",
    ">?": "> **Tip:**",
    ">i": "> **Note:**",
}
FIGURE_SUFFIXES = {".png", ".jpg", ".jpeg"}

# GitBuilding renders one page per microscope configuration. The corpus documents ONE: the flagship motorised
# high-resolution microscope, which is how high_res_microscope.md sets these variables. Joining every branch
# instead glued alternatives together ("thumbwheelslarge gears").
CONFIGURATION = {
    "var_type": "high_res",
    "var_optics": "rms",
    "var_n_actuators": "3",
    "var_illum_nuts_words": "three",
}


def holds(condition: str) -> bool:
    """Evaluate `var_x is [not] V [and ...]`. Malformed or unknown syntax is False: omit rather than guess."""
    for clause in (c.strip() for c in condition.split(" and ")):
        match = CONDITION.match(clause)
        if not match:
            return False
        name, negated, value = match.groups()
        if (CONFIGURATION.get(name, "") == value) == bool(negated):
            return False
    return True


def resolve_templates(text: str) -> str:
    """Resolve GitBuilding templating from the inside out; bounded, so a malformed page cannot loop."""
    for _ in range(10):
        new = VAR.sub(lambda m: CONFIGURATION.get(m.group(1), m.group(2) or ""), text)
        new = INCLUDE.sub(
            lambda m: m.group(1).replace('\\"', '"') if holds(m.group(2)) else "", new
        )
        if new == text:
            break
        text = new
    return ANY_TEMPLATE.sub("", text)


def clean(text: str) -> str:
    text = resolve_templates(text)
    text = ANNOTATION.sub("", text)
    text = REF_DEF.sub("", text)
    # An image's alt text is the authors' own caption for a step ("Insert the nut into the actuator column"), so
    # it stays as a plain sentence: dropping it took the step's vocabulary out of the very chunk that should match.
    # Not as a "(Figure: …)" marker — the model echoed those into answers as "[Figure …]".
    text = IMAGE.sub(
        lambda m: f"{m.group(1).strip()}." if m.group(1).strip() else "", text
    )
    text = LINK_REF_INLINE.sub(r"\1", text)
    text = STEP_LINK.sub(lambda m: m.group(1).replace("_", " ").capitalize(), text)
    text = LINK_INLINE.sub(r"\1", text)
    text = LINK_REF.sub(r"\1", text)
    lines = []
    for line in text.splitlines():
        for marker, label in CALLOUTS.items():
            if line.startswith(marker):
                line = label + " " + line[len(marker) :].strip()
                break
        lines.append(line.rstrip())
    return re.sub(r"\n{3,}", "\n\n", "\n".join(lines)).strip()


def figures_of(page: Path, raw: str) -> list[tuple[Path, str]]:
    """The page's explanatory DIAGRAMS (docs/diagrams/) that exist on disk, each with its description: the
    authors' alt text, or else the heading the diagram sits under. An image with neither is skipped.

    Diagrams only, and no caption: a figure's retrievable text is just its short description plus the page
    title, which embeds almost exactly like a question about that page. Indexing every step photo that way let
    the figure outrank the page's own TEXT chunk, and the answer refused ("the steps are not in the context") —
    measured on the actuator-assembly question. A real deployment's figures carry long vision-model
    descriptions; this corpus will not invent them, so it indexes only the diagrams the taxonomy needs."""
    text = resolve_templates(raw)
    found: list[tuple[Path, str]] = []
    for match in IMAGE.finditer(text):
        target = (page.parent / match.group(2)).resolve()
        if (
            target.parent.name != "diagrams"
            or target.suffix.lower() not in FIGURE_SUFFIXES
        ):
            continue
        if not target.is_file():
            continue
        if target.read_bytes()[:40].startswith(b"version https://git-lfs"):
            # The repository stores images in Git LFS; a plain clone has 130-byte pointer files that the
            # browser renders as a broken image. Refuse, and say how to fetch the real files.
            raise SystemExit(
                f"{target} is a Git LFS pointer: run `git lfs pull --include='docs/**'` first"
            )
        headings = [h.group(1) for h in HEADING.finditer(text, 0, match.start())]
        description = match.group(1).strip() or (headings[-1] if headings else "")
        description = ANNOTATION.sub("", description).strip()
        if description and all(target != seen for seen, _ in found):
            found.append((target, description))
    return found


def title_of(text: str, stem: str) -> str:
    match = re.search(r"^#\s+(.+)$", text, re.MULTILINE)
    return match.group(1).strip() if match else stem.replace("_", " ").title()


def write_figures(
    out: Path, name: str, title: str, figures: list[tuple[Path, str]]
) -> int:
    images = []
    for source, description in figures:
        asset = out / "assets" / source.name
        if asset.exists() and asset.read_bytes() != source.read_bytes():
            asset = (
                out / "assets" / f"{source.parent.name}_{source.name}"
            )  # same name, different picture
        asset.write_bytes(source.read_bytes())
        images.append({"filename": asset.name, "ollama_analysis": description})
    if images:
        (out / f"{name}.json").write_text(
            json.dumps({"images": images}, indent=1), encoding="utf-8"
        )
    return len(images)


def main() -> int:
    if len(sys.argv) != 3:
        print(__doc__.split("\n\n")[-2], file=sys.stderr)
        return 2
    docs = Path(sys.argv[1]) / "docs"
    out = Path(sys.argv[2])
    (out / "assets").mkdir(parents=True, exist_ok=True)
    written = figures = 0
    for page in sorted(docs.rglob("*.md")):
        raw = page.read_text(encoding="utf-8")
        body = clean(raw)
        if len(body) < 200:  # include fragments and stubs carry no answerable content
            continue
        rel = page.relative_to(docs)
        title = title_of(body, page.stem)
        body = re.sub(r"^#\s+.+\n?", "", body, count=1).strip()
        name = "OpenFlexure_" + "_".join(rel.with_suffix("").parts)
        doc = (
            f"# OpenFlexure Microscope — {title}\n\n"
            "## Document Overview\n"
            "- **Document Type:** Markdown\n"
            f"- **Source Path:** openflexure-microscope/docs/{rel.as_posix()}\n"
            "- **License:** CERN-OHL-S-2.0 (OpenFlexure Project)\n\n"
            "## Content & Text Body\n\n"
            f"{body}\n"
        )
        (out / f"{name}.md").write_text(doc, encoding="utf-8")
        figures += write_figures(out, name, title, figures_of(page, raw))
        written += 1
    print(f"wrote {written} documents and {figures} figures to {out}")
    return 0 if written else 1


if __name__ == "__main__":
    sys.exit(main())
