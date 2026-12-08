package ingest

import (
	"slices"
	"testing"
)

// classifierValidation is a labelled set for measuring the surface classifier's precision/recall (the
// "empirical accuracy" gate). HONEST SCOPE: these are hand-authored, representative-but-SYNTHETIC examples
// — clear cases that exercise each surface's domain patterns. They gate against regressions and prove the
// framework, but they are NOT the real accuracy: a production >95% gate needs a set of hand-labelled REAL
// corpus chunks (Level IV manuals + Salesforce notes), which only a domain human can label. That set,
// once it exists, drops in here unchanged.
var classifierValidation = []struct {
	text    string
	surface string
}{
	// spec_sheet
	{"Part number PA-400, quantity 1, material PEEK.", "spec_sheet"},
	{"See the datasheet for the O-ring dimensions and P/N.", "spec_sheet"},
	{"Torque the manifold bolts to 0.5 Nm.", "spec_sheet"},
	{"Cat No 12345 — rating: 250 psi.", "spec_sheet"},
	{"The serial number is printed on the rear panel.", "spec_sheet"},
	// instrument_ui (standard)
	{"On the touchscreen, tap Settings then Date & Time.", "instrument_ui"},
	{"From the home screen, tap Start to begin the run.", "instrument_ui"},
	{"Use the on-screen main menu to select the protocol.", "instrument_ui"},
	{"The instrument software shows a banner on the display.", "instrument_ui"},
	// instrument_ui_service
	{"Enter Service Mode using the service PIN, then open the calibration menu.", "instrument_ui_service"},
	{"Navigate Maintenance -> Advanced -> Sensor Calibration in the service menu.", "instrument_ui_service"},
	{"The protected factory menu requires engineer mode.", "instrument_ui_service"},
	// windows_os
	{"Open Control Panel and go to Device Manager.", "windows_os"},
	{"Launch services.msc and restart the Acme service.", "windows_os"},
	{"Copy the logs from C:\\ProgramData\\Acme\\logs.", "windows_os"},
	{"Open the Registry Editor and check the key.", "windows_os"},
	// cli
	{"Run w32tm /resync from an elevated command prompt.", "cli"},
	{"Type ipconfig /flushdns in cmd.exe.", "cli"},
	{"Execute net stop then net start for the service.", "cli"},
	{"Double-click sync.ps1 to run the PowerShell script.", "cli"},
	// hardware_physical
	{"Unplug the power cable and remove the panel with a screwdriver.", "hardware_physical"},
	{"Adjust potentiometer R47 while measuring with a multimeter.", "hardware_physical"},
	{"Flip the rear breaker switch and replace the fuse.", "hardware_physical"},
	{"Bleed the fluidic valve on the manifold.", "hardware_physical"},
}

// The classifier must hit a high accuracy on the labelled set, and no class may collapse (0 recall).
func TestClassifierAccuracy(t *testing.T) {
	// confusion[actual][predicted]
	confusion := map[string]map[string]int{}
	correct := 0
	for _, ex := range classifierValidation {
		got := ClassifySurface(ex.text)
		if confusion[ex.surface] == nil {
			confusion[ex.surface] = map[string]int{}
		}
		confusion[ex.surface][got]++
		if got == ex.surface {
			correct++
		}
	}
	accuracy := float64(correct) / float64(len(classifierValidation))
	t.Logf("classifier accuracy on the labelled fixture: %.1f%% (%d/%d)", accuracy*100, correct, len(classifierValidation))

	// per-class recall, sorted for stable output
	classes := make([]string, 0, len(confusion))
	for c := range confusion {
		classes = append(classes, c)
	}
	slices.Sort(classes)
	for _, c := range classes {
		total, hit := 0, confusion[c][c]
		for _, n := range confusion[c] {
			total += n
		}
		recall := float64(hit) / float64(total)
		t.Logf("  %-22s recall %.0f%% (%d/%d)", c, recall*100, hit, total)
		if hit == 0 {
			t.Errorf("class %q has 0 recall — it collapses entirely into another surface", c)
		}
	}

	// Gate: the synthetic set is clear, so this is a high bar; a regression that mis-buckets clear
	// examples trips it. (Real-corpus accuracy is a separate, human-labelled gate — see the file header.)
	const floor = 0.90
	if accuracy < floor {
		t.Errorf("classifier accuracy %.1f%% < %.0f%% floor on the labelled fixture", accuracy*100, floor*100)
	}
}
