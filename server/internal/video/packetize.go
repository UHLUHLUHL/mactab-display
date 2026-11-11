// Package video holds the platform-independent part of the protocol v2
// video sender: fragmenting access units with paced send offsets
// (section 3), the UDP sender, and choosing a codec level and size.
package video

import (
	"github.com/luke/android-mac/server/internal/protov2"
)

// wireOverhead is the IPv4 + UDP header size added to every datagram;
// pacing counts it so the planned rate matches what the air carries.
const wireOverhead = 28

// Frame is one encoded access unit, Annex-B, parameter sets included for
// keyframes (protocol v2 3.1).
type Frame struct {
	Data      []byte
	Keyframe  bool
	ParamSets bool
	CaptureUs int64 // Mac monotonic clock (mach_continuous_time) in µs
	ConfigID  uint16
}

// Packetizer assigns frameId and packetSeq and builds the datagrams of a
// frame. It is not safe for concurrent use.
type Packetizer struct {
	SessionID uint32
	// RateBps is the pacing rate used for sendOffsetUs (design doc 8:
	// several times the average bitrate, so a normal frame leaves in ~2 ms).
	RateBps int64

	frameID   uint32
	packetSeq uint32
}

// Packets returns the datagrams of f in send order and the planned send
// offset of each one in µs from the first.
func (p *Packetizer) Packets(f Frame) (pkts [][]byte, offsets []uint32) {
	n := (len(f.Data) + protov2.MaxVideoFragment - 1) / protov2.MaxVideoFragment
	if n == 0 {
		n = 1
	}
	p.frameID++
	offsets = make([]uint32, n)
	var bits int64
	for i := 0; i < n; i++ {
		offsets[i] = uint32(bits * 1_000_000 / p.RateBps)
		size := protov2.MaxVideoFragment
		if i == n-1 {
			size = len(f.Data) - i*protov2.MaxVideoFragment
		}
		bits += int64(size+protov2.VideoHeaderSize+wireOverhead) * 8
	}
	h := protov2.VideoHeader{
		FrameType:        protov2.FrameTypeRefP, // non-reference P is never claimed (3.2)
		SessionID:        p.SessionID,
		FrameID:          p.frameID,
		SendOffsetUs:     0,
		LastSendOffsetUs: offsets[n-1],
		ConfigID:         f.ConfigID,
		PacketCount:      uint16(n),
		CaptureTimeUs:    uint64(f.CaptureUs) & (1<<48 - 1),
	}
	if f.Keyframe {
		h.FrameType = protov2.FrameTypeIDR
		h.Flags |= protov2.FlagKeyframe
	}
	if f.ParamSets {
		h.Flags |= protov2.FlagParameterSets
	}
	pkts = make([][]byte, n)
	for i := 0; i < n; i++ {
		start := i * protov2.MaxVideoFragment
		end := start + protov2.MaxVideoFragment
		if end > len(f.Data) {
			end = len(f.Data)
		}
		p.packetSeq++
		h.PacketSeq = p.packetSeq
		h.PacketIndex = uint16(i)
		h.SendOffsetUs = offsets[i]
		buf := make([]byte, protov2.VideoHeaderSize+end-start)
		if err := h.MarshalTo(buf); err != nil {
			panic(err) // header fields are built above and always valid
		}
		copy(buf[protov2.VideoHeaderSize:], f.Data[start:end])
		pkts[i] = buf
	}
	return pkts, offsets
}
