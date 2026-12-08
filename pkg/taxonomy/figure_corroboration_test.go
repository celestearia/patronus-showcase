package taxonomy

import (
	"strings"
	"testing"
)

// The specific image that shipped as the CMOS battery must never come back for that part.
func TestTheKnockoutHoleIsNotTheCMOSBattery(t *testing.T) {
	fig, ok := Default.FigureFor("cmos-battery", "")
	if !ok {
		t.Fatal("cmos-battery has no generic figure")
	}
	if strings.HasPrefix(fig.Image, "SW3.1_Upgrade_Instructions") {
		t.Errorf("the CMOS battery figure is back on the LAN-cable upgrade sheet: %q", fig.Image)
	}
}
