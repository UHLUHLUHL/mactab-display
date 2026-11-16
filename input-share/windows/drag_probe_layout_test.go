package main

import "testing"

func TestProbeOpensOnPointedLGInsteadOfHiddenPrimaryDell(t *testing.T) {
	screen := VirtualScreen{Left: -2560, Width: 4480, Height: 1440}
	monitors := []MonitorInfo{{ID: "LG", X: 0, Width: 2560, Height: 1440}, {ID: "Dell", X: 2560, Width: 1920, Height: 1080, Primary: true}}
	x, y := probeWindowPosition(screen, monitors, -1200, 600)
	if x >= 0 || x < -2560 || y < 0 || y+probeWindowHeight > 1440 {
		t.Fatalf("probe escaped pointed LG: %d,%d", x, y)
	}
}
