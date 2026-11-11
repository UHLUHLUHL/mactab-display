package video

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// h264Levels lists max macroblocks per second and per frame (ITU-T H.264
// Table A-1) for the levels a display stream can need.
var h264Levels = []struct {
	name       string
	mbps, mbfs int
}{
	{"4.0", 245760, 8192},
	{"4.1", 245760, 8192},
	{"4.2", 522240, 8704},
	{"5.0", 589824, 22080},
	{"5.1", 983040, 36864},
	{"5.2", 2073600, 36864},
	{"6.0", 4177920, 139264},
	{"6.1", 8355840, 139264},
	{"6.2", 16711680, 139264},
}

// H264Level returns the lowest level whose limits cover width×height at
// fps (design doc 6, codec limits).
func H264Level(width, height, fps int) (string, error) {
	mbs := ((width + 15) / 16) * ((height + 15) / 16)
	for _, l := range h264Levels {
		if mbs <= l.mbfs && mbs*fps <= l.mbps {
			return l.name, nil
		}
	}
	return "", fmt.Errorf("%dx%d@%d exceeds H.264 level 6.2", width, height, fps)
}

// hevcLevels lists Main-tier max luma picture size and luma sample rate
// (ITU-T H.265 Table A.8).
var hevcLevels = []struct {
	name   string
	ps, sr int64
}{
	{"4.0", 2228224, 66846720},
	{"4.1", 2228224, 133693440},
	{"5.0", 8912896, 267386880},
	{"5.1", 8912896, 534773760},
	{"5.2", 8912896, 1069547520},
	{"6.0", 35651584, 1069547520},
	{"6.1", 35651584, 2139095040},
	{"6.2", 35651584, 4278190080},
}

// HEVCLevel returns the lowest Main-tier level covering width×height at fps.
// Besides the picture size, each dimension must stay within sqrt(8·MaxLumaPs).
func HEVCLevel(width, height, fps int) (string, error) {
	ps := int64(width) * int64(height)
	for _, l := range hevcLevels {
		maxDim := int64(math.Sqrt(float64(l.ps) * 8))
		if ps <= l.ps && ps*int64(fps) <= l.sr && int64(width) <= maxDim && int64(height) <= maxDim {
			return l.name, nil
		}
	}
	return "", fmt.Errorf("%dx%d@%d exceeds HEVC level 6.2", width, height, fps)
}

// Level returns the level codec ("h264" or "hevc") needs for width×height at fps.
func Level(codec string, width, height, fps int) (string, error) {
	if codec == "hevc" {
		return HEVCLevel(width, height, fps)
	}
	return H264Level(width, height, fps)
}

// LevelAtLeast compares dotted levels such as "5.2" >= "5.1".
func LevelAtLeast(have, need string) bool {
	hm, hn := splitLevel(have)
	nm, nn := splitLevel(need)
	return hm > nm || (hm == nm && hn >= nn)
}

func splitLevel(s string) (major, minor int) {
	a, b, _ := strings.Cut(strings.TrimSpace(s), ".")
	major, _ = strconv.Atoi(a)
	minor, _ = strconv.Atoi(b)
	return
}

// FitEven scales srcW×srcH down (never up) to fit maxW×maxH, keeping the
// aspect ratio, with even dimensions for 4:2:0. A 2960×1848 panel in a
// 1920×1200 budget gives 1920×1198, so the video needs no letterbox and
// the content rectangle is the whole frame (protocol v2 6.3).
func FitEven(srcW, srcH, maxW, maxH int) (w, h int) {
	s := min(float64(maxW)/float64(srcW), float64(maxH)/float64(srcH), 1)
	w = int(float64(srcW)*s) &^ 1
	h = int(float64(srcH)*s) &^ 1
	return w, h
}

// Decoder is one entry of hello.decoders (6.2).
type Decoder struct {
	Codec      string `json:"codec"`
	MaxLevel   string `json:"maxLevel"`
	LowLatency bool   `json:"lowLatency"`
}

// Choice is the selected video configuration.
type Choice struct {
	Codec, Profile     string // "h264"/"high" or "hevc"/"main"
	Width, Height, FPS int
	Level              string
}

// MacH264MaxLevel is the highest H.264 level the Mac encoder delivers: VideoToolbox
// H.264 at 2960×1848 120 fps (level 6.0) accepted frames but output none (M5 trial).
const MacH264MaxLevel = "5.2"

// Codec preferences for Choose.
const (
	CodecAuto = "auto" // HEVC when the tablet can decode the stream, else H.264
	CodecH264 = "h264"
	CodecHEVC = "hevc"
)

// Choose picks the stream for a panel: the panel aspect fitted into
// maxW×maxH, 120 fps first (design doc 1: 120 Hz priority) when the panel
// offers it and a decoder level allows it, otherwise 60 fps. Within a rate,
// auto prefers HEVC: it needs less bitrate for the same picture, and the
// native 2960×1848 at 120 fps exceeds H.264 level 5.2 (design doc 6).
func Choose(panelW, panelH int, refreshRates []float64, decoders []Decoder, maxW, maxH, wantFPS int, codec string) (Choice, error) {
	if panelW <= 0 || panelH <= 0 {
		return Choice{}, fmt.Errorf("panel size %dx%d", panelW, panelH)
	}
	w, h := FitEven(panelW, panelH, maxW, maxH)
	return chooseSize(w, h, refreshRates, decoders, wantFPS, codec)
}

// chooseSize is Choose for an exact transmit size.
func chooseSize(w, h int, refreshRates []float64, decoders []Decoder, wantFPS int, codec string) (Choice, error) {
	var order []string
	switch codec {
	case CodecAuto, "":
		order = []string{CodecHEVC, CodecH264}
	case CodecH264, CodecHEVC:
		order = []string{codec}
	default:
		return Choice{}, fmt.Errorf("unknown codec %q", codec)
	}
	best := map[string]*Decoder{}
	for i := range decoders {
		d := &decoders[i]
		if b := best[d.Codec]; b == nil || LevelAtLeast(d.MaxLevel, b.MaxLevel) {
			best[d.Codec] = d
		}
	}
	var tried []string
	for _, fps := range []int{120, 60} {
		if fps > wantFPS || !supportsRate(refreshRates, fps) {
			continue
		}
		for _, c := range order {
			dec := best[c]
			if dec == nil {
				continue
			}
			level, err := Level(c, w, h, fps)
			if err == nil && c == CodecH264 && !LevelAtLeast(MacH264MaxLevel, level) {
				err = fmt.Errorf("Mac H.264 encoder stops at %s", MacH264MaxLevel)
			}
			if err == nil && LevelAtLeast(dec.MaxLevel, level) {
				profile := "high"
				if c == CodecHEVC {
					profile = "main"
				}
				return Choice{Codec: c, Profile: profile, Width: w, Height: h, FPS: fps, Level: level}, nil
			}
			tried = append(tried, fmt.Sprintf("%s@%d needs %s, tablet %s", c, fps, level, dec.MaxLevel))
		}
	}
	if len(tried) == 0 {
		return Choice{}, fmt.Errorf("tablet reported no usable decoder for %v", order)
	}
	return Choice{}, fmt.Errorf("no codec level fits %dx%d (%s)", w, h, strings.Join(tried, "; "))
}

// supportsRate accepts reported rates like 119.99 or 120.0001 as 120. An
// empty list (field missing) does not exclude anything.
func supportsRate(rates []float64, fps int) bool {
	if len(rates) == 0 {
		return true
	}
	for _, r := range rates {
		if r >= float64(fps)-0.5 {
			return true
		}
	}
	return false
}

// ladderWidths are the transmit widths below the panel's own, for a 2960×1848 panel:
// 2560×1598, 2220×1386 (3/4), 1920×1198, 1600×998, 1480×924 (1/2).
var ladderWidths = []int{2560, 2220, 1920, 1600, 1480}

// Priorities for Ladder: what to give up first when the link cannot carry the stream.
const (
	PriorityMotion  = "motion"  // keep 120 fps, lower the resolution
	PriorityClarity = "clarity" // keep the resolution, drop to 60 fps first
)

// Ladder lists the streams from best to cheapest: the panel size first, then the preset
// sizes below it (same aspect, even), each at the codec and rate Choose would pick. With
// PriorityMotion the rate stays 120 fps down to the smallest size, which is then offered at
// 60 fps; with PriorityClarity the panel size at 60 fps follows the panel size at 120 fps,
// and every smaller size runs at 60 fps. Sizes above maxW×maxH are left out.
func Ladder(panelW, panelH int, refreshRates []float64, decoders []Decoder, maxW, maxH, wantFPS int, codec, priority string) ([]Choice, error) {
	top, err := Choose(panelW, panelH, refreshRates, decoders, maxW, maxH, wantFPS, codec)
	if err != nil {
		return nil, err
	}
	out := []Choice{top}
	add := func(w, h, fps int) {
		c, err := chooseSize(w, h, refreshRates, decoders, fps, codec)
		if err != nil {
			return
		}
		last := out[len(out)-1]
		if c.Width*c.Height*c.FPS >= last.Width*last.Height*last.FPS {
			return // not cheaper than the rung above
		}
		out = append(out, c)
	}
	sizes := [][2]int{}
	for _, lw := range ladderWidths {
		if lw >= top.Width {
			continue
		}
		// Width first, height rounded to the nearest even: 2560 → 1598.3 → 1598.
		h := int(float64(lw)*float64(panelH)/float64(panelW)/2+0.5) * 2
		w := lw
		sizes = append(sizes, [2]int{w, h})
	}
	if priority == PriorityClarity {
		add(top.Width, top.Height, 60)
		for _, s := range sizes {
			add(s[0], s[1], 60)
		}
		return out, nil
	}
	for _, s := range sizes {
		add(s[0], s[1], top.FPS)
	}
	if last := out[len(out)-1]; last.FPS > 60 {
		add(last.Width, last.Height, 60)
	}
	return out, nil
}

// NominalBitrate is the bitrate a rung gets on a clean link: bits per pixel per frame of
// 0.05 for HEVC and 0.075 for H.264, so 2960×1848 HEVC at 120 fps is ~33 Mbps and
// 1920×1198 H.264 at 120 fps ~21 Mbps (the H.264 trials' 20 Mbps).
func NominalBitrate(c Choice) int {
	bpp := 0.075
	if c.Codec == CodecHEVC {
		bpp = 0.05
	}
	return int(float64(c.Width*c.Height*c.FPS) * bpp)
}
