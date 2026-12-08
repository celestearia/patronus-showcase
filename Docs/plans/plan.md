# Project Patronus Architectural & Build Specification Plan

**Version**: 1.5.0  
**Status**: Draft for Review & Approval  
**Target Domain**: Field Service Engineer (FSE) AI Tech Support Assistant for [vendor] Equipment  

---

## 1. Project Overview & Business Goals

Project Patronus is a local, privacy-focused AI assistant built for Field Service Engineers (FSEs). It provides intelligent Q&A, error troubleshooting suggestions, and email draft composition based on ingested technical documentation, diagnostic spreadsheets, Salesforce service history, and support email archives.

### Core Objectives

1. **Privacy & Offline Operations**: Runs locally via **Ollama** without sending sensitive technical data to external cloud APIs during prototype testing, with a seamless migration path to an enterprise Linux server for production.
2. **Document-Grounded RAG**: Answers technical support questions by executing Retrieval-Augmented Generation (RAG) over PDFs, Excel tables, and case logs with explicit page and sheet citations.
3. **High Performance & Low Latency**: Utilizes a compiled **Go API Gateway** for real-time Server-Sent Events (SSE) chat streaming, avoiding Python server overhead and slow event loop bottlenecks.
4. **Supply Chain Security**: Avoids bloatware frameworks (no LangChain, no LlamaIndex, no heavy npm server runtime) by using audited, minimal dependencies.
5. **Engineering Rigor & Quality**: Governed by formal engineering conventions ([Docs/conventions.md](../conventions.md)) adapting **NASA's Power of Ten Rules**, Semantic Versioning, Conventional Commits, and strict static analysis.

---

## 2. System Architecture & Tech Stack

```mermaid
graph TD
    Client[React + Vite Web GUI] <-->|REST API & SSE Token Stream| GoServer[Go API Gateway Server\ncmd/server & pkg/]
    GoServer <-->|Native HTTP REST API| Ollama[Ollama LLM Engine\nhttp://localhost:11434]
    GoServer <-->|JSON RPC / HTTP| PyWorker[Python ML & RAG Worker\nml_worker/app/]
    PyWorker <-->|Vector Embeddings & Search| VectorStore[(Hybrid RDB - SQLite / LanceDB)]
    Docs[Manuals PDF, Excel XLSX, SF Exports, Emails, Web Scrapes] -->|Parsers & Cleaners| PyParser[Python Ingestion Engine]
    PyParser --> VectorStore
```

### Layer Responsibilities

| Tier | Component | Technology | Rationale & Security Assessment |
| :--- | :--- | :--- | :--- |
| **API Gateway & Router** | Go Server | Go (`net/http` / `Gin`) | Sub-millisecond routing latency, memory-safe compiled binary, explicit control flow (`if err != nil`), zero hidden abstractions. |
| **ML & RAG Microservice** | Python Worker | Python (`FastAPI`) | Access to Python's world-class data extraction ecosystem (`pypdf`, `openpyxl`, `BeautifulSoup`) and vector math. Isolated to ~6 PyPI dependencies. |
| **Hybrid Relational Storage** | Relational Vector DB | SQLite / LanceDB | Dual relational tables (`documents`, `chunks`, `chat_sessions`) and vector embeddings stored in a single `.db` file (`data/patronus.db`). Portable, zero external database maintenance. |
| **LLM Inference** | Ollama | Ollama REST Engine | Standard OpenAI-compatible API (`/v1/chat/completions`). Easy model swapping (`llama3.1`, `qwen2.5`) with zero code changes. |
| **Frontend GUI** | Web Application | React + Vite | Modern glassmorphic interface, real-time SSE structured-answer rendering, collapsible source citations, and email draft composer. Static assets served without server-side Node runtime. |

---

## 3. Data Pipeline (Cleaning, Parsing, Chunking & RDB Schema)

```mermaid
flowchart LR
    RawData[Raw Data Sources\nPDF, Excel, SF CSV, EML, Web HTML] --> Step1[1. Raw Parser\npypdf, openpyxl, bs4, csv]
    Step1 --> Step2[2. Text Cleaner\nSanitize, Strip HTML/control chars]
    Step2 --> Step3[3. Semantic Chunking\n500-800 chars + 100 overlap]
    Step3 --> Step4[4. Embedding Model\nOllama bge-m3 / vectorizer]
    Step4 --> Step5[(5. Relational DB Storage\nSQLite patronus.db)]
```

### Section 3.1: Cleaning & Parsing Pipeline Details

1. **Scraped Web / HTML Data**:
   - Strips boilerplate HTML tags (`<nav>`, `<header>`, `<footer>`, `<script>`), leaving clean semantic text.
   - Extracts document headings (`<h1>` - `<h4>`) to retain section context for chunking.
2. **PDF Technical Manuals (`pypdf`)**:
   - Extracts raw page text page-by-page.
   - Removes repeated header/footer margins (e.g., page numbers, company headers).
3. **Excel Diagnostic Tables (`openpyxl`)**:
   - Reads every worksheet row-by-row.
   - Maps column headers to row values (e.g., `Sheet: Errors | Row 12: Code: E-402 | Description: Voltage Failure | Action: Recalibrate`).
4. **Salesforce & Email Records (`csv`, `email`)**:
   - Extracts structured key-value pairs (Case Number, Subject, Description, Resolution).
   - Sanitizes email headers and formats plain-text email body threads.

---

### Section 3.2: Relational Database Schema (`patronus.db`)

```sql
-- 1. Document Registry Table
CREATE TABLE IF NOT EXISTS documents (
    document_id TEXT PRIMARY KEY,       -- e.g., 'doc-uuid-1234'
    filename TEXT NOT NULL,             -- e.g., 'Vendor_Service_Manual_v2.pdf'
    source_type TEXT NOT NULL,          -- 'pdf', 'excel', 'email', 'salesforce', 'web'
    file_hash TEXT UNIQUE NOT NULL,     -- SHA-256 hash to prevent duplicate ingestion
    total_pages_or_sheets INTEGER,      -- Total page/sheet count
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

-- 2. Chunk & Vector Storage Table
CREATE TABLE IF NOT EXISTS chunks (
    chunk_id TEXT PRIMARY KEY,          -- e.g., 'chk-uuid-5678'
    document_id TEXT NOT NULL,          -- Foreign key to documents(document_id)
    chunk_index INTEGER NOT NULL,       -- Sequence index within the document
    content TEXT NOT NULL,              -- Cleaned text content
    source_type TEXT NOT NULL,          -- Filter category
    page_number INTEGER,                -- PDF page number (if applicable)
    sheet_name TEXT,                    -- Excel sheet name (if applicable)
    case_id TEXT,                       -- Salesforce Case ID (if applicable)
    metadata_json TEXT NOT NULL,        -- Additional JSON metadata
    embedding_json TEXT NOT NULL,       -- Vector embedding array
    FOREIGN KEY (document_id) REFERENCES documents(document_id) ON DELETE CASCADE
);

-- 3. Chat Session & History Table
CREATE TABLE IF NOT EXISTS chat_sessions (
    session_id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS chat_messages (
    message_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    role TEXT NOT NULL,                 -- 'user' | 'assistant'
    content TEXT NOT NULL,
    citations_json TEXT,                -- JSON list of cited chunk_ids & documents
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (session_id) REFERENCES chat_sessions(session_id) ON DELETE CASCADE
);
```

---

### Section 3.3: Completed Spike Verification

A formal technical investigation was executed and documented in Docs/spikes/spike_01_data_extraction_storage:

* **Parsing Verification**: Excel rows were extracted into formatted key-value pairs (`[Sheet: DiagnosticCodes | Row 2] ErrorCode: E-402 | Component: HighVoltageUnit...`) and linked relationally to parent `documents` records.
* **Query & Citation Precision**: Query `"high voltage cable recalibrate"` performed a relational SQL `JOIN` between `chunks` and `documents`, correctly ranking Salesforce Case `#CS-9011` (Score: `0.194`) and Diagnostic Sheet `E-402` (Score: `0.0704`) at the top of the search output with full file/sheet/case citation metadata.
* **Spike Artifacts**: Executable harness (harness.py), test fixtures (`fixtures/`), and empirical logs (`artifacts/execution_log.txt`).

---

## 4. Formal API Contracts & Data Schemas

### Contract A

Python ML Service Retrieval (`POST /retrieve`)

#### Request Payload (`RetrieveRequest`)

```json
{
  "query": "string (non-empty)",
  "top_k": 4,
  "filter_category": "pdf | excel | email | salesforce | web (optional)"
}
```

#### Response Payload (`RetrieveResponse`)

```json
{
  "query": "string",
  "results": [
    {
      "chunk_id": "string (uuid)",
      "content": "string",
      "score": 0.942,
      "metadata": {
        "source_type": "pdf | excel | email | salesforce | web",
        "document_name": "string",
        "page_number": 42,
        "sheet_name": "DiagnosticCodes",
        "case_id": "CS-1024"
      }
    }
  ]
}
```

---

### Contract B

Go Server Chat Stream (`POST /api/chat`)

#### Request Payload (`ChatRequest`)

```json
{
  "session_id": "string (uuid)",
  "message": "string (non-empty)",
  "stream": true,
  "prompt_type": "standard | troubleshoot | email_draft"
}
```

#### Server-Sent Events Protocol (`text/event-stream`)

```text
event: answer
data: {"type":"patronus_answer","confidence":"high","blocks":[{"type":"summary","text":"To resolve error E-402, verify the high-voltage cable connection."}],"citations":[{"id":"manual-service-v2-p14","label":"Service Manual v2 p.14","source_type":"manual"}]}

event: done
data: {"status": "ready"}
```

---

## 5. Target Project File Structure

```text
Patronus/
├── Docs/
│   ├── outline.md               # Original project outline
│   ├── plan.md                  # Comprehensive architectural build plan
│   └── conventions.md           # Engineering conventions & quality standards
├── Docs/spikes/                      # Dedicated technical investigation spikes
│   ├── README.md                # Spikes Index & engineering guidelines
│   └── spike_01_data_extraction_storage/ # Spike 01: Data Extraction & RDB Storage
│       ├── README.md            # Detailed Spike Report & Empirical Verification
│       ├── harness.py           # Standalone executable test harness
│       ├── fixtures/            # Test data input fixtures (sample_cases.csv, sample_errors.xlsx)
│       └── artifacts/           # Execution logs & SQLite DB output
├── cmd/
│   └── server/
│       └── main.go              # Go API Server entrypoint
├── pkg/                         # Go core packages
│   ├── api/                     # HTTP Handler implementations
│   │   ├── chat.go
│   │   ├── documents.go
│   │   └── email.go
│   ├── sse/                     # Server-Sent Events streaming buffer
│   │   └── streamer.go
│   └── client/                  # HTTP client adapters
│       ├── ollama.go            # Ollama API client
│       └── python_worker.go     # Python ML worker client
├── ml_worker/                   # Python ML & Document Ingestion Microservice
│   ├── app/
│   │   ├── main.py              # FastAPI service entrypoint
│   │   ├── models.py            # Pydantic data schemas
│   │   ├── parsers/             # Document extractors
│   │   │   ├── pdf_parser.py    # pypdf manual text extractor
│   │   │   ├── excel_parser.py  # openpyxl diagnostic sheet parser
│   │   │   ├── record_parser.py # CSV/EML Salesforce/Email parser
│   │   │   └── web_parser.py    # HTML web scrape cleaner
│   │   └── rag/                 # RAG & Vector Storage
│   │       └── vector_store.py  # SQLite relational & vector store engine
│   ├── tests/                   # Python unit tests
│   └── requirements.txt         # Audited Python manifest
├── frontend/                    # React + Vite Web GUI
│   ├── src/
│   │   ├── components/          # ChatWindow, SourceCitation, Sidebar, EmailComposer
│   │   ├── styles/              # Glassmorphic dark CSS design system
│   │   └── App.jsx
│   └── package.json
└── data/                        # Local database & uploaded reference files
    ├── documents/
    └── patronus.db              # Relational SQLite DB (documents, chunks, sessions, vectors)
```

---

## 6. Structured SDLC Milestones & Step-by-Step Execution Plan

### Milestone 1

Python ML & Data Ingestion Microservice

- **Step 1.1**: Define Pydantic request/response schemas (`models.py`) and setup `requirements.txt`.
- **Step 1.2**: Implement PDF parser (`pdf_parser.py`), Excel parser (`excel_parser.py`), record parser (`record_parser.py`), and web scrape cleaner (`web_parser.py`).
- **Step 1.3**: Implement relational vector store engine (`vector_store.py`) creating SQLite tables (`documents`, `chunks`), document chunking, embedding generation, and cosine similarity search.
- **Step 1.4**: Implement FastAPI service routes (`main.py`) for `/ingest/file` and `/retrieve`.
- **Validation**: Execute `pytest ml_worker/tests/` to ensure 100% test pass rate for all document parsers and retrieval precision.

### Milestone 2

Go Backend API Gateway & Streaming Engine

- **Step 2.1**: Initialize Go module (`go mod init patronus`) and configure server entrypoint (`cmd/server/main.go`).
- **Step 2.2**: Implement typed client HTTP wrappers for Ollama API (`pkg/client/ollama.go`) and Python ML service (`pkg/client/python_worker.go`).
- **Step 2.3**: Build Server-Sent Events (SSE) streaming engine (`pkg/sse/streamer.go`).
- **Step 2.4**: Implement HTTP route handlers (`pkg/api/chat.go`, `pkg/api/documents.go`, `pkg/api/email.go`).
- **Validation**: Execute `go test -v ./pkg/...` to verify HTTP route handling, SSE structured-answer streaming, and client error propagation.

### Milestone 3

React GUI & End-to-End System Integration

- **Step 3.1**: Initialize Vite React app in `frontend/` with modern glassmorphism CSS styling.
- **Step 3.2**: Build modular UI components (`ChatWindow`, `SourceCitation`, `Sidebar`, `EmailComposerModal`).
- **Step 3.3**: Connect frontend API client to Go server (`:8000`) for SSE streaming responses, file uploads, and email drafting.
- **Validation**: Conduct end-to-end integration test verifying document upload, grounded technical RAG answer generation, citation rendering, and email draft output.

---

## 7. Approval & Execution Protocol

This plan serves as the governing specification for Project Patronus. 

No source code execution or build commands will proceed until this plan is formally reviewed and approved by the project lead.
