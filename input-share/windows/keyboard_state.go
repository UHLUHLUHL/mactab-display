package main

// Language keys are pulses, not held keys. Some Windows IMEs omit keyUp.
// Existing modifiers and ordinary held keys survive both sides of the pulse.
func languagePulse(report [8]byte, usage byte) (pressed, released [8]byte, ok bool) {
	released = report
	for i := 2; i < 8; i++ {
		if released[i] == 0x90 || released[i] == 0x91 {
			released[i] = 0
		}
	}
	if usage != 0x90 && usage != 0x91 {
		return report, released, false
	}
	pressed = released
	for i := 2; i < 8; i++ {
		if pressed[i] == 0 {
			pressed[i] = usage
			return pressed, released, true
		}
	}
	return report, released, false
}
