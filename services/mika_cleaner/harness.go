// Package main provides the batch CLI harness for Mika Documents Multimodal Cleaner.
//
// BUSINESS PURPOSE: Batch process Mika/Documents/ corpus, validate document parsing, and generate
// Markdown, JSON, and fine-tuning dataset JSONL files for Patronus. Image descriptions are a separate
// opt-in vision pass (-describe, see vision.go). Includes an automated benchmarking suite (-benchmark).
//
// CRITICALITY LEVEL: HIGH - CLI harness for document ingestion pipeline.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Input: Mika/Documents/ directory or glob pattern.
//   - Ollama API: http://localhost:11434/api/chat.
//   - Output: services/mika_cleaner/artifacts/ (git-ignored — derived from customer docs).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	inputPattern := flag.String("input", "Mika/Documents", "Input directory or path pattern")
	outputDir := flag.String("output", "services/mika_cleaner/artifacts", "Output directory for cleaned files")
	ollamaURL := flag.String("ollama", "http://localhost:11434", "Ollama API base URL")
	runBench := flag.Bool("benchmark", false, "Run full performance, security, efficiency, and fidelity benchmark suite")
	describe := flag.Bool("describe", false, "Vision pass: describe extracted images in the sidecar JSONs under -output (dedup'd, resumable)")
	visionModel := flag.String("vision-model", defaultVisionModel, "Vision-capable Ollama model for -describe")
	visionTier := flag.String("vision-tier", TierVision, "describe tier: \"vision\" (describer) or \"ocr\" (additive literal transcription)")
	noWatchdog := flag.Bool("no-watchdog", false, "disable the streaming loop watchdog on the ocr tier")
	visionMinBytes := flag.Int64("vision-min-bytes", defaultMinImageBytes, "Skip images smaller than this in -describe (rules/icons/fills)")
	visionBudget := flag.Int("vision-budget", 0, "Max NEW vision calls this -describe/-transcribe-tables run (0 = unlimited); resume with the same output dir")
	transcribeTables := flag.Bool("transcribe-tables", false, "Vision pass: transcribe table/figure PDF pages into records+table Sections in the sidecars under -output (dedup'd, resumable)")
	tableModel := flag.String("table-model", defaultTableModel, "Vision model for -transcribe-tables")
	flag.Parse()

	if *transcribeTables {
		stats, err := RunTableTranscribePass(*outputDir, VisionConfig{
			Model:     *tableModel,
			OllamaURL: *ollamaURL,
			Budget:    *visionBudget,
		})
		statsBytes, _ := json.MarshalIndent(stats, "", "  ")
		fmt.Printf("Table transcribe pass over '%s':\n%s\n", *outputDir, statsBytes)
		if err != nil {
			fmt.Printf("Transcribe Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *describe {
		stats, err := RunDescribePass(*outputDir, VisionConfig{
			Tier: *visionTier,
			// The watchdog is ON by default for the transcription tier: measured 3.7x faster on a
			// looping image with real content preserved, and an aborted reply is marked "loop_aborted"
			// so it can be audited. The describer does not loop and gains nothing, so it stays off.
			Watchdog:  *visionTier == TierOCR && !*noWatchdog,
			Model:     *visionModel,
			OllamaURL: *ollamaURL,
			MinBytes:  *visionMinBytes,
			Budget:    *visionBudget,
		})
		statsBytes, _ := json.MarshalIndent(stats, "", "  ")
		fmt.Printf("Vision describe pass over '%s':\n%s\n", *outputDir, statsBytes)
		if err != nil {
			fmt.Printf("Describe Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *runBench {
		report, err := runBenchmark(*inputPattern, *outputDir, *ollamaURL)
		if err != nil {
			fmt.Printf("Benchmark Error: %v\n", err)
			os.Exit(1)
		}
		printBenchmarkReport(report)

		reportPath := filepath.Join(*outputDir, "benchmark_report.json")
		reportBytes, _ := json.MarshalIndent(report, "", "  ")
		_ = os.WriteFile(reportPath, reportBytes, 0644)
		fmt.Printf("Wrote benchmark report JSON to '%s'\n", reportPath)
		return
	}

	fmt.Printf("Mika Documents Multimodal Cleaner (Go Engine)\n")
	fmt.Printf("Scanning input: %s ...\n\n", *inputPattern)

	var files []string
	err := filepath.Walk(*inputPattern, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if !info.IsDir() {
			ext := strings.ToLower(filepath.Ext(path))
			if ext != ".ds_store" && !strings.HasPrefix(info.Name(), ".") {
				files = append(files, path)
			}
		}
		return nil
	})

	if err != nil || len(files) == 0 {
		fmt.Printf("No matching document files found under '%s'\n", *inputPattern)
		os.Exit(1)
	}

	if err := os.MkdirAll(*outputDir, 0755); err != nil {
		fmt.Printf("Failed to create output directory: %v\n", err)
		os.Exit(1)
	}

	jsonlPath := filepath.Join(*outputDir, "mika_documents_training.jsonl")
	jsonlFile, err := os.Create(jsonlPath)
	if err != nil {
		fmt.Printf("Failed to create training dataset JSONL file: %v\n", err)
		os.Exit(1)
	}
	defer jsonlFile.Close()

	fmt.Printf("Found %d document file(s) to process...\n", len(files))

	successCount := 0
	for idx, path := range files {
		relPath, _ := filepath.Rel(*inputPattern, path)
		fmt.Printf("[%d/%d] Processing '%s'...\n", idx+1, len(files), relPath)

		doc, err := CleanDocument(path, *outputDir, *ollamaURL)
		if err != nil {
			fmt.Printf("  ERROR: %v\n", err)
			continue
		}

		baseName := sanitizeFilename(doc.Title)
		mdPath := filepath.Join(*outputDir, baseName+".md")
		if err := os.WriteFile(mdPath, []byte(doc.ToMarkdown()), 0644); err != nil {
			fmt.Printf("  ERROR writing Markdown: %v\n", err)
			continue
		}

		jsonPath := filepath.Join(*outputDir, baseName+".json")
		jsonBytes, _ := json.MarshalIndent(doc.ToDict(), "", "  ")
		if err := os.WriteFile(jsonPath, jsonBytes, 0644); err != nil {
			fmt.Printf("  ERROR writing JSON: %v\n", err)
			continue
		}

		pair := doc.ToTrainingPair()
		pairBytes, _ := json.Marshal(pair)
		jsonlFile.Write(append(pairBytes, '\n'))

		fmt.Printf("  -> Type: %s | Sections: %d | Tables: %d | Assets: %d\n",
			strings.ToUpper(doc.DocType), len(doc.Sections), len(doc.Tables), len(doc.Images))

		successCount++
	}

	fmt.Printf("\nWrote training instruction dataset to '%s'\n", jsonlPath)
	fmt.Printf("Successfully processed %d/%d document(s) into '%s'\n", successCount, len(files), *outputDir)
}
