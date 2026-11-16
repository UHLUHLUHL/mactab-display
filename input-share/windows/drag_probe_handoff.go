package main

type probeHandoffPhase uint8

const (
	probeIdle probeHandoffPhase = iota
	probeWaitingForCancel
	probeReleasingEscape
	probeDragging
)

type probeHandoffAction uint8

const (
	probeWait probeHandoffAction = iota
	probeReleaseEscape
	probeResume
	probeButtonReleased
	probeCancelTimeout
)

// DragLeave alone says nothing about whether Explorer's source loop ended.
// Resume only after its capture is observably released, while the original
// mouse button is still held and our cancellation key has been released.
func (phase *probeHandoffPhase) advance(captureReleased, buttonDown, escapeDown, expired bool) probeHandoffAction {
	if *phase != probeWaitingForCancel && *phase != probeReleasingEscape {
		return probeWait
	}
	if !buttonDown {
		return probeButtonReleased
	}
	if expired {
		return probeCancelTimeout
	}
	if !captureReleased {
		return probeWait
	}
	if *phase == probeWaitingForCancel {
		*phase = probeReleasingEscape
		return probeReleaseEscape
	}
	if escapeDown {
		return probeWait
	}
	*phase = probeDragging
	return probeResume
}
