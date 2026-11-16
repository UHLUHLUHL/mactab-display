package main

import "testing"

func TestProbeHandoffWaitsForSourceCaptureAndEscapeRelease(t *testing.T) {
	phase := probeWaitingForCancel
	if phase.advance(false, true, true, false) != probeWait {
		t.Fatal("started a second drag while Explorer still owned the mouse")
	}
	if phase.advance(true, true, true, false) != probeReleaseEscape {
		t.Fatal("did not release the cancellation key after source cancellation")
	}
	if phase.advance(true, true, true, false) != probeWait {
		t.Fatal("started the new drag with Escape still pressed")
	}
	if phase.advance(true, true, false, false) != probeResume || phase != probeDragging {
		t.Fatal("did not resume the same held-button gesture")
	}
	if phase.advance(true, true, false, false) != probeWait {
		t.Fatal("attempted to resume an already active native drag")
	}
}

func TestProbeHandoffCannotResumeAfterReleaseOrTimeout(t *testing.T) {
	for _, initial := range []probeHandoffPhase{probeWaitingForCancel, probeReleasingEscape} {
		phase := initial
		if phase.advance(true, false, false, false) != probeButtonReleased {
			t.Fatal("accepted a new gesture after the physical button was released")
		}
		if phase.advance(true, true, false, true) != probeCancelTimeout {
			t.Fatal("resumed after cancellation could not be confirmed in time")
		}
	}
}
