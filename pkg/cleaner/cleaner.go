// Package cleaner provides the production document extraction and multimodal cleaning engine.
//
// BUSINESS PURPOSE: Extract, scrub, and structure heterogeneous technical documentation,
// SOPs, work instructions, release notes, spreadsheets, and technical images from local disks,
// mounted network file servers, or Microsoft 365 / SharePoint / OneDrive cloud locations
// into clean Markdown, JSON, and fine-tuning datasets for Patronus RAG ingestion.
//
// STRICT SECURITY POLICY: read-only against SOURCE systems — Salesforce, M365/SharePoint, and file
// servers are only ever read (HTTP GET / SOQL SELECT), never mutated. The engine does make two LOCAL
// writes by design: it POSTs images to the local Ollama vision model for analysis, and it writes
// cleaned artifacts to the local output directory. Outbound source hosts are SSRF-restricted (hostpolicy.go).
// JS INJECTION GUARD: All extracted text, metadata, and markdown strings are HTML/JS sanitized to prevent XSS.
//
// CRITICALITY LEVEL: HIGH - Core production document cleaning and ingestion service.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: Admin Gateway API (pkg/api/admin_cleaner.go) or Ingest Service (services/ingest).
//   - Ollama API: Local Ollama (http://localhost:11434/api/chat) using lightweight ornith:latest.
//   - Microsoft 365 / Cloud API: HTTP GET stream reader for Microsoft 365 / SharePoint / OneDrive documents.
//   - Downstream: Clean Markdown for LanceDB vector storage, structured JSON, and training pairs.
//
// RELATIONSHIP TO services/mika_cleaner — there are TWO cleaning engines, on purpose, and they are
// NOT interchangeable:
//
//	pkg/cleaner (here)        serves the Admin HTTP endpoints (/api/v1/admin/cleaner/parse and
//	                          /salesforce). Network-facing: it enforces the SSRF host policy, the
//	                          50 MB / 100 MB size caps, and html.EscapeString on every extracted
//	                          string. It does text + embedded-image extraction only.
//	services/mika_cleaner     is the OFFLINE corpus builder (`make ingest-docs` reads its
//	                          artifacts/). It additionally does vision page description, table
//	                          transcription (table_vision.go), and truncation repair (detrim.go).
//
// So a document parsed through the Admin endpoint is LOWER FIDELITY than the same document run
// through the corpus pipeline — no transcribed tables, no page images. That is the current state,
// not a design goal. What they genuinely share now lives in leaf packages (pkg/officexml for the
// Office XML parse, pkg/mdtable for Markdown tables); the byte-identical private copies that used to
// sit in both files are gone. formatTableMarkdown stays forked deliberately: this copy sanitises
// cells because its output goes out over HTTP as JSON, and the offline one has no such consumer.
package cleaner

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"patronus/pkg/deployment"
	"patronus/pkg/officexml"
)

const (
	// MaxFileSize Cap single document size to 50 MB to prevent Zip Bomb / DoS.
	MaxFileSize = 50 * 1024 * 1024
	// MaxUncompressedSize Cap total uncompressed zip extraction size to 100 MB.
	MaxUncompressedSize = 100 * 1024 * 1024
)

var (
	ErrFileTooLarge = errors.New("file size exceeds 50 MB maximum limit")
	ErrZipBomb      = errors.New("zip archive exceeds 100 MB uncompressed size limit")
	// ErrPathTraversal is returned for a RELATIVE path that escapes the working directory after
	// filepath.Clean. It is not a sandbox: see the scope note on CleanDocument.
	ErrPathTraversal    = errors.New("relative path escapes the working directory")
	ErrInvalidDirectory = errors.New("directory path outside whitelisted sandbox")
)

// VisionMessage represents an Ollama chat API message payload.
type VisionMessage struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Images  []string `json:"images,omitempty"`
}

// VisionRequest represents the request payload sent to Ollama /api/chat.
type VisionRequest struct {
	Model    string          `json:"model"`
	Messages []VisionMessage `json:"messages"`
	Stream   bool            `json:"stream"`
}

// VisionResponse represents the response payload returned by Ollama /api/chat.
type VisionResponse struct {
	Message struct {
		Content string `json:"content"`
	} `json:"message"`
}

// ExtractedImage represents an image asset extracted or analyzed from a document.
type ExtractedImage struct {
	Filename       string `json:"filename"`
	AssetPath      string `json:"asset_path"`
	OllamaAnalysis string `json:"ollama_analysis,omitempty"`
}

// ExtractedTable represents a tabular data structure parsed from Excel or Word.
type ExtractedTable struct {
	Title string     `json:"title,omitempty"`
	Rows  [][]string `json:"rows"`
}

// Document represents a cleaned, structured document domain object.
type Document struct {
	Title         string            `json:"title"`
	DocType       string            `json:"doc_type"` // "pdf" | "docx" | "xlsx" | "pptx" | "image"
	SourcePath    string            `json:"source_path"`
	Metadata      map[string]string `json:"metadata"`
	Sections      []string          `json:"sections"`
	Tables        []ExtractedTable  `json:"tables"`
	Images        []ExtractedImage  `json:"images"`
	RawContent    string            `json:"raw_content"`
	ProcessedTime string            `json:"processed_time"`
}

// ToMarkdown renders a clean, structured Markdown document for RAG indexing with JS Injection guards.
func (d *Document) ToMarkdown() string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# %s\n\n", SanitizeJSInjection(d.Title)))
	sb.WriteString("## Document Overview\n")
	sb.WriteString(fmt.Sprintf("- **Document Type:** %s\n", SanitizeJSInjection(strings.ToUpper(d.DocType))))
	sb.WriteString(fmt.Sprintf("- **Source Path:** %s\n", SanitizeJSInjection(d.SourcePath)))
	sb.WriteString(fmt.Sprintf("- **Processed Date:** %s\n\n", SanitizeJSInjection(d.ProcessedTime)))

	if len(d.Metadata) > 0 {
		sb.WriteString("## Metadata & Document Attributes\n")
		for k, v := range d.Metadata {
			sb.WriteString(fmt.Sprintf("- **%s:** %s\n", SanitizeJSInjection(k), SanitizeJSInjection(v)))
		}
		sb.WriteString("\n")
	}

	if len(d.Sections) > 0 {
		sb.WriteString("## Content & Text Body\n\n")
		for _, sec := range d.Sections {
			sb.WriteString(SanitizeJSInjection(sec))
			sb.WriteString("\n\n")
		}
	}

	if len(d.Tables) > 0 {
		sb.WriteString("## Extracted Tables & Data\n\n")
		for idx, tbl := range d.Tables {
			if tbl.Title != "" {
				sb.WriteString(fmt.Sprintf("### Table %d: %s\n\n", idx+1, SanitizeJSInjection(tbl.Title)))
			} else {
				sb.WriteString(fmt.Sprintf("### Table %d\n\n", idx+1))
			}
			sb.WriteString(formatTableMarkdown(tbl.Rows))
			sb.WriteString("\n\n")
		}
	}

	if len(d.Images) > 0 {
		sb.WriteString("## Visual Assets & Ollama Vision Analysis\n\n")
		for idx, img := range d.Images {
			cleanName := SanitizeJSInjection(img.Filename)
			sb.WriteString(fmt.Sprintf("### Image Asset %d: `%s`\n\n", idx+1, cleanName))
			sb.WriteString(fmt.Sprintf("![%s](assets/%s)\n\n", cleanName, cleanName))
			if img.OllamaAnalysis != "" {
				sb.WriteString("> **Ollama Vision (`" + VisionModel + "`) Technical Analysis:**\n")
				cleanAnalysis := SanitizeJSInjection(img.OllamaAnalysis)
				quoted := strings.ReplaceAll(cleanAnalysis, "\n", "\n> ")
				sb.WriteString(fmt.Sprintf("> %s\n\n", quoted))
			}
		}
	}

	return strings.TrimSpace(sb.String())
}

// ToDict returns the document as a clean JSON-serializable map.
func (d *Document) ToDict() map[string]any {
	return map[string]any{
		"title":          SanitizeJSInjection(d.Title),
		"doc_type":       SanitizeJSInjection(d.DocType),
		"source_path":    SanitizeJSInjection(d.SourcePath),
		"metadata":       d.Metadata,
		"sections":       d.Sections,
		"tables":         d.Tables,
		"images":         d.Images,
		"processed_time": d.ProcessedTime,
	}
}

// ToTrainingPair formats the document into an Instruction/Response fine-tuning pair.
func (d *Document) ToTrainingPair() map[string]string {
	prompt := fmt.Sprintf("Provide complete technical details, instructions, tables, and visual analysis for '%s'.", SanitizeJSInjection(d.Title))
	return map[string]string{
		"instruction": prompt,
		"input":       "",
		"output":      d.ToMarkdown(),
	}
}

// SanitizeJSInjection strips dangerous JavaScript tags, script URIs, and event handlers to prevent XSS.
func SanitizeJSInjection(input string) string {
	if input == "" {
		return ""
	}
	// Strip script tags, javascript: links, and inline event attributes
	scriptTagRe := regexp.MustCompile(`(?i)<script[\s\S]*?>[\s\S]*?<\/script>`)
	eventAttrRe := regexp.MustCompile(`(?i)on[a-z]+\s*=\s*["'][^"']*["']`)
	jsSchemeRe := regexp.MustCompile(`(?i)javascript\s*:`)
	iframeRe := regexp.MustCompile(`(?i)<(?:iframe|object|embed|svg[\s>])[\s\S]*?>`)

	cleaned := scriptTagRe.ReplaceAllString(input, "[REMOVED_SCRIPT]")
	cleaned = eventAttrRe.ReplaceAllString(cleaned, "onremoved=\"\"")
	cleaned = jsSchemeRe.ReplaceAllString(cleaned, "invalid_scheme:")
	cleaned = iframeRe.ReplaceAllString(cleaned, "[REMOVED_TAG]")

	// Escape HTML special characters for safe browser DOM insertion
	return html.EscapeString(cleaned)
}

// CleanLocation processes a document pointed to by a local path, file server path, or remote URL (e.g. Microsoft 365 / SharePoint / OneDrive HTTP link).
//
// It uses the package-default remote policy. Callers that let an operator configure which hosts are
// reachable must use CleanLocationWithPolicy instead — see the note on RemoteDocPolicy.
func CleanLocation(ctx context.Context, location string, outputDir string, ollamaURL string, authHeader string) (*Document, error) {
	return CleanLocationWithPolicy(ctx, location, outputDir, ollamaURL, authHeader, RemoteDocPolicy)
}

// CleanLocationWithPolicy is CleanLocation with an explicit outbound allow-list.
//
// THE POLICY IS A PARAMETER RATHER THAN THE PACKAGE VARIABLE because the admin surface lets an operator add
// remote locations, and the obvious implementation — assigning RemoteDocPolicy at startup — is a write to a
// package global from a constructor. That exact shape was caught by the race detector earlier in this work:
// two gateways in one process raced on it. A policy that varies per gateway travels with the call.
func CleanLocationWithPolicy(ctx context.Context, location, outputDir, ollamaURL, authHeader string, policy HostPolicy) (*Document, error) {
	loc := strings.TrimSpace(location)
	if strings.HasPrefix(loc, "http://") || strings.HasPrefix(loc, "https://") {
		return fetchAndCleanURL(ctx, loc, outputDir, ollamaURL, authHeader, policy)
	}
	return CleanDocument(ctx, loc, outputDir, ollamaURL)
}

// RemoteDocPolicy is the DEFAULT allow-list of hosts the remote document fetcher may contact: Microsoft
// 365 / SharePoint domains, so a caller-supplied URL + auth header cannot exfiltrate the token to an
// internal or attacker host (SSRF). A test may set AllowLoopback to reach a local mock.
//
// It is a default, not the live configuration. An operator who adds remote locations widens the list for
// THEIR gateway, and that widened policy is passed to CleanLocationWithPolicy rather than written here —
// mutating this would make the allow-list shared between every gateway in the process.
var RemoteDocPolicy = DefaultRemoteDocPolicy()

// fetchAndCleanURL streams and cleans a document from a Microsoft 365 / SharePoint / OneDrive HTTP URL.
func fetchAndCleanURL(ctx context.Context, rawURL string, outputDir string, ollamaURL string, authHeader string, policy HostPolicy) (*Document, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	// SSRF guard: refuse non-allow-listed hosts before the auth header is attached below.
	if err := policy.Validate(rawURL); err != nil {
		return nil, err
	}

	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid cloud document url: %w", err)
	}

	req, err := http.NewRequestWithContext(reqCtx, "GET", rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create http request for cloud location: %w", err)
	}
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch document from cloud location: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cloud document request returned HTTP status %d", resp.StatusCode)
	}

	filename := filepath.Base(parsedURL.Path)
	if filename == "" || filename == "." || filename == "/" {
		filename = "m365_cloud_document.docx"
	}

	doc, err := CleanStream(ctx, filename, resp.Body, outputDir, ollamaURL)
	if err != nil {
		return nil, err
	}
	doc.SourcePath = rawURL
	if strings.Contains(parsedURL.Host, "sharepoint.com") || strings.Contains(parsedURL.Host, "microsoft.com") {
		doc.Metadata["service_provider"] = "Microsoft 365 / SharePoint"
	} else {
		doc.Metadata["service_provider"] = "Remote HTTP Location"
	}
	return doc, nil
}

// CleanDocument is the main entry point for processing a single document file path on local disk or file server.
//
// SCOPE OF THE PATH CHECK — read this before trusting the name. The check below rejects only a
// RELATIVE path that still escapes the working directory after filepath.Clean (e.g. "../../etc/passwd").
// It does NOT confine reads to a sandbox: filepath.Clean resolves ".." out of an absolute path
// ("/tmp/out/../../etc/passwd" becomes "/etc/passwd"), and a plain absolute path was never rejected at
// all. That is deliberate — reading arbitrary absolute paths IS the feature, because the caller is an
// operator pointing the cleaner at a mounted file server. It is also not a privilege boundary: the same
// Admin surface hosts a real PTY shell (pkg/shell), so anyone who can reach this endpoint can already
// read any file the process can. The check exists to catch a malformed relative path, not an attacker.
// Confinement, if it is ever wanted, has to come from an allowlisted root — not from this test.
func CleanDocument(ctx context.Context, path string, outputDir string, ollamaURL string) (*Document, error) {
	cleanPath := filepath.Clean(path)
	if strings.Contains(cleanPath, "..") {
		return nil, ErrPathTraversal
	}

	info, err := os.Stat(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}
	if info.Size() > MaxFileSize {
		return nil, ErrFileTooLarge
	}

	ext := strings.ToLower(filepath.Ext(cleanPath))
	baseName := filepath.Base(cleanPath)
	docTitle := strings.TrimSuffix(baseName, filepath.Ext(baseName))

	doc := &Document{
		Title:         docTitle,
		DocType:       strings.TrimPrefix(ext, "."),
		SourcePath:    cleanPath,
		Metadata:      make(map[string]string),
		ProcessedTime: time.Now().Format(time.RFC3339),
	}

	assetDir := filepath.Join(outputDir, "assets")
	if err := os.MkdirAll(assetDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create asset directory: %w", err)
	}

	switch ext {
	case ".pdf":
		if err := extractPDFDocument(ctx, cleanPath, doc, assetDir, ollamaURL); err != nil {
			return nil, err
		}
	case ".docx":
		if err := extractDocxDocument(ctx, cleanPath, doc, assetDir, ollamaURL); err != nil {
			return nil, err
		}
	case ".xlsx", ".xls":
		if err := extractExcelDocument(cleanPath, doc); err != nil {
			return nil, err
		}
	case ".png", ".jpg", ".jpeg":
		if err := extractImageDocument(ctx, cleanPath, doc, assetDir, ollamaURL); err != nil {
			return nil, err
		}
	default:
		content, err := os.ReadFile(cleanPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read file: %w", err)
		}
		doc.Sections = append(doc.Sections, string(content))
	}

	return doc, nil
}

// CleanStream processes a document payload stream (from network download or stream).
func CleanStream(ctx context.Context, filename string, r io.Reader, outputDir string, ollamaURL string) (*Document, error) {
	limitedReader := io.LimitReader(r, MaxFileSize+1)
	data, err := io.ReadAll(limitedReader)
	if err != nil {
		return nil, fmt.Errorf("failed to read stream: %w", err)
	}
	if int64(len(data)) > MaxFileSize {
		return nil, ErrFileTooLarge
	}

	tmpFile, err := os.CreateTemp("", "cleaner_stream_*_"+SanitizeFilename(filepath.Base(filename)))
	if err != nil {
		return nil, fmt.Errorf("failed to create temp file: %w", err)
	}
	defer os.Remove(tmpFile.Name())

	if _, err := tmpFile.Write(data); err != nil {
		tmpFile.Close()
		return nil, fmt.Errorf("failed to write temp file: %w", err)
	}
	tmpFile.Close()

	doc, err := CleanDocument(ctx, tmpFile.Name(), outputDir, ollamaURL)
	if err != nil {
		return nil, err
	}

	ext := strings.ToLower(filepath.Ext(filename))
	baseName := filepath.Base(filename)
	doc.Title = strings.TrimSuffix(baseName, filepath.Ext(baseName))
	doc.DocType = strings.TrimPrefix(ext, ".")
	doc.SourcePath = filename
	return doc, nil
}

// extractImageDocument processes standalone image files with Ollama Vision.
func extractImageDocument(ctx context.Context, path string, doc *Document, assetDir string, ollamaURL string) error {
	imgData, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read image file: %w", err)
	}

	baseName := filepath.Base(path)
	targetAssetPath := filepath.Join(assetDir, baseName)
	if err := os.WriteFile(targetAssetPath, imgData, 0644); err != nil {
		return fmt.Errorf("failed to write asset image: %w", err)
	}

	analysis := analyzeImageWithOllama(ctx, imgData, baseName, ollamaURL)

	doc.Images = append(doc.Images, ExtractedImage{
		Filename:       baseName,
		AssetPath:      targetAssetPath,
		OllamaAnalysis: analysis,
	})
	doc.Sections = append(doc.Sections, fmt.Sprintf("Technical Image Document: `%s`", baseName))
	return nil
}

// extractDocxDocument extracts text and embedded images from Word .docx files with zip bomb protection.
func extractDocxDocument(ctx context.Context, path string, doc *Document, assetDir string, ollamaURL string) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("failed to open docx archive: %w", err)
	}
	defer r.Close()

	var totalUncompressed, actualRead int64

	for _, f := range r.File {
		cleanName := filepath.Clean(f.Name)
		if strings.Contains(cleanName, "..") || strings.HasPrefix(cleanName, "/") {
			continue // Path traversal guard inside zip headers
		}

		// The header's UncompressedSize64 is attacker-controlled and can UNDERSTATE the real payload,
		// so it is only a cheap early reject. Every entry we actually read is charged against the same
		// cap below, which is what makes the limit real rather than advisory.
		totalUncompressed += int64(f.UncompressedSize64)
		if totalUncompressed > MaxUncompressedSize {
			return ErrZipBomb
		}

		if f.Name == "word/document.xml" {
			rc, err := f.Open()
			if err != nil {
				continue
			}
			xmlData, _ := io.ReadAll(io.LimitReader(rc, MaxFileSize))
			rc.Close()
			if actualRead += int64(len(xmlData)); actualRead > MaxUncompressedSize {
				return ErrZipBomb
			}

			text := officexml.Text(xmlData)
			if text != "" {
				doc.Sections = append(doc.Sections, text)
			}
		} else if strings.HasPrefix(f.Name, "word/media/") {
			rc, err := f.Open()
			if err != nil {
				continue
			}
			imgData, _ := io.ReadAll(io.LimitReader(rc, MaxFileSize))
			rc.Close()
			if actualRead += int64(len(imgData)); actualRead > MaxUncompressedSize {
				return ErrZipBomb
			}

			imgName := fmt.Sprintf("%s_%s", doc.Title, filepath.Base(f.Name))
			imgName = SanitizeFilename(imgName)
			targetAssetPath := filepath.Join(assetDir, imgName)
			_ = os.WriteFile(targetAssetPath, imgData, 0644)

			analysis := analyzeImageWithOllama(ctx, imgData, imgName, ollamaURL)
			doc.Images = append(doc.Images, ExtractedImage{
				Filename:       imgName,
				AssetPath:      targetAssetPath,
				OllamaAnalysis: analysis,
			})
		}
	}
	return nil
}

// extractExcelDocument extracts sheet text and table structures from Excel .xlsx files.
func extractExcelDocument(path string, doc *Document) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		doc.Sections = append(doc.Sections, fmt.Sprintf("Legacy Excel Document: `%s`", filepath.Base(path)))
		return nil
	}
	defer r.Close()

	// See extractDocxDocument: the declared size is a cheap early reject; the real cap is enforced
	// against the bytes we actually read.
	var totalUncompressed, actualRead int64

	for _, f := range r.File {
		totalUncompressed += int64(f.UncompressedSize64)
		if totalUncompressed > MaxUncompressedSize {
			return ErrZipBomb
		}

		if strings.HasPrefix(f.Name, "xl/worksheets/sheet") && strings.HasSuffix(f.Name, ".xml") {
			rc, err := f.Open()
			if err != nil {
				continue
			}
			xmlData, _ := io.ReadAll(io.LimitReader(rc, MaxFileSize))
			rc.Close()
			if actualRead += int64(len(xmlData)); actualRead > MaxUncompressedSize {
				return ErrZipBomb
			}

			rows := officexml.Rows(xmlData)
			if len(rows) > 0 {
				sheetName := strings.TrimSuffix(filepath.Base(f.Name), ".xml")
				doc.Tables = append(doc.Tables, ExtractedTable{
					Title: fmt.Sprintf("Sheet: %s", sheetName),
					Rows:  rows,
				})
			}
		}
	}
	return nil
}

// extractPDFDocument processes PDF files using basic text extraction and pattern matching.
func extractPDFDocument(ctx context.Context, path string, doc *Document, assetDir string, ollamaURL string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read pdf: %w", err)
	}

	extractedText := extractPDFRawText(content)
	if extractedText != "" {
		doc.Sections = append(doc.Sections, extractedText)
	} else {
		doc.Sections = append(doc.Sections, fmt.Sprintf("PDF Technical Document: `%s`", filepath.Base(path)))
	}

	return nil
}

// extractPDFRawText extracts printable text streams from PDF stream objects.
func extractPDFRawText(pdfBytes []byte) string {
	var lines []string
	re := regexp.MustCompile(`\((.*?)\)\s*Tj`)
	matches := re.FindAllSubmatch(pdfBytes, -1)
	for _, m := range matches {
		if len(m) > 1 {
			clean := strings.TrimSpace(string(m[1]))
			if len(clean) > 2 {
				lines = append(lines, clean)
			}
		}
	}
	if len(lines) == 0 {
		btRe := regexp.MustCompile(`BT[\s\S]*?ET`)
		blocks := btRe.FindAll(pdfBytes, -1)
		for _, b := range blocks {
			strRe := regexp.MustCompile(`\((.*?)\)`)
			strs := strRe.FindAllSubmatch(b, -1)
			for _, s := range strs {
				if len(s) > 1 {
					txt := strings.TrimSpace(string(s[1]))
					if len(txt) > 2 {
						lines = append(lines, txt)
					}
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

// VisionModel is the model the cleaner sends images to. Exported because the Admin status endpoint
// reports it, and it used to do so from its OWN copy of the string — two literals that agreed only by
// luck, in different packages, with nothing to notice when one moved.
const VisionModel = "ornith:latest"

// imageDescriptionPrompt asks the vision model for a description addressed to the deployment's engineer. Built
// from pkg/deployment; its bytes are frozen per deployment (testdata/prompt_golden{,.local}/vision.txt).
var imageDescriptionPrompt = "Provide a detailed technical description of this image for " +
	deployment.Default.Organisation.WithArticle() + " " + deployment.Default.EngineerRole.TitleCase() +
	". Identify any equipment diagrams, error displays, serial labels, components, or text annotations."

// analyzeImageWithOllama sends base64 image data to local Ollama for a technical description.
func analyzeImageWithOllama(ctx context.Context, imgBytes []byte, filename string, ollamaURL string) string {
	if len(imgBytes) == 0 || ollamaURL == "" {
		return ""
	}

	b64Img := base64.StdEncoding.EncodeToString(imgBytes)
	reqPayload := VisionRequest{
		Model: VisionModel,
		Messages: []VisionMessage{
			{
				Role:    "user",
				Content: imageDescriptionPrompt,
				Images:  []string{b64Img},
			},
		},
		Stream: false,
	}

	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return ""
	}

	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, "POST", ollamaURL+"/api/chat", bytes.NewBuffer(bodyBytes))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return ""
	}

	var vResp VisionResponse
	if err := json.NewDecoder(resp.Body).Decode(&vResp); err != nil {
		return ""
	}

	return strings.TrimSpace(vResp.Message.Content)
}

// formatTableMarkdown converts 2D row array to GitHub Markdown table format with JS Injection guards.
func formatTableMarkdown(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("| ")
	for idx, col := range rows[0] {
		colClean := SanitizeJSInjection(col)
		if colClean == "" {
			colClean = fmt.Sprintf("Col %d", idx+1)
		}
		sb.WriteString(colClean)
		sb.WriteString(" | ")
	}
	sb.WriteString("\n| ")
	for i := 0; i < len(rows[0]); i++ {
		sb.WriteString("--- | ")
	}
	sb.WriteString("\n")

	for _, row := range rows[1:] {
		sb.WriteString("| ")
		for i := 0; i < len(rows[0]); i++ {
			if i < len(row) {
				sb.WriteString(SanitizeJSInjection(row[i]))
			}
			sb.WriteString(" | ")
		}
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

// SanitizeFilename removes unsafe path characters from generated file names.
func SanitizeFilename(name string) string {
	reg := regexp.MustCompile(`[^a-zA-Z0-9_\-\.]`)
	return reg.ReplaceAllString(name, "_")
}
