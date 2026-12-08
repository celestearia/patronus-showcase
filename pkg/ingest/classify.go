// Surface-facet classification — tags each chunk with the operational surface its procedure lives on, so
// the multi-path retrieval layer (pkg/retrieval) can cluster distinct resolution paths and rank by
// friction ("path of least resistance").
//
// BUSINESS PURPOSE: populate the snapshot's `surface` column. Taxonomy (v2, domain-aware):
// spec_sheet | instrument_ui | instrument_ui_service | windows_os | cli | hardware_physical.
//
// v1 was naive keywords ("unplug") and bucketed ~98% of chunks into a single instrument_ui, which capped
// multi-path at ~2 paths. v2 uses domain ACTION patterns (CLI verbs, Windows artifacts, engineering
// terms, service-menu markers) and splits the instrument UI into standard vs. protected/service — so
// queries that span standard-UI, service-UI, OS, CLI, and hardware surface 3+ distinct paths.
//
// HONEST SCOPE: still a transparent RULE classifier, not ML. Accuracy is measured against a labelled
// fixture (classify_validation_test.go) — a real >95% gate needs human-labelled corpus chunks. Priority
// is most-specific-first; a chunk matching several surfaces takes the highest-priority (usually
// highest-friction) one, which is the safe bias for "path of least resistance" ranking.
// CRITICALITY: MED. Only regexp + strings.
package ingest

import (
	"regexp"
	"strings"
)

const defaultSurface = "instrument_ui"

// surfaceRules are checked in order; the first surface with any matching substring OR regexp wins.
var surfaceRules = []struct {
	surface  string
	keywords []string
	patterns []*regexp.Regexp
}{
	{
		surface: "spec_sheet",
		keywords: []string{"part number", "part no", "p/n", "cat no", "catalog", "catalogue",
			"specification", "datasheet", "dimensions", "material:", "psi", "rating:", "serial number"},
		patterns: []*regexp.Regexp{
			regexp.MustCompile(`\b\d+(\.\d+)?\s?nm\b`), // torque spec, e.g. "0.5 Nm"
			regexp.MustCompile(`\bpart\s*(#|no\.?|number)`),
		},
	},
	{
		surface: "cli",
		keywords: []string{"command prompt", "command line", "command-line", "powershell", "cmd.exe",
			"w32tm", "ipconfig", "netsh", "net start", "net stop", "sc config", "schtasks", "terminal",
			"run the command", "type the following command"},
		patterns: []*regexp.Regexp{regexp.MustCompile(`\.(bat|ps1|cmd)\b`)},
	},
	{
		surface: "windows_os",
		// strong Windows-OS artifacts only — plain "windows"/"desktop" over-match ("runs on Windows").
		keywords: []string{"control panel", "device manager", "task manager", "event viewer",
			"services.msc", "regedit", "registry editor", "windows explorer", "file explorer",
			"c:\\programdata", "c:\\program files"},
		patterns: []*regexp.Regexp{regexp.MustCompile(`\bc:\\`)}, // any C:\ path
	},
	{
		surface: "hardware_physical",
		keywords: []string{"potentiometer", "multimeter", "torque", "wrench", "screwdriver", "syringe",
			"chassis", "breaker", "fuse", "o-ring", "manifold", "valve", "pcb", "unplug",
			"disconnect the cable", "remove the panel", "remove the cover", "power cycle", "bleed"},
		patterns: []*regexp.Regexp{regexp.MustCompile(`\b(tp|r|j)\d{1,3}\b`)}, // test points / resistor / jumper refs, e.g. TP12, R47
	},
	{
		surface: "instrument_ui_service",
		keywords: []string{"service mode", "service pin", "service menu", "engineer mode",
			"calibration menu", "maintenance >", "maintenance ->", "advanced >", "advanced ->",
			"protected menu", "factory menu"},
	},
	{
		surface: "instrument_ui", // standard operator touchscreen (default)
		keywords: []string{"touchscreen", "on-screen", "settings menu", "home screen", "main menu",
			"tap ", "on the display", "instrument software"},
	},
}

// ClassifySurface returns the operational surface for a chunk's text (case-insensitive, priority-ordered).
// Falls back to instrument_ui when nothing matches — the common case and a safe default (procedures are on
// the instrument unless the text says otherwise).
func ClassifySurface(text string) string {
	if s := classifySurfaceStrict(text); s != "" {
		return s
	}
	return defaultSurface
}

// ClassifySurfaceStrict is ClassifySurface WITHOUT the instrument_ui default: it returns "" when the text
// matches no surface rule. Callers that must not treat the catch-all default as positive evidence of a UI/OS
// surface (e.g. the shared-platform clarify gate, which must not mistake unclassified protocol/chemistry text
// for a shared UI procedure) use this instead. Business purpose: separate "affirmatively a UI/OS chunk" from
// "unclassified". Criticality: MED. No dependencies beyond the shared surfaceRules table.
func ClassifySurfaceStrict(text string) string {
	return classifySurfaceStrict(text)
}

func classifySurfaceStrict(text string) string {
	low := strings.ToLower(text)
	for _, rule := range surfaceRules {
		for _, kw := range rule.keywords {
			if strings.Contains(low, kw) {
				return rule.surface
			}
		}
		for _, re := range rule.patterns {
			if re.MatchString(low) {
				return rule.surface
			}
		}
	}
	return ""
}
