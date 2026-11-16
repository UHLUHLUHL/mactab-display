package main

type pasteShortcutGate struct{ held bool }

func (p *pasteShortcutGate) filter(report [8]byte, prepare func() bool) [8]byte {
	if !containsUsage(report, 0x19) {
		p.held = false
		return report
	}
	shortcut := report[0]&0x11 != 0 && report[0]&0xee == 0
	if p.held || shortcut && prepare() {
		p.held = true
		for i := 2; i < len(report); i++ {
			if report[i] == 0x19 {
				report[i] = 0
			}
		}
	}
	return report
}
