package protov2

import (
	"encoding/binary"
	"math"
)

const (
	// InputHeaderSize is the common input message header size (spec 4.2).
	InputHeaderSize = 12
	// PenSampleSize is the size of one pen sample (spec 4.3).
	PenSampleSize = 40
	// PenStateSize is the full size of a PenState message.
	PenStateSize = InputHeaderSize + 8 + PenSampleSize
	// TimePingSize and TimePongSize are full message sizes (spec 5).
	TimePingSize = InputHeaderSize + 8
	TimePongSize = InputHeaderSize + 24

	penSamplesPrefix = InputHeaderSize + 4
	maxMessageSize   = 0xFFFF
)

// Input message types (spec 4.2). MsgTouch (0x03) is in touch.go.
const (
	MsgPenSamples byte = 0x01
	MsgPenState   byte = 0x02
	MsgInputReset byte = 0x04
	MsgTimePing   byte = 0x10
	MsgTimePong   byte = 0x11
)

// PenState events (spec 4.2).
const (
	PenProximityIn  byte = 1
	PenDown         byte = 2
	PenUp           byte = 3
	PenCancel       byte = 4
	PenProximityOut byte = 5
	PenButtonChange byte = 6
)

// Pen sample flag bits and tool types (spec 4.3).
const (
	SampleContact    byte = 1 << 0
	SampleHistorical byte = 1 << 1

	ToolPen    byte = 1
	ToolEraser byte = 2
)

// InputHeader is the common 12-byte header of every input message.
type InputHeader struct {
	MsgType   byte
	Length    uint16
	SessionID uint32
	ConfigID  uint16
}

// PenSample is one pen position sample.
type PenSample struct {
	StrokeID    uint32
	SampleSeq   uint32
	EventTimeUs int64
	X           float32
	Y           float32
	Pressure    float32
	Tilt        float32 // NaN when not reported
	Orientation float32 // NaN when not reported
	ToolType    byte
	Buttons     byte
	Flags       byte
}

// Contact reports whether the pen touched the screen for this sample.
func (s PenSample) Contact() bool { return s.Flags&SampleContact != 0 }

// Message is a decoded input message. Exactly one body field is set,
// selected by Header.MsgType.
type Message struct {
	Header   InputHeader
	Samples  []PenSample // MsgPenSamples
	Event    byte        // MsgPenState
	StateSeq uint32      // MsgPenState
	Sample   PenSample   // MsgPenState
	T1       int64       // MsgTimePing, MsgTimePong
	T2       int64       // MsgTimePong
	T3       int64       // MsgTimePong
	Touch    Touch       // MsgTouch

	// RecvUs is the Mac monotonic time (µs) at which the message was read, set by
	// the receiver for latency logs; it is not on the wire.
	RecvUs int64
}

func putHeader(buf []byte, msgType byte, length int, sessionID uint32, configID uint16) {
	buf[0] = Version
	buf[1] = msgType
	binary.BigEndian.PutUint16(buf[2:4], uint16(length))
	binary.BigEndian.PutUint32(buf[4:8], sessionID)
	binary.BigEndian.PutUint16(buf[8:10], configID)
	buf[10] = 0
	buf[11] = 0
}

func putF32(buf []byte, v float32) {
	bits := math.Float32bits(v)
	if math.IsNaN(float64(v)) { // always send the canonical quiet NaN
		bits = 0x7FC00000
	}
	binary.BigEndian.PutUint32(buf, bits)
}

func getF32(buf []byte) float32 {
	return math.Float32frombits(binary.BigEndian.Uint32(buf))
}

func putSample(buf []byte, s PenSample) {
	binary.BigEndian.PutUint32(buf[0:4], s.StrokeID)
	binary.BigEndian.PutUint32(buf[4:8], s.SampleSeq)
	binary.BigEndian.PutUint64(buf[8:16], uint64(s.EventTimeUs))
	putF32(buf[16:20], s.X)
	putF32(buf[20:24], s.Y)
	putF32(buf[24:28], s.Pressure)
	putF32(buf[28:32], s.Tilt)
	putF32(buf[32:36], s.Orientation)
	buf[36] = s.ToolType
	buf[37] = s.Buttons
	buf[38] = s.Flags
	buf[39] = 0
}

func getSample(buf []byte) PenSample {
	return PenSample{
		StrokeID:    binary.BigEndian.Uint32(buf[0:4]),
		SampleSeq:   binary.BigEndian.Uint32(buf[4:8]),
		EventTimeUs: int64(binary.BigEndian.Uint64(buf[8:16])),
		X:           getF32(buf[16:20]),
		Y:           getF32(buf[20:24]),
		Pressure:    getF32(buf[24:28]),
		Tilt:        getF32(buf[28:32]),
		Orientation: getF32(buf[32:36]),
		ToolType:    buf[36],
		Buttons:     buf[37],
		Flags:       buf[38],
	}
}

// MarshalPenState encodes a 60-byte PenState message.
func MarshalPenState(sessionID uint32, configID uint16, event byte, stateSeq uint32, s PenSample) []byte {
	buf := make([]byte, PenStateSize)
	putHeader(buf, MsgPenState, PenStateSize, sessionID, configID)
	buf[12] = event
	binary.BigEndian.PutUint32(buf[16:20], stateSeq)
	putSample(buf[20:], s)
	return buf
}

// MarshalPenSamples encodes a PenSamples message with 1..N samples.
func MarshalPenSamples(sessionID uint32, configID uint16, samples []PenSample) ([]byte, error) {
	n := len(samples)
	size := penSamplesPrefix + n*PenSampleSize
	if n == 0 || n > 255 || size > maxMessageSize {
		return nil, ErrSampleCount
	}
	buf := make([]byte, size)
	putHeader(buf, MsgPenSamples, size, sessionID, configID)
	buf[12] = byte(n)
	for i, s := range samples {
		putSample(buf[penSamplesPrefix+i*PenSampleSize:], s)
	}
	return buf, nil
}

// MarshalInputReset encodes a 12-byte InputReset message.
func MarshalInputReset(sessionID uint32, configID uint16) []byte {
	buf := make([]byte, InputHeaderSize)
	putHeader(buf, MsgInputReset, InputHeaderSize, sessionID, configID)
	return buf
}

// MarshalTimePing encodes a TimePing message.
func MarshalTimePing(sessionID uint32, configID uint16, t1 int64) []byte {
	buf := make([]byte, TimePingSize)
	putHeader(buf, MsgTimePing, TimePingSize, sessionID, configID)
	binary.BigEndian.PutUint64(buf[12:20], uint64(t1))
	return buf
}

// MarshalTimePong encodes a TimePong message.
func MarshalTimePong(sessionID uint32, configID uint16, t1, t2, t3 int64) []byte {
	buf := make([]byte, TimePongSize)
	putHeader(buf, MsgTimePong, TimePongSize, sessionID, configID)
	binary.BigEndian.PutUint64(buf[12:20], uint64(t1))
	binary.BigEndian.PutUint64(buf[20:28], uint64(t2))
	binary.BigEndian.PutUint64(buf[28:36], uint64(t3))
	return buf
}

// PeekLength returns the total message length from a header prefix.
// TCP readers use it to frame messages; it needs at least 4 bytes.
func PeekLength(buf []byte) (int, error) {
	if len(buf) < 4 {
		return 0, ErrShort
	}
	if buf[0] != Version {
		return 0, ErrVersion
	}
	n := int(binary.BigEndian.Uint16(buf[2:4]))
	if n < InputHeaderSize {
		return 0, ErrLength
	}
	return n, nil
}

// UnmarshalInput decodes exactly one input message. buf must contain the
// whole message and nothing else.
func UnmarshalInput(buf []byte) (Message, error) {
	var m Message
	if len(buf) < InputHeaderSize {
		return m, ErrShort
	}
	if buf[0] != Version {
		return m, ErrVersion
	}
	m.Header = InputHeader{
		MsgType:   buf[1],
		Length:    binary.BigEndian.Uint16(buf[2:4]),
		SessionID: binary.BigEndian.Uint32(buf[4:8]),
		ConfigID:  binary.BigEndian.Uint16(buf[8:10]),
	}
	if int(m.Header.Length) > len(buf) {
		return m, ErrShort
	}
	if int(m.Header.Length) != len(buf) {
		return m, ErrLength
	}
	switch m.Header.MsgType {
	case MsgPenSamples:
		if len(buf) < penSamplesPrefix {
			return m, ErrLength
		}
		n := int(buf[12])
		if n == 0 {
			return m, ErrSampleCount
		}
		if penSamplesPrefix+n*PenSampleSize != len(buf) {
			return m, ErrSampleCount
		}
		m.Samples = make([]PenSample, n)
		for i := range m.Samples {
			m.Samples[i] = getSample(buf[penSamplesPrefix+i*PenSampleSize:])
		}
	case MsgPenState:
		if len(buf) != PenStateSize {
			return m, ErrLength
		}
		m.Event = buf[12]
		m.StateSeq = binary.BigEndian.Uint32(buf[16:20])
		m.Sample = getSample(buf[20:])
	case MsgInputReset:
		if len(buf) != InputHeaderSize {
			return m, ErrLength
		}
	case MsgTouch:
		if len(buf) != TouchSize {
			return m, ErrLength
		}
		m.Touch = getTouch(buf)
	case MsgTimePing:
		if len(buf) != TimePingSize {
			return m, ErrLength
		}
		m.T1 = int64(binary.BigEndian.Uint64(buf[12:20]))
	case MsgTimePong:
		if len(buf) != TimePongSize {
			return m, ErrLength
		}
		m.T1 = int64(binary.BigEndian.Uint64(buf[12:20]))
		m.T2 = int64(binary.BigEndian.Uint64(buf[20:28]))
		m.T3 = int64(binary.BigEndian.Uint64(buf[28:36]))
	default:
		return m, ErrUnknownType
	}
	return m, nil
}
