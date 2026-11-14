package main

import "time"

const desktopProtocol = 2
const entryTimeout = 350 * time.Millisecond
const activeLease = 700 * time.Millisecond
const idleLease = 5 * time.Second

type controlPhase uint8

const (
	localControl controlPhase = iota
	enteringPeer
	sendingToPeer
	receivingFromPeer
)

// Only the session event loop owns this state. Epochs are scoped by source.
type controlOwner struct {
	phase                                    controlPhase
	epoch, nextEpoch, lastIncoming, sequence uint64
	started                                  time.Time
}

func (o *controlOwner) begin(now time.Time) uint64 {
	o.nextEpoch++
	if o.nextEpoch == 0 {
		o.nextEpoch++
	}
	o.phase, o.epoch, o.sequence, o.started = enteringPeer, o.nextEpoch, 0, now
	return o.epoch
}
func (o *controlOwner) acknowledge(epoch uint64, now time.Time) bool {
	if o.phase != enteringPeer || o.epoch != epoch || now.Sub(o.started) > entryTimeout {
		return false
	}
	o.phase = sendingToPeer
	return true
}
func (o *controlOwner) accept(epoch uint64) bool {
	if epoch == 0 || epoch <= o.lastIncoming {
		return false
	}
	o.lastIncoming = epoch
	o.phase, o.epoch, o.sequence = receivingFromPeer, epoch, 0
	return true
}
func (o *controlOwner) input(epoch, sequence uint64) bool {
	if o.phase != receivingFromPeer || epoch != o.epoch || sequence <= o.sequence {
		return false
	}
	o.sequence = sequence
	return true
}
func (o *controlOwner) clear() { o.phase, o.epoch, o.sequence = localControl, 0, 0 }
