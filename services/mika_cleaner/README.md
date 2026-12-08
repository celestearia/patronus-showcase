# Mika Documents Multimodal Cleaner (Go)

> **Status:** Promoted component (was `prototype/mika_document_cleaner/`)  
> **Location:** `services/mika_cleaner/`  
> **Language:** Go  
> **Governed by:** [`../../Docs/conventions.md`](../../Docs/conventions.md)

---

## 1. Business Purpose & Criticality

- **Business Purpose:** Parse, scrub, and extract heterogeneous engineering documentation, Standard Operating Procedures (SOPs), Work Instructions (WIs), release notes, spreadsheets, and technical images from `Mika/Documents/` into clean Markdown, JSON, and fine-tuning datasets for Patronus RAG ingestion.
- **Criticality Level:** `[HIGH]` — Core data processor for non-case engineering documentation and technical support manuals.
- **Interconnections & Dependencies:**
  - **Upstream:** `Mika/Documents/` (PDFs, Word `.docx`, Excel `.xlsx`, PowerPoint `.pptx`, PNG/JPG images).
  - **PDF parsing:** [`github.com/ledongthuc/pdf`](https://github.com/ledongthuc/pdf) (pure-Go) — decodes the
    FlateDecode-compressed content streams + font encodings. PDF text **cannot** be scraped from raw
    bytes (that yields binary garbage); it must be decoded by a real parser.
  - **Local Ollama API:** `http://localhost:11434/api/chat` using lightweight `ornith:latest` for vision & OCR analysis.
  - **Downstream:** Outputs `.md` documents for RAG chunking in LanceDB (`services/ingest`), `.json` metadata objects, `mika_documents_training.jsonl` instruction pairs, and extracted image snippets in `output/assets/`.

## Extraction fidelity & known limitations (do not overclaim)

| Format | Status |
| :-- | :-- |
| PDF (text layer) | ✅ Extracted via `ledongthuc/pdf` (FlateDecode + font encoding). |
| PDF (scanned / image-only) | ⚠️ No text layer → recorded as a placeholder; belongs to the OCR/vision path, **not** dumped as bytes. |
| DOCX / PPTX / XLSX | ✅ Zip+XML extraction (PPTX slides emitted in numeric order). |
| Legacy `.doc` / `.xls`, `.mhtml` | ❌ **Not yet supported** — the fallback guards against binary and emits a placeholder, never garbage. |

- Malformed/encrypted PDFs are recovered (the parser's panics are caught) so one bad file can't abort a batch.
- A non-text binary in the fallback path is detected (`looksLikeText`) and placeholdered rather than
  poisoning the corpus with raw bytes.

---

## 2. Cleaner Architecture

```mermaid
flowchart TD
    A["Mika/Documents/ Corpus"] --> B{"Go File Router"}
    
    B -- ".pdf" --> C1["PDFExtractor"]
    B -- ".xlsx/.xls" --> C2["ExcelExtractor"]
    B -- ".docx/.pptx" --> C3["OfficeXMLExtractor"]
    B -- ".png/.jpg" --> C4["ImageExtractor"]

    C1 -- Embedded Images --> D["Ollama Vision Client (ornith:latest)"]
    C3 -- Embedded Images --> D
    C4 -- Standalone Images --> D

    D -- Visual Analysis & OCR --> E["Document Domain Object"]
    C1 -- Extracted Text --> E
    C2 -- Extracted Tables --> E
    C3 -- Structured Text --> E

    E --> F1["Clean RAG Markdown (.md)"]
    E --> F2["Structured JSON (.json)"]
    E --> F3["Fine-Tuning Dataset (.jsonl)"]
    E --> F4["Extracted Assets (output/assets/)"]
```

---

## 3. CLI Usage & Execution

Run the batch cleaner harness:

```bash
# Set Go binary path
export PATH="/usr/local/go/bin:/opt/homebrew/bin:$PATH"

# Run default batch sweep against Mika/Documents/ (output → services/mika_cleaner/artifacts/, git-ignored)
go run ./services/mika_cleaner

# Run against a specific directory or file
go run ./services/mika_cleaner -input "Mika/Documents/Troubleshoot" -output "services/mika_cleaner/artifacts"
```

---

## 4. Extracted Output Formats

1. **Clean Markdown (`output/<doc_name>.md`)**:
   Formatted with document overview, metadata attributes, extracted text sections, formatted Markdown tables, and Ollama `ornith:latest` image analysis blocks with asset image links.
2. **Structured JSON (`output/<doc_name>.json`)**:
   Complete JSON payload containing document metadata, extracted tables, and vision manifests.
3. **Training JSONL (`output/mika_documents_training.jsonl`)**:
   Instruction-response pairs for fine-tuning Patronus on technical documentation.
4. **Asset Directory (`output/assets/`)**:
   Extracted image files saved locally for Patronus UI inline snippet rendering.
