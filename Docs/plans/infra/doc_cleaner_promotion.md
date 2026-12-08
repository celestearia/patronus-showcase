# Proposal & Architecture — Document Cleaner Production Promotion

> **Status:** Approved Build Plan  
> **Location:** `Docs/plans/doc_cleaner_promotion.md`  
> **Governed by:** [`../conventions.md`](../../conventions.md)

---

## 1. Business Purpose & Criticality Level

- **Business Purpose:** Promote the document cleaner prototype from `prototype/mika_document_cleaner/` into production Go packages ([`pkg/cleaner/`](../../../pkg/cleaner/)) and expose it via Admin Workspace API endpoints ([`pkg/api/admin_cleaner.go`](../../../pkg/api/admin_cleaner.go)) to enable administrators to upload, batch process, analyze (via local Ollama `ornith:latest`), and ingest technical documentation directly within Patronus.
- **Criticality Level:** `[HIGH]` — Production data processing engine and admin workspace API integration.

---

## 2. Interconnections & Dependencies

- **Upstream:** Admin Workspace UI (`POST /api/v1/admin/cleaner/parse`, `POST /api/v1/admin/cleaner/batch`) and server-side document folders (`Mika/Documents/`, `data/uploads/`).
- **Downstream:** Outputs cleaned Markdown (`.md`), structured JSON (`.json`), training datasets (`.jsonl`), and extracted image assets into `services/ingest` and storage.
- **External Integration:** Connects to local Ollama API (`http://localhost:11434/api/chat`) using lightweight `ornith:latest` for vision analysis and OCR.
- **Audit Logging:** Integrated with `pkg/audit` to record all admin document parsing operations.

---

## 3. Architecture & Security Flow

```mermaid
flowchart TD
    AdminUI["Patronus Admin Workspace UI"] -->|POST /api/v1/admin/cleaner/parse| AdminAPI["pkg/api/admin_cleaner.go"]
    AdminUI -->|POST /api/v1/admin/cleaner/salesforce (READ-ONLY)| AdminAPI
    
    AdminAPI -->|Audit Event| Audit["pkg/audit"]
    AdminAPI -->|Local, Network Share, M365, or Salesforce| CleanerPkg["pkg/cleaner/cleaner.go"]
    
    CleanerPkg -->|Local / Mounted SMB File Read| LocalReader["OS Disk Reader"]
    CleanerPkg -->|Microsoft 365 / SharePoint HTTP Fetch| M365Stream["M365 / SharePoint Client"]
    CleanerPkg -->|Salesforce REST API (GET ONLY / SELECT ONLY)| SFClient["pkg/cleaner/salesforce.go"]
    
    CleanerPkg -->|Zip Sanitization & Size Check| Parser["Native Go Parsers"]
    CleanerPkg -->|Bounded Worker Pool (Max 8 Workers)| Ollama["Local Ollama (ornith:latest)"]
    
    CleanerPkg -->|Markdown / JSON / Training Pairs| Output["RAG Ingest & Storage"]
```

---

## 4. Reconciled Security & Location Controls

1. **Anti-JS Injection & XSS Neutralization (`SanitizeJSInjection`):** All document titles, metadata values, body sections, and markdown outputs are HTML-escaped and stripped of `<script>`, `javascript:`, and inline event attributes (`onerror=`, `onload=`) before rendering to prevent DOM code execution.
2. **Anti-Inspection Security Headers (`setSecureHeaders`):** Enforces strict HTTP security headers on all Admin API responses:
   - `Content-Security-Policy: default-src 'self'; script-src 'self'; object-src 'none'; frame-ancestors 'none'`
   - `X-Frame-Options: DENY` (prevents clickjacking)
   - `X-Content-Type-Options: nosniff` (prevents MIME sniffing)
   - `Cache-Control: no-store, no-cache, private` (prevents browser inspection tools / HTTP cache credential leaks)
3. **Anti-Inspection Token Redaction (`TokenState: "REDACTED"`):** Authentication tokens (Salesforce OAuth Bearer tokens, Microsoft 365 Graph API headers) are stripped and redacted from API responses, UI state, and audit logs.
4. **Strict Read-Only Salesforce Connector (`pkg/cleaner/salesforce.go`):** Connects to Salesforce Service Cloud via REST API and SOQL queries enforcing **100% READ-ONLY ACCESS (GET/SELECT ONLY)**.
5. **Flexible Multi-Location Intake:** Supports local workspace paths (`Mika/Documents/`), mounted network file servers (`/mnt/fileserver/`), remote cloud documents (Microsoft 365, SharePoint, OneDrive), and Salesforce Case/Knowledge records.
