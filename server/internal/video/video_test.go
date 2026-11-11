package video

import (
	"bytes"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/luke/android-mac/server/internal/protov2"
)

func TestPacketsFragmentAndPace(t *testing.T) {
	p := Packetizer{SessionID: 17, RateBps: 100_000_000}
	data := bytes.Repeat([]byte{0xAB}, protov2.MaxVideoFragment*2+10)
	pkts, offsets := p.Packets(Frame{Data: data, Keyframe: true, ParamSets: true, CaptureUs: 1 << 50, ConfigID: 3})
	if len(pkts) != 3 {
		t.Fatalf("%d packets", len(pkts))
	}
	var joined []byte
	for i, b := range pkts {
		h, err := protov2.UnmarshalVideoHeader(b)
		if err != nil {
			t.Fatal(err)
		}
		if h.FrameID != 1 || h.PacketSeq != uint32(i+1) || h.PacketIndex != uint16(i) || h.PacketCount != 3 ||
			h.ConfigID != 3 || h.SessionID != 17 || h.FrameType != protov2.FrameTypeIDR ||
			h.Flags != protov2.FlagKeyframe|protov2.FlagParameterSets {
			t.Fatalf("packet %d header %+v", i, h)
		}
		if h.SendOffsetUs != offsets[i] || h.LastSendOffsetUs != offsets[2] {
			t.Fatalf("offsets %+v vs %v", h, offsets)
		}
		if h.CaptureTimeUs != 0 { // 1<<50 keeps only the low 48 bits
			t.Fatalf("capture %d", h.CaptureTimeUs)
		}
		joined = append(joined, b[protov2.VideoHeaderSize:]...)
	}
	if !bytes.Equal(joined, data) {
		t.Fatal("payload mismatch")
	}
	// 1428 bytes on the wire at 100 Mbps is 114.24 µs per full packet.
	if offsets[0] != 0 || offsets[1] != 114 || offsets[2] != 228 {
		t.Fatalf("offsets %v", offsets)
	}
	pkts, _ = p.Packets(Frame{Data: []byte{1, 2, 3}})
	h, _ := protov2.UnmarshalVideoHeader(pkts[0])
	if h.FrameID != 2 || h.PacketSeq != 4 || h.FrameType != protov2.FrameTypeRefP || h.Flags != 0 || h.LastSendOffsetUs != 0 {
		t.Fatalf("second frame %+v", h)
	}
}

func TestH264Level(t *testing.T) {
	for _, c := range []struct {
		w, h, fps int
		want      string
	}{
		{1920, 1200, 120, "5.2"}, // design doc table
		{1920, 1198, 120, "5.2"},
		{1920, 1200, 60, "5.0"},
		{2960, 1848, 60, "5.2"},  // 21460 MB × 60 = 1.29M MB/s > 5.1
		{2960, 1848, 120, "6.0"}, // why native 120 fps is HEVC-only in the design
	} {
		got, err := H264Level(c.w, c.h, c.fps)
		if err != nil || got != c.want {
			t.Errorf("%dx%d@%d = %q %v, want %s", c.w, c.h, c.fps, got, err, c.want)
		}
	}
}

func TestFitEven(t *testing.T) {
	if w, h := FitEven(2960, 1848, 1920, 1200); w != 1920 || h != 1198 {
		t.Fatalf("%dx%d", w, h)
	}
	if w, h := FitEven(1000, 600, 1920, 1200); w != 1000 || h != 600 {
		t.Fatalf("no upscale: %dx%d", w, h)
	}
}

func TestHEVCLevel(t *testing.T) {
	for _, c := range []struct {
		w, h, fps int
		want      string
	}{
		{1920, 1198, 120, "5.1"},
		{2220, 1386, 120, "5.1"},
		{2960, 1848, 60, "5.1"},
		{2960, 1848, 120, "5.2"}, // native 120 fps fits HEVC 5.2, not H.264 5.2
	} {
		got, err := HEVCLevel(c.w, c.h, c.fps)
		if err != nil || got != c.want {
			t.Errorf("%dx%d@%d = %q %v, want %s", c.w, c.h, c.fps, got, err, c.want)
		}
	}
}

func TestChoose(t *testing.T) {
	dec := []Decoder{{Codec: "hevc", MaxLevel: "6.0"}, {Codec: "h264", MaxLevel: "5.2", LowLatency: true}}
	rates := []float64{60.000004, 120.00001}
	c, err := Choose(2960, 1848, rates, dec, 1920, 1200, 120, CodecAuto)
	if err != nil || c != (Choice{"hevc", "main", 1920, 1198, 120, "5.1"}) {
		t.Fatalf("auto prefers HEVC: %+v %v", c, err)
	}
	c, err = Choose(2960, 1848, rates, dec, 1920, 1200, 120, CodecH264)
	if err != nil || c != (Choice{"h264", "high", 1920, 1198, 120, "5.2"}) {
		t.Fatalf("forced h264: %+v %v", c, err)
	}
	// Native size at 120: H.264 needs 6.0, so only HEVC keeps 120 fps.
	c, err = Choose(2960, 1848, rates, dec, 2960, 1848, 120, CodecAuto)
	if err != nil || c != (Choice{"hevc", "main", 2960, 1848, 120, "5.2"}) {
		t.Fatalf("native: %+v %v", c, err)
	}
	c, err = Choose(2960, 1848, rates, dec, 2960, 1848, 120, CodecH264)
	if err != nil || c.FPS != 60 || c.Level != "5.2" {
		t.Fatalf("native h264 drops to 60: %+v %v", c, err)
	}
	// A tablet decoding H.264 6.2 does not lift the Mac encoder limit.
	c, err = Choose(2960, 1848, rates, []Decoder{{Codec: "h264", MaxLevel: "6.2"}}, 2960, 1848, 120, CodecAuto)
	if err != nil || c.FPS != 60 || c.Level != "5.2" {
		t.Fatalf("h264 6.2 tablet: %+v %v", c, err)
	}
	// HEVC decoder too weak for 120: auto takes 120 fps H.264 over 60 fps HEVC.
	weak := []Decoder{{Codec: "hevc", MaxLevel: "4.1"}, {Codec: "h264", MaxLevel: "5.2"}}
	c, err = Choose(2960, 1848, rates, weak, 1920, 1200, 120, CodecAuto)
	if err != nil || c.Codec != "h264" || c.FPS != 120 {
		t.Fatalf("weak hevc: %+v %v", c, err)
	}
	// Decoder capped at 5.1: 120 fps does not fit, fall back to 60.
	c, err = Choose(2960, 1848, nil, []Decoder{{Codec: "h264", MaxLevel: "5.1"}}, 1920, 1200, 120, CodecAuto)
	if err != nil || c.FPS != 60 || c.Level != "5.0" {
		t.Fatalf("%+v %v", c, err)
	}
	// 60 Hz panel.
	c, _ = Choose(2960, 1848, []float64{60}, dec, 1920, 1200, 120, CodecAuto)
	if c.FPS != 60 {
		t.Fatalf("%+v", c)
	}
	if _, err := Choose(2960, 1848, nil, []Decoder{{Codec: "hevc", MaxLevel: "6.0"}}, 1920, 1200, 120, CodecH264); err == nil {
		t.Fatal("forced h264 without an h264 decoder accepted")
	}
	if _, err := Choose(2960, 1848, nil, dec, 1920, 1200, 120, "vp9"); err == nil {
		t.Fatal("unknown codec accepted")
	}
}

func TestSenderPacesInOrder(t *testing.T) {
	rx, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rx.Close()
	tx, err := net.Dial("udp", rx.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	// 8 Mbps: each full packet takes ~1.4 ms, so 4 packets span ~4.3 ms.
	s := NewSender(tx, 9, 8_000_000)
	defer s.Close()
	start := time.Now()
	s.Enqueue(Frame{Data: make([]byte, protov2.MaxVideoFragment*4)})
	s.Enqueue(Frame{Data: []byte{1}})
	if b := s.Backlog(); b < 3*time.Millisecond {
		t.Fatalf("backlog %v", b)
	}
	buf := make([]byte, 2048)
	var seqs []uint32
	var last time.Time
	rx.SetReadDeadline(time.Now().Add(2 * time.Second))
	for len(seqs) < 5 {
		n, _, err := rx.ReadFrom(buf)
		if err != nil {
			t.Fatal(err)
		}
		h, _ := protov2.UnmarshalVideoHeader(buf[:n])
		seqs = append(seqs, h.PacketSeq)
		if len(seqs) == 4 {
			last = time.Now()
		}
	}
	for i, s := range seqs {
		if s != uint32(i+1) {
			t.Fatalf("order %v", seqs)
		}
	}
	if d := last.Sub(start); d < 4*time.Millisecond {
		t.Fatalf("frame left in %v, not paced", d)
	}
}

func TestLadder(t *testing.T) {
	dec := []Decoder{{Codec: "hevc", MaxLevel: "6.2"}, {Codec: "h264", MaxLevel: "6.2"}}
	rates := []float64{60, 120}
	str := func(l []Choice) string {
		var s []string
		for _, c := range l {
			s = append(s, fmt.Sprintf("%s %dx%d@%d", c.Codec, c.Width, c.Height, c.FPS))
		}
		return strings.Join(s, ", ")
	}
	l, err := Ladder(2960, 1848, rates, dec, 2960, 1848, 120, CodecAuto, PriorityMotion)
	if err != nil {
		t.Fatal(err)
	}
	want := "hevc 2960x1848@120, hevc 2560x1598@120, hevc 2220x1386@120, hevc 1920x1198@120, hevc 1600x998@120, hevc 1480x924@120, hevc 1480x924@60"
	if got := str(l); got != want {
		t.Errorf("motion ladder\n got %s\nwant %s", got, want)
	}
	l, _ = Ladder(2960, 1848, rates, dec, 2960, 1848, 120, CodecAuto, PriorityClarity)
	want = "hevc 2960x1848@120, hevc 2960x1848@60, hevc 2560x1598@60, hevc 2220x1386@60, hevc 1920x1198@60, hevc 1600x998@60, hevc 1480x924@60"
	if got := str(l); got != want {
		t.Errorf("clarity ladder\n got %s\nwant %s", got, want)
	}
	// A size cap starts the ladder lower.
	l, _ = Ladder(2960, 1848, rates, dec, 1920, 1200, 120, CodecAuto, PriorityMotion)
	if l[0].Width != 1920 || l[1].Width != 1600 {
		t.Errorf("capped ladder %s", str(l))
	}
	if b := NominalBitrate(Choice{Codec: CodecHEVC, Width: 2960, Height: 1848, FPS: 120}); b < 32e6 || b > 34e6 {
		t.Errorf("QHD+ HEVC nominal %d", b)
	}
}
