package main

const probeWindowWidth, probeWindowHeight = 720, 440

// Windows can still regard the Dell as primary while it is showing the Mac.
// Place this diagnostic on the monitor the user is actually pointing at.
func probeWindowPosition(screen VirtualScreen, monitors []MonitorInfo, cursorX, cursorY int) (int, int) {
	chosen := MonitorInfo{Width: screen.Width, Height: screen.Height}
	for _, m := range monitors {
		if m.Primary {
			chosen = m
		}
	}
	for _, m := range monitors {
		left, top := screen.Left+m.X, screen.Top+m.Y
		if cursorX >= left && cursorX < left+m.Width && cursorY >= top && cursorY < top+m.Height {
			chosen = m
			break
		}
	}
	dx, dy := (chosen.Width-probeWindowWidth)/2, (chosen.Height-probeWindowHeight)/2
	if dx < 16 {
		dx = 16
	}
	if dy < 16 {
		dy = 16
	}
	return screen.Left + chosen.X + dx, screen.Top + chosen.Y + dy
}
