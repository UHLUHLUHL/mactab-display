//go:build darwin

// Package extend serves a tablet as an extended macOS monitor: one
// virtual display per session, captured, encoded and sent as protocol v2
// video to the tablet's videoPort.
package extend

import (
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luke/android-mac/server/internal/macvideo"
	"github.com/luke/android-mac/server/internal/netqos"
	"github.com/luke/android-mac/server/internal/session"
	"github.com/luke/android-mac/server/internal/tablet"
	"github.com/luke/android-mac/server/internal/video"
)

// Options set the stream limits. Zero values take the design defaults.
type Options struct {
	MaxWidth, MaxHeight int    // largest transmit size, default the panel's own
	FPS                 int    // highest rate to try, default 120
	Codec               string // video.CodecAuto (default), CodecH264 or CodecHEVC
	Bitrate             int    // highest average bps, 0 for each rung's nominal (video.NominalBitrate)
	BitrateScale        float64 // multiplies each rung's nominal bitrate (0 or 1: design rate); a strong link can carry more for finer detail
	PacingBps           int64  // send rate within a frame, default 120 Mbps
	Adapt               string // AdaptMotion (default), AdaptClarity or AdaptOff
	ProfilePath         string // per-network memory; "" for the default, "-" for none
	PPI                 float64
	ShowCursor          bool
	// OnStream, if set, is told each stream the display starts, e.g. "HEVC 2960×1848 · 120fps".
	OnStream func(desc string)
}

func (o Options) withDefaults() Options {
	if o.MaxWidth == 0 {
		o.MaxWidth, o.MaxHeight = 1<<16, 1<<16
	}
	if o.FPS == 0 {
		o.FPS = 120
	}
	if o.Codec == "" {
		o.Codec = video.CodecAuto
	}
	if o.PacingBps == 0 {
		// Within a frame only: a 2960×1848 frame of ~35 KB leaves in ~2.3 ms. The H.264
		// hotspot trials ran 5× 20 Mbps = 100 Mbps.
		o.PacingBps = 120_000_000
	}
	if o.Adapt == "" {
		o.Adapt = AdaptMotion
	}
	if o.ProfilePath == "" {
		o.ProfilePath = defaultProfilePath()
	} else if o.ProfilePath == "-" {
		o.ProfilePath = ""
	}
	return o
}

// keyframeGap is the minimum spacing of keyframes answering requests (6.4).
const keyframeGap = 200 * time.Millisecond

// Open implements session.Server.Open.
func Open(opt Options) func(h session.Hello, remote net.Addr) (session.Display, error) {
	opt = opt.withDefaults()
	prof := openProfiles(opt.ProfilePath)
	return func(h session.Hello, remote net.Addr) (session.Display, error) {
		return open(opt, prof, h, remote)
	}
}

func open(opt Options, prof *profiles, h session.Hello, remote net.Addr) (*Display, error) {
	if h.VideoPort <= 0 || h.VideoPort > 65535 {
		return nil, fmt.Errorf("hello has no videoPort")
	}
	pw, ph := h.Panel.Width, h.Panel.Height
	if pw < ph { // build the monitor in landscape even if the tablet was upright
		pw, ph = ph, pw
	}
	log.Printf("extend: tablet panel %dx%d, rates %v, decoders %+v", h.Panel.Width, h.Panel.Height, h.Panel.RefreshRates, h.Decoders)
	ladder, err := buildLadder(opt, h, pw, ph)
	if err != nil {
		return nil, err
	}
	tcp, ok := remote.(*net.TCPAddr)
	if !ok {
		return nil, fmt.Errorf("remote %v is not TCP", remote)
	}
	netKey := networkKey(tcp.IP)
	rung, bitrate := 0, 0
	if p, ok := prof.get(netKey); ok && opt.Adapt != AdaptOff {
		if r := findRung(ladder, p.Rung); r >= 0 {
			rung, bitrate = r, p.Bitrate
		}
	}
	ctrl := newController(ladder, opt.Bitrate, opt.BitrateScale, rung, bitrate)
	if bitrate == 0 {
		ctrl.bitrate = ctrl.nominal(ctrl.rung) // a fresh network starts at full rate and backs off
	}
	names := make([]string, len(ladder))
	for i, c := range ladder {
		names[i] = rungName(c)
	}
	log.Printf("extend: network %s, adapt %s, ladder [%s], start %s at %.1f Mbps", netKey, opt.Adapt,
		strings.Join(names, ", "), names[ctrl.rung], mbps(ctrl.bitrate))
	choice := ladder[0] // the virtual display is built for the top rung's rate
	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: tcp.IP, Port: h.VideoPort, Zone: tcp.Zone})
	if err != nil {
		return nil, err
	}
	conn.SetWriteBuffer(4 << 20)
	log.Printf("extend: video socket %s", netqos.Describe(conn, netqos.VI))

	// HiDPI: the panel's pixels at 2× backing, e.g. 2960×1848 → 1480×924 pt.
	disp, err := macvideo.NewDisplay(pw/2, ph/2, float64(choice.FPS), opt.PPI)
	if err != nil {
		conn.Close()
		return nil, err
	}
	info := disp.Info
	log.Printf("extend: virtual display %d at (%.0f,%.0f) %.0fx%.0f pt, mode %dx%d px @ %.2f Hz (asked %d Hz)",
		info.ID, info.X, info.Y, info.WidthPt, info.HeightPt, info.PixelsWide, info.PixelsHigh, info.Refresh, choice.FPS)
	if info.Refresh > 0 && info.Refresh < float64(choice.FPS)-0.5 {
		log.Printf("extend: warning: macOS applied %.2f Hz, not %d Hz; video stays at %d fps capture request", info.Refresh, choice.FPS, choice.FPS)
	}
	if info.WidthPt == 0 {
		disp.Close()
		conn.Close()
		return nil, fmt.Errorf("virtual display %d did not come online", info.ID)
	}
	d := &Display{opt: opt, hello: h, prof: prof, netKey: netKey, ctrl: ctrl, target: ladder[ctrl.rung], bitrate: ctrl.bitrate,
		disp: disp, conn: conn, done: make(chan struct{}), landscape: ladder, panelW: pw, panelH: ph}
	log.Printf("extend: pacing %d bps", opt.PacingBps)
	return d, nil
}

// buildLadder lists the rungs for the landscape panel pw×ph under opt.
func buildLadder(opt Options, h session.Hello, pw, ph int) ([]video.Choice, error) {
	priority := opt.Adapt
	if priority == AdaptOff {
		priority = AdaptMotion
	}
	ladder, err := video.Ladder(pw, ph, h.Panel.RefreshRates, h.Decoders, opt.MaxWidth, opt.MaxHeight, opt.FPS, opt.Codec, priority)
	if err != nil {
		return nil, err
	}
	if opt.Adapt == AdaptOff {
		ladder = ladder[:1]
	}
	return ladder, nil
}

// Display implements session.Display.
type Display struct {
	opt    Options
	hello  session.Hello
	prof   *profiles
	netKey string
	disp   *macvideo.Display
	conn   *net.UDPConn
	done   chan struct{}

	mu       sync.Mutex
	closed   bool
	ctrl     *controller
	target   video.Choice // what Config offers next
	bitrate  int          // what the encoder should run at
	reconf   func(session.Config)
	running  macvideo.PipelineConfig // of pipe, or of the pipeline being started
	busy     bool                    // a pipeline start or restart is in progress
	starts   sync.WaitGroup          // start goroutines, waited for by Close
	want     *session.Config         // activated while busy; applied when it finishes
	pipe     *macvideo.Pipeline
	sender   *video.Sender
	sid      uint32
	configID atomic.Uint32
	fps      atomic.Int32 // of the running stream, for ShouldEncode
	lastKey  time.Time
	keyTimer *time.Timer
	prev     *session.TabletStats

	landscape      []video.Choice // the ladder for the landscape monitor
	panelW, panelH int            // landscape panel pixels
	portrait       bool
	prevAt   struct{ frames, skipped, bytes uint64 }

	frames, keyframes, bytes, skipped atomic.Uint64
}

func (d *Display) Config() session.Config {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.configLocked()
}

func (d *Display) configLocked() session.Config {
	i := d.disp.Info
	c := d.target
	return session.Config{
		Mode:    "extend",
		Display: tablet.Rect{X: i.X, Y: i.Y, Width: i.WidthPt, Height: i.HeightPt},
		Area:    tablet.FullArea,
		Video: &session.VideoConfig{
			Codec: c.Codec, Profile: c.Profile, Level: c.Level,
			Width: c.Width, Height: c.Height, FPS: c.FPS, Bitrate: d.bitrate,
			Content: tablet.Rect{Width: float64(c.Width), Height: float64(c.Height)},
		},
	}
}

// SetReconfigure implements session.Reconfigurable.
func (d *Display) SetReconfigure(f func(session.Config)) {
	d.mu.Lock()
	d.reconf = f
	d.mu.Unlock()
}

func pipelineConfig(cfg session.Config, bitrate int, cursor bool) macvideo.PipelineConfig {
	v := cfg.Video
	return macvideo.PipelineConfig{Width: v.Width, Height: v.Height, FPS: v.FPS, Bitrate: bitrate,
		ShowCursor: cursor, HEVC: v.Codec == video.CodecHEVC}
}

func sameStream(a, b macvideo.PipelineConfig) bool {
	return a.Width == b.Width && a.Height == b.Height && a.FPS == b.FPS && a.HEVC == b.HEVC && a.ShowCursor == b.ShowCursor
}

// Activated starts the pipeline on first activation. A later config with the same
// stream only needs a new IDR under the new id; one with another size, rate or codec
// restarts the pipeline.
func (d *Display) Activated(sid uint32, cfg session.Config) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || cfg.Video == nil {
		return
	}
	if d.busy {
		d.want = &cfg
		return
	}
	pc := pipelineConfig(cfg, d.bitrate, d.opt.ShowCursor)
	if d.pipe != nil && sameStream(pc, d.running) {
		d.configID.Store(uint32(cfg.ID))
		d.pipe.SetBitrate(d.bitrate)
		d.pipe.RequestKeyframe()
		return
	}
	if d.sender == nil {
		d.sid = sid
		d.sender = video.NewSender(d.conn, sid, d.opt.PacingBps)
		go d.report()
	}
	d.busy = true
	d.running = pc
	old := d.pipe
	d.pipe = nil
	d.starts.Add(1)
	go d.start(old, pc, uint16(cfg.ID))
}

// start stops the old pipeline, if any, before frames of the new config are labeled
// with its id, then starts the new one.
func (d *Display) start(old *macvideo.Pipeline, c macvideo.PipelineConfig, id uint16) {
	defer d.starts.Done()
	t0 := time.Now()
	if old != nil {
		old.Stop()
	}
	d.configID.Store(uint32(id))
	d.fps.Store(int32(c.FPS))
	p, err := macvideo.Start(d.disp.Info.ID, c, (*sink)(d))
	d.mu.Lock()
	d.busy = false
	if err != nil {
		d.mu.Unlock()
		log.Printf("extend: %v", err)
		return
	}
	if d.closed {
		d.mu.Unlock()
		p.Stop()
		return
	}
	d.pipe = p
	if d.bitrate != c.Bitrate {
		p.SetBitrate(d.bitrate)
	}
	want := d.want
	d.want = nil
	d.mu.Unlock()
	log.Printf("extend: capture started: %s %dx%d @ %d fps, %.1f Mbps (config %d, %d ms)",
		map[bool]string{true: "hevc", false: "h264"}[c.HEVC], c.Width, c.Height, c.FPS, mbps(d.bitrate), id,
		time.Since(t0).Milliseconds())
	if d.opt.OnStream != nil {
		d.opt.OnStream(fmt.Sprintf("%s %d×%d · %dfps", map[bool]string{true: "HEVC", false: "H.264"}[c.HEVC], c.Width, c.Height, c.FPS))
	}
	if want != nil {
		go d.Activated(d.sid, *want) // its own start Adds before this Done
	}
}

// SetPortrait implements session.Orientable: the monitor turns to the tablet's
// orientation (points swapped), every rung swaps width and height, and the session is
// reconfigured at the same rung. Codec levels depend on the area and the longer side only,
// so the rungs stay valid.
func (d *Display) SetPortrait(portrait bool) {
	d.mu.Lock()
	if d.closed || portrait == d.portrait {
		d.mu.Unlock()
		return
	}
	ladder := make([]video.Choice, len(d.landscape))
	for i, c := range d.landscape {
		if portrait {
			c.Width, c.Height = c.Height, c.Width
		}
		ladder[i] = c
	}
	w, h := d.panelW/2, d.panelH/2
	if portrait {
		w, h = h, w
	}
	if err := d.disp.SetMode(w, h, float64(d.landscape[0].FPS)); err != nil {
		d.mu.Unlock()
		log.Printf("extend: cannot turn the monitor %s: %v", map[bool]string{true: "portrait", false: "landscape"}[portrait], err)
		return
	}
	i := d.disp.Info
	d.portrait = portrait
	d.ctrl.ladder = ladder
	d.target = ladder[d.ctrl.rung]
	reconf, cfg := d.reconf, d.configLocked()
	d.mu.Unlock()
	log.Printf("extend: monitor turned %s: %.0fx%.0f pt at (%.0f,%.0f), stream %s",
		map[bool]string{true: "portrait", false: "landscape"}[portrait], i.WidthPt, i.HeightPt, i.X, i.Y, rungName(cfg2choice(cfg)))
	if reconf != nil {
		go reconf(cfg)
	}
}

// Apply takes new limits during the session (the menu bar settings): the ladder is
// rebuilt from the tablet's hello and the stream restarts at its top rung, at the
// rung's nominal rate, from where the controller backs off as on a new network. The
// monitor's refresh follows the new top rate. Pacing and the network memory stay.
func (d *Display) Apply(o Options) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	opt := d.opt
	opt.MaxWidth, opt.MaxHeight, opt.FPS, opt.Codec, opt.Adapt, opt.ShowCursor, opt.Bitrate, opt.BitrateScale =
		o.MaxWidth, o.MaxHeight, o.FPS, o.Codec, o.Adapt, o.ShowCursor, o.Bitrate, o.BitrateScale
	opt.ProfilePath = "-" // withDefaults must not replace the kept value below
	opt = opt.withDefaults()
	opt.ProfilePath = d.opt.ProfilePath
	landscape, err := buildLadder(opt, d.hello, d.panelW, d.panelH)
	if err != nil {
		d.mu.Unlock()
		return err
	}
	ladder := make([]video.Choice, len(landscape))
	for i, c := range landscape {
		if d.portrait {
			c.Width, c.Height = c.Height, c.Width
		}
		ladder[i] = c
	}
	if landscape[0].FPS != d.landscape[0].FPS {
		w, h := d.panelW/2, d.panelH/2
		if d.portrait {
			w, h = h, w
		}
		if err := d.disp.SetMode(w, h, float64(landscape[0].FPS)); err != nil {
			log.Printf("extend: monitor stays at %d Hz: %v", d.landscape[0].FPS, err)
		}
	}
	d.opt, d.landscape = opt, landscape
	d.ctrl = newController(ladder, opt.Bitrate, opt.BitrateScale, 0, 0)
	d.ctrl.bitrate = d.ctrl.nominal(0)
	d.target, d.bitrate = ladder[0], d.ctrl.bitrate
	reconf, cfg := d.reconf, d.configLocked()
	d.mu.Unlock()
	log.Printf("extend: settings applied: adapt %s, cursor %v, stream %s at %.1f Mbps", opt.Adapt, opt.ShowCursor,
		rungName(cfg2choice(cfg)), mbps(cfg.Video.Bitrate))
	if reconf != nil {
		reconf(cfg)
	}
	return nil
}

func cfg2choice(c session.Config) video.Choice {
	v := c.Video
	return video.Choice{Codec: v.Codec, Width: v.Width, Height: v.Height, FPS: v.FPS}
}

// TabletStats implements session.StatsReceiver: one second of link health for the
// controller.
func (d *Display) TabletStats(st session.TabletStats) {
	frames, skipped, bytes := d.frames.Load(), d.skipped.Load(), d.bytes.Load()
	d.mu.Lock()
	prev, prevAt := d.prev, d.prevAt
	d.prev = &st
	d.prevAt.frames, d.prevAt.skipped, d.prevAt.bytes = frames, skipped, bytes
	if d.closed || d.pipe == nil || d.busy || prev == nil || uint32(st.ConfigID) != d.configID.Load() ||
		prev.ConfigID != st.ConfigID || d.opt.Adapt == AdaptOff {
		d.mu.Unlock()
		return
	}
	s := sample{sentFps: float64(frames - prevAt.frames), sentBps: float64(bytes-prevAt.bytes) * 8, recvFps: st.ReceiveFps,
		deferrals: skipped - prevAt.skipped, arrivalP95Us: st.ArrivalP95Us}
	if st.DeadlineFrames > prev.DeadlineFrames {
		s.deadline = st.DeadlineFrames - prev.DeadlineFrames
	}
	oldRung := d.ctrl.rung
	rung, bitrate, why := d.ctrl.tick(s)
	var reconf func(session.Config)
	var cfg session.Config
	if rung != oldRung {
		log.Printf("extend: adapt: %s → %s at %.1f Mbps (%s)", rungName(d.ctrl.ladder[oldRung]),
			rungName(d.ctrl.ladder[rung]), mbps(bitrate), why)
		d.target, d.bitrate = d.ctrl.ladder[rung], bitrate
		reconf, cfg = d.reconf, d.configLocked()
		d.prof.put(d.netKey, profile{Rung: rungName(d.landscape[d.ctrl.rung]), Bitrate: bitrate})
	} else if bitrate != d.bitrate {
		log.Printf("extend: adapt: %.1f → %.1f Mbps (%s)", mbps(d.bitrate), mbps(bitrate), why)
		d.bitrate = bitrate
		d.pipe.SetBitrate(bitrate)
	}
	if d.ctrl.stableSecs == 30 {
		d.prof.put(d.netKey, profile{Rung: rungName(d.landscape[d.ctrl.rung]), Bitrate: d.bitrate})
	}
	d.mu.Unlock()
	if reconf != nil {
		go reconf(cfg)
	}
}

// KeyframeRequest coalesces requests to at most one IDR per keyframeGap.
func (d *Display) KeyframeRequest() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.pipe == nil || d.keyTimer != nil {
		return
	}
	wait := keyframeGap - time.Since(d.lastKey)
	if wait <= 0 {
		d.lastKey = time.Now()
		d.pipe.RequestKeyframe()
		return
	}
	d.keyTimer = time.AfterFunc(wait, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.keyTimer = nil
		if !d.closed && d.pipe != nil {
			d.lastKey = time.Now()
			d.pipe.RequestKeyframe()
		}
	})
}

func (d *Display) Close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	close(d.done)
	p := d.pipe
	if d.keyTimer != nil {
		d.keyTimer.Stop()
	}
	d.mu.Unlock()
	d.starts.Wait() // a restart in progress stops its old pipeline and drops its new one
	if p != nil {
		p.Stop() // no sink calls after this
	}
	if d.sender != nil {
		d.sender.Close()
	}
	d.conn.Close()
	d.disp.Close()
	log.Printf("extend: virtual display removed (%d frames, %d keyframes, %d encode deferrals)",
		d.frames.Load(), d.keyframes.Load(), d.skipped.Load())
}

// report logs frame production once a second (only while something moves) and
// the averaged stage summary every five seconds.
func (d *Display) report() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var lastF, lastB uint64
	var last, last1 macvideo.Stats // at the previous 5 s and 1 s line
	var encMax uint64              // largest capture→encoded since the 5 s line (Stats resets its own max)
	var lastPipe *macvideo.Pipeline
	var prevDefer, prevSent, prevErr uint64
	for tick := 1; ; tick++ {
		select {
		case <-t.C:
		case <-d.done:
			return
		}
		d.mu.Lock()
		p := d.pipe
		d.mu.Unlock()
		if p != lastPipe { // restarted: counters begin again
			last, last1, encMax, lastPipe = macvideo.Stats{}, macvideo.Stats{}, 0, p
		}
		var s macvideo.Stats
		if p != nil {
			s = p.Stats()
			encMax = max(encMax, s.EncodeUsMax)
		}
		deferred, sent, errs := d.skipped.Load(), d.sender.Frames.Load(), d.sender.Errors.Load()
		// Idle outputs alone (a still screen) do not make a line.
		if line := (s.Complete - last1.Complete) + (deferred - prevDefer) + (sent - prevSent) + (errs - prevErr); line > 0 {
			log.Printf("extend: 1s: capture %d outputs (%d new), %d encodes, %d deferred for send backlog, %d frames sent, %d send errors (%d total)",
				s.Callbacks-last1.Callbacks, s.Complete-last1.Complete, s.Encodes-last1.Encodes,
				deferred-prevDefer, sent-prevSent, errs-prevErr, errs)
		}
		last1, prevDefer, prevSent, prevErr = s, deferred, sent, errs
		if tick%5 != 0 {
			continue
		}
		f, b := d.frames.Load(), d.bytes.Load()
		log.Printf("extend: %.1f fps, %.1f Mbps, %d keyframes, %d encode deferrals, %d send errors",
			float64(f-lastF)/5, float64(b-lastB)*8/5/1e6, d.keyframes.Load(), deferred, errs)
		lastF, lastB = f, b
		if p != nil {
			enc := s.Encoded - last.Encoded
			avg := 0.0
			if enc > 0 {
				avg = float64(s.EncodeUsSum-last.EncodeUsSum) / float64(enc) / 1000
			}
			log.Printf("extend: stages per s: capture %.1f outputs (%.1f new, %.1f idle, %.1f refreshes skipped), %.1f encodes; capture→encoded %.2f ms avg, %.2f ms max",
				float64(s.Callbacks-last.Callbacks)/5, float64(s.Complete-last.Complete)/5, float64(s.Idle-last.Idle)/5,
				float64(s.SkippedRefreshes-last.SkippedRefreshes)/5, float64(s.Encodes-last.Encodes)/5, avg, float64(encMax)/1000)
			last, encMax = s, 0
		}
	}
}

// sink adapts Display to macvideo.Sink.
type sink Display

func (s *sink) ShouldEncode() bool {
	// Skip before encoding while the sender still needs more than a frame
	// interval for what is queued (design doc 6, buffer policy).
	if s.sender.Backlog() > time.Second/time.Duration(max(1, s.fps.Load())) {
		s.skipped.Add(1)
		return false
	}
	return true
}

func (s *sink) Frame(data []byte, keyframe bool, captureUs int64) {
	s.frames.Add(1)
	s.bytes.Add(uint64(len(data)))
	if keyframe {
		s.keyframes.Add(1)
	}
	s.sender.Enqueue(video.Frame{Data: data, Keyframe: keyframe, ParamSets: keyframe,
		CaptureUs: captureUs, ConfigID: uint16(s.configID.Load())})
}
