// Package protov2 implements the MacTab protocol v2 wire formats.
//
// Spec: docs/mactab/protocol-v2.md. All multi-byte values are big-endian.
package protov2

import (
	"encoding/binary"
	"errors"
)

// Version is the protocol version carried in every v2 header.
const Version = 2

const (
	// VideoHeaderSize is the size of the v2 video packet header (spec 3.2).
	VideoHeaderSize = 36
	// MaxUDPPayload is the UDP payload budget per video packet.
	MaxUDPPayload = 1400
	// MaxVideoFragment is the maximum frame bytes carried by one packet.
	MaxVideoFragment = MaxUDPPayload - VideoHeaderSize

	maxCaptureTime = 1<<48 - 1
)

// Video header flag bits.
const (
	FlagKeyframe      byte = 1 << 0
	FlagParameterSets byte = 1 << 1
)

// Frame types (spec 3.2). Values 0x01 and 0x02 are reused from v1.
const (
	FrameTypeIDR     byte = 0x01
	FrameTypeRefP    byte = 0x02
	FrameTypeNonRefP byte = 0x04
)

// Errors returned by decoders.
var (
	ErrShort       = errors.New("protov2: buffer too short")
	ErrVersion     = errors.New("protov2: unsupported version")
	ErrLength      = errors.New("protov2: length mismatch")
	ErrPacketIndex = errors.New("protov2: packetIndex out of range")
	ErrUnknownType = errors.New("protov2: unknown message type")
	ErrSampleCount = errors.New("protov2: invalid sample count")
	ErrCaptureTime = errors.New("protov2: captureTimeUs exceeds 48 bits")
)

// VideoHeader is the 36-byte header that precedes every video fragment.
type VideoHeader struct {
	Flags            byte
	FrameType        byte
	SessionID        uint32
	FrameID          uint32
	PacketSeq        uint32
	SendOffsetUs     uint32
	LastSendOffsetUs uint32
	ConfigID         uint16
	PacketIndex      uint16
	PacketCount      uint16
	CaptureTimeUs    uint64 // only the low 48 bits are transmitted
}

// MarshalTo writes the header into buf, which must be at least
// VideoHeaderSize bytes long.
func (h *VideoHeader) MarshalTo(buf []byte) error {
	if len(buf) < VideoHeaderSize {
		return ErrShort
	}
	if h.CaptureTimeUs > maxCaptureTime {
		return ErrCaptureTime
	}
	if h.PacketIndex >= h.PacketCount {
		return ErrPacketIndex
	}
	buf[0] = Version
	buf[1] = h.Flags
	buf[2] = h.FrameType
	buf[3] = 0
	binary.BigEndian.PutUint32(buf[4:8], h.SessionID)
	binary.BigEndian.PutUint32(buf[8:12], h.FrameID)
	binary.BigEndian.PutUint32(buf[12:16], h.PacketSeq)
	binary.BigEndian.PutUint32(buf[16:20], h.SendOffsetUs)
	binary.BigEndian.PutUint32(buf[20:24], h.LastSendOffsetUs)
	binary.BigEndian.PutUint16(buf[24:26], h.ConfigID)
	binary.BigEndian.PutUint16(buf[26:28], h.PacketIndex)
	binary.BigEndian.PutUint16(buf[28:30], h.PacketCount)
	ct := h.CaptureTimeUs
	for i := 35; i >= 30; i-- {
		buf[i] = byte(ct)
		ct >>= 8
	}
	return nil
}

// Marshal returns the header as a new 36-byte slice.
func (h *VideoHeader) Marshal() ([]byte, error) {
	buf := make([]byte, VideoHeaderSize)
	if err := h.MarshalTo(buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// UnmarshalVideoHeader parses the header at the start of a video packet.
func UnmarshalVideoHeader(buf []byte) (VideoHeader, error) {
	var h VideoHeader
	if len(buf) < VideoHeaderSize {
		return h, ErrShort
	}
	if buf[0] != Version {
		return h, ErrVersion
	}
	h.Flags = buf[1]
	h.FrameType = buf[2]
	h.SessionID = binary.BigEndian.Uint32(buf[4:8])
	h.FrameID = binary.BigEndian.Uint32(buf[8:12])
	h.PacketSeq = binary.BigEndian.Uint32(buf[12:16])
	h.SendOffsetUs = binary.BigEndian.Uint32(buf[16:20])
	h.LastSendOffsetUs = binary.BigEndian.Uint32(buf[20:24])
	h.ConfigID = binary.BigEndian.Uint16(buf[24:26])
	h.PacketIndex = binary.BigEndian.Uint16(buf[26:28])
	h.PacketCount = binary.BigEndian.Uint16(buf[28:30])
	var ct uint64
	for i := 30; i < 36; i++ {
		ct = ct<<8 | uint64(buf[i])
	}
	h.CaptureTimeUs = ct
	if h.PacketIndex >= h.PacketCount {
		return h, ErrPacketIndex
	}
	return h, nil
}
