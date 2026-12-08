package ingest

import "testing"

// Each surface's domain patterns classify clear examples correctly.
func TestClassifySurfaceV2(t *testing.T) {
	cases := map[string]string{
		"Open the Settings menu on the touchscreen and tap Start.":               "instrument_ui",
		"Enter Service Mode via the calibration menu (service PIN required).":    "instrument_ui_service",
		"Run w32tm /resync from an elevated command prompt.":                     "cli",
		"type ipconfig /flushdns in cmd.exe":                                     "cli",
		"double-click reset.bat":                                                 "cli",
		"Open Control Panel, then Device Manager.":                               "windows_os",
		"copy the file to C:\\ProgramData\\Acme\\config":                         "windows_os",
		"Loosen the bleed valve and adjust potentiometer R47 with a multimeter.": "hardware_physical",
		"unplug the power cable and remove the panel":                            "hardware_physical",
		"Part number PA-400; material: PEEK.":                                    "spec_sheet",
		"torque the fitting to 0.5 Nm":                                           "spec_sheet",
		"Some generic prose with no operational cue at all.":                     "instrument_ui", // default
		"": "instrument_ui",
	}
	for text, want := range cases {
		if got := ClassifySurface(text); got != want {
			t.Errorf("ClassifySurface(%.48q) = %q, want %q", text, got, want)
		}
	}
}

// Priority: a spec cue outranks a UI cue; a CLI cue outranks a Windows cue when both appear.
func TestClassifySurfacePriority(t *testing.T) {
	if got := ClassifySurface("On the touchscreen, look up the part number in the catalog."); got != "spec_sheet" {
		t.Errorf("spec should outrank instrument_ui, got %q", got)
	}
	if got := ClassifySurface("Open a command prompt from the Windows Control Panel and run netsh."); got != "cli" {
		t.Errorf("cli should outrank windows_os, got %q", got)
	}
	if got := ClassifySurface("From the service menu on the touchscreen, tap Start."); got != "instrument_ui_service" {
		t.Errorf("service-menu should outrank standard instrument_ui, got %q", got)
	}
}
