package extend

import (
	"fmt"
	"math"

	"github.com/luke/android-mac/server/internal/video"
)

// Adaptation modes (Options.Adapt).
const (
	AdaptMotion  = video.PriorityMotion  // keep 120 fps, give up resolution
	AdaptClarity = video.PriorityClarity // keep resolution, give up 120 fps
	AdaptOff     = "off"                 // fixed stream
)

// sample is one second of link health, from a tablet stats message and the Mac's own
// counters over the same second.
type sample struct {
	sentFps      float64 // frames the Mac sent
	sentBps      float64 // bits the Mac sent
	recvFps      float64 // frames the tablet received
	deadline     uint64  // frames the tablet gave up on (lost or too late)
	deferrals    uint64  // encodes the Mac skipped because the sender was behind
	arrivalP95Us int64   // capture → frame received, 0 if unknown
}

// Controller tuning. Seconds count stats messages, which the tablet sends once a second.
const (
	bitrateDown      = 0.7  // multiplier on a congested second
	bitrateUp        = 1.1  // multiplier after upStepSecs clean seconds
	bitrateFloor     = 0.4  // of the rung's nominal; below it the rung steps down instead
	rungStartShare   = 0.8  // of nominal when entering a rung
	upStepSecs       = 3    // clean seconds between bitrate raises
	holdAfterDown    = 2    // seconds a bitrate cut gets to take effect
	holdAfterRung    = 4    // seconds a rung change gets (pipeline restart and IDR)
	badRungSecs      = 3    // consecutive congested seconds that step down regardless of bitrate
	firstUpWaitSecs  = 15   // clean seconds at full bitrate before trying the rung above
	maxUpWaitSecs    = 600  // backoff ceiling for a rung that keeps failing
	failWindowSecs   = 60   // stepping down this soon after stepping up counts as a failure
	arrivalRiseUs    = 40e3 // queueing: p95 arrival this far above the rung's best
	recvShortfall    = 0.75 // received below this share of sent frames
	idleShare        = 0.5  // a stream sending below this share of its bitrate is not the cause
	minFpsForCompare = 10   // below this (static screen) frame counts say nothing
)

// controller lowers bitrate first, then the ladder rung, on congestion, and recovers
// slowly: bitrate after a few clean seconds, the rung above after a longer clean spell,
// with an exponentially growing wait for a rung that failed shortly after being tried.
type controller struct {
	ladder  []video.Choice
	maxBps  int     // user cap, 0 for none
	scale   float64 // nominal multiplier (Options.BitrateScale), 1 for the design rate
	rung    int
	bitrate int

	clean, bad  int // consecutive seconds
	grace       int // seconds after a rung change that are not judged
	hold        int // seconds before the next bitrate cut may happen
	sinceUp     int // seconds since stepping up into this rung, -1 if not entered upward
	upWait      []int
	bestArrival int64 // lowest p95 arrival seen in this rung
	stableSecs  int   // seconds without a decrease in this rung
}

func newController(ladder []video.Choice, maxBps int, scale float64, rung, bitrate int) *controller {
	if scale <= 0 {
		scale = 1
	}
	c := &controller{ladder: ladder, maxBps: maxBps, scale: scale, sinceUp: -1, upWait: make([]int, len(ladder))}
	for i := range c.upWait {
		c.upWait[i] = firstUpWaitSecs
	}
	c.enter(max(0, min(rung, len(ladder)-1)))
	if bitrate > 0 {
		c.bitrate = c.clamp(bitrate)
	}
	return c
}

func (c *controller) nominal(r int) int {
	n := int(float64(video.NominalBitrate(c.ladder[r])) * c.scale)
	if c.maxBps > 0 && n > c.maxBps {
		n = c.maxBps
	}
	return n
}

func (c *controller) clamp(b int) int {
	return max(int(float64(c.nominal(c.rung))*bitrateFloor), min(b, c.nominal(c.rung)))
}

func (c *controller) enter(r int) {
	c.rung = r
	c.bitrate = int(float64(c.nominal(r)) * rungStartShare)
	c.grace, c.hold = holdAfterRung, 0
	c.clean, c.bad, c.bestArrival, c.stableSecs = 0, 0, 0, 0
}

// congested says why the second was bad, or "".
func (c *controller) congested(s sample) string {
	switch {
	case s.deadline > 0:
		return fmt.Sprintf("%d frames lost", s.deadline)
	case s.deferrals > uint64(s.sentFps*0.05)+1:
		return fmt.Sprintf("%d encodes deferred", s.deferrals)
	case s.sentFps >= minFpsForCompare && s.recvFps < s.sentFps*recvShortfall:
		return fmt.Sprintf("received %.0f of %.0f fps", s.recvFps, s.sentFps)
	case s.arrivalP95Us > 0 && c.bestArrival > 0 && float64(s.arrivalP95Us) > float64(c.bestArrival)+arrivalRiseUs:
		return fmt.Sprintf("arrival p95 %.0f ms (best %.0f)", float64(s.arrivalP95Us)/1e3, float64(c.bestArrival)/1e3)
	}
	return ""
}

// tick takes one second and returns the new rung and bitrate, plus why they changed.
func (c *controller) tick(s sample) (rung, bitrate int, why string) {
	if c.sinceUp >= 0 {
		c.sinceUp++
	}
	if c.grace > 0 {
		// Just entered a rung: the restart itself costs frames; do not judge it.
		c.grace--
		return c.rung, c.bitrate, ""
	}
	if s.arrivalP95Us > 0 && (c.bestArrival == 0 || s.arrivalP95Us < c.bestArrival) {
		c.bestArrival = s.arrivalP95Us
	}
	why = c.congested(s)
	if why != "" && s.sentBps < float64(c.bitrate)*idleShare {
		// The stream used little of its budget, so it did not cause this (a hotspot stall,
		// another device on the channel): neither a lower bitrate nor a smaller rung
		// would help. It only delays recovery.
		c.clean, c.bad = 0, 0
		return c.rung, c.bitrate, ""
	}
	if why == "" {
		c.bad = 0
		c.clean++
		c.stableSecs++
		if c.hold > 0 {
			c.hold--
		}
		if c.sinceUp >= failWindowSecs && c.upWait[c.rung] > firstUpWaitSecs {
			c.upWait[c.rung] = firstUpWaitSecs // this rung held: forgive its history
		}
		nom := c.nominal(c.rung)
		if c.bitrate < nom && c.clean%upStepSecs == 0 {
			c.bitrate = min(nom, int(float64(c.bitrate)*bitrateUp))
			return c.rung, c.bitrate, "clean link"
		}
		if c.bitrate >= nom && c.rung > 0 && c.clean >= c.upWait[c.rung-1] {
			c.enter(c.rung - 1)
			c.sinceUp = 0
			return c.rung, c.bitrate, fmt.Sprintf("clean for %d s", c.upWait[c.rung])
		}
		return c.rung, c.bitrate, ""
	}
	c.clean = 0
	c.bad++
	c.stableSecs = 0
	if c.hold > 0 && c.bad < badRungSecs {
		c.hold--
		return c.rung, c.bitrate, ""
	}
	floor := int(float64(c.nominal(c.rung)) * bitrateFloor)
	if c.bitrate > floor && c.bad < badRungSecs {
		c.bitrate = max(floor, int(float64(c.bitrate)*bitrateDown))
		c.hold = holdAfterDown
		return c.rung, c.bitrate, why
	}
	if c.rung == len(c.ladder)-1 {
		c.bitrate = floor
		return c.rung, c.bitrate, why
	}
	if c.sinceUp >= 0 && c.sinceUp < failWindowSecs {
		c.upWait[c.rung] = min(maxUpWaitSecs, c.upWait[c.rung]*2)
	}
	c.enter(c.rung + 1)
	c.sinceUp = -1
	return c.rung, c.bitrate, why
}

// rungName identifies a rung across sessions, e.g. "hevc 2560x1598@120".
func rungName(ch video.Choice) string {
	return fmt.Sprintf("%s %dx%d@%d", ch.Codec, ch.Width, ch.Height, ch.FPS)
}

// findRung returns the index of a remembered rung, or -1.
func findRung(ladder []video.Choice, name string) int {
	for i, ch := range ladder {
		if rungName(ch) == name {
			return i
		}
	}
	return -1
}

func mbps(b int) float64 { return math.Round(float64(b)/1e5) / 10 }
