package protov2

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

const vectorsPath = "../../../testvectors/protocol-v2/vectors.json"

type vectorFile struct {
	Valid []struct {
		Name   string          `json:"name"`
		Kind   string          `json:"kind"`
		Fields json.RawMessage `json:"fields"`
		Size   int             `json:"size"`
		Hex    string          `json:"hex"`
	} `json:"valid"`
	Invalid []struct {
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		Reason string `json:"reason"`
		Hex    string `json:"hex"`
	} `json:"invalid"`
}

// jsonFloat accepts a JSON number or the string "NaN".
type jsonFloat float32

func (f *jsonFloat) UnmarshalJSON(b []byte) error {
	if string(b) == `"NaN"` {
		*f = jsonFloat(math.NaN())
		return nil
	}
	var v float64
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*f = jsonFloat(v)
	return nil
}

type sampleFields struct {
	StrokeID    uint32    `json:"strokeId"`
	SampleSeq   uint32    `json:"sampleSeq"`
	EventTimeUs int64     `json:"eventTimeUs"`
	X           jsonFloat `json:"x"`
	Y           jsonFloat `json:"y"`
	Pressure    jsonFloat `json:"pressure"`
	Tilt        jsonFloat `json:"tilt"`
	Orientation jsonFloat `json:"orientation"`
	ToolType    byte      `json:"toolType"`
	Buttons     byte      `json:"buttons"`
	Flags       byte      `json:"flags"`
}

func (s sampleFields) sample() PenSample {
	return PenSample{
		StrokeID: s.StrokeID, SampleSeq: s.SampleSeq, EventTimeUs: s.EventTimeUs,
		X: float32(s.X), Y: float32(s.Y), Pressure: float32(s.Pressure),
		Tilt: float32(s.Tilt), Orientation: float32(s.Orientation),
		ToolType: s.ToolType, Buttons: s.Buttons, Flags: s.Flags,
	}
}

type inputFields struct {
	SessionID uint32         `json:"sessionId"`
	ConfigID  uint16         `json:"configId"`
	Event     byte           `json:"event"`
	StateSeq  uint32         `json:"stateSeq"`
	Sample    sampleFields   `json:"sample"`
	Samples   []sampleFields `json:"samples"`
	T1        int64          `json:"t1"`
	T2        int64          `json:"t2"`
	T3        int64          `json:"t3"`
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	data, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var vf vectorFile
	if err := json.Unmarshal(data, &vf); err != nil {
		t.Fatalf("parse vectors: %v", err)
	}
	if len(vf.Valid) == 0 || len(vf.Invalid) == 0 {
		t.Fatal("vector file has no entries")
	}
	return vf
}

// sameSample compares samples bit-for-bit so that NaN fields match.
func sameSample(a, b PenSample) bool {
	f := func(x, y float32) bool { return math.Float32bits(x) == math.Float32bits(y) }
	return a.StrokeID == b.StrokeID && a.SampleSeq == b.SampleSeq &&
		a.EventTimeUs == b.EventTimeUs && f(a.X, b.X) && f(a.Y, b.Y) &&
		f(a.Pressure, b.Pressure) && f(a.Tilt, b.Tilt) && f(a.Orientation, b.Orientation) &&
		a.ToolType == b.ToolType && a.Buttons == b.Buttons && a.Flags == b.Flags
}

func TestValidVectors(t *testing.T) {
	vf := loadVectors(t)
	for _, v := range vf.Valid {
		t.Run(v.Name, func(t *testing.T) {
			want, err := hex.DecodeString(v.Hex)
			if err != nil {
				t.Fatal(err)
			}
			if len(want) != v.Size {
				t.Fatalf("size field %d, hex has %d bytes", v.Size, len(want))
			}
			var got []byte
			switch v.Kind {
			case "video_header":
				var h VideoHeader
				if err := json.Unmarshal(v.Fields, &h); err != nil {
					t.Fatal(err)
				}
				got, err = h.Marshal()
				if err != nil {
					t.Fatal(err)
				}
				back, err := UnmarshalVideoHeader(want)
				if err != nil {
					t.Fatalf("decode: %v", err)
				}
				if back != h {
					t.Fatalf("decode mismatch:\n got %+v\nwant %+v", back, h)
				}
			default:
				var f inputFields
				if err := json.Unmarshal(v.Fields, &f); err != nil {
					t.Fatal(err)
				}
				switch v.Kind {
				case "pen_state":
					got = MarshalPenState(f.SessionID, f.ConfigID, f.Event, f.StateSeq, f.Sample.sample())
				case "pen_samples":
					ss := make([]PenSample, len(f.Samples))
					for i := range f.Samples {
						ss[i] = f.Samples[i].sample()
					}
					got, err = MarshalPenSamples(f.SessionID, f.ConfigID, ss)
					if err != nil {
						t.Fatal(err)
					}
				case "input_reset":
					got = MarshalInputReset(f.SessionID, f.ConfigID)
				case "time_ping":
					got = MarshalTimePing(f.SessionID, f.ConfigID, f.T1)
				case "time_pong":
					got = MarshalTimePong(f.SessionID, f.ConfigID, f.T1, f.T2, f.T3)
				default:
					t.Fatalf("unknown kind %q", v.Kind)
				}
				m, err := UnmarshalInput(want)
				if err != nil {
					t.Fatalf("decode: %v", err)
				}
				if m.Header.SessionID != f.SessionID || m.Header.ConfigID != f.ConfigID {
					t.Fatalf("header mismatch: %+v", m.Header)
				}
				switch v.Kind {
				case "pen_state":
					if m.Event != f.Event || m.StateSeq != f.StateSeq || !sameSample(m.Sample, f.Sample.sample()) {
						t.Fatalf("pen state mismatch: %+v", m)
					}
				case "pen_samples":
					if len(m.Samples) != len(f.Samples) {
						t.Fatalf("sample count %d, want %d", len(m.Samples), len(f.Samples))
					}
					for i := range f.Samples {
						if !sameSample(m.Samples[i], f.Samples[i].sample()) {
							t.Fatalf("sample %d mismatch: %+v", i, m.Samples[i])
						}
					}
				case "time_ping", "time_pong":
					if m.T1 != f.T1 || m.T2 != f.T2 || m.T3 != f.T3 {
						t.Fatalf("time mismatch: %+v", m)
					}
				}
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("encode mismatch:\n got %x\nwant %x", got, want)
			}
		})
	}
}

func TestInvalidVectors(t *testing.T) {
	vf := loadVectors(t)
	for _, v := range vf.Invalid {
		t.Run(v.Name, func(t *testing.T) {
			data, err := hex.DecodeString(v.Hex)
			if err != nil {
				t.Fatal(err)
			}
			switch v.Kind {
			case "video_header":
				_, err = UnmarshalVideoHeader(data)
			case "input":
				_, err = UnmarshalInput(data)
			default:
				t.Fatalf("unknown kind %q", v.Kind)
			}
			if err == nil {
				t.Fatalf("decoder accepted invalid vector (%s)", v.Reason)
			}
		})
	}
}
