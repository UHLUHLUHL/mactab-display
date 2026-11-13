// Command mactab runs a protocol v2 tablet session.
//
//	-mode tablet  (design doc stage 1) no video; S Pen input is posted as
//	              macOS tablet events on an existing display.
//	-mode extend  a virtual 120 Hz HiDPI monitor is created per session,
//	              captured and streamed; the pen draws on it.
//	-app          the menu bar app: settings come from the menu and
//	              ~/Library/Application Support/MacTab/settings.json, and
//	              pairing is approved in an alert. Inside MacTab.app this is
//	              the default.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/luke/android-mac/server/internal/discovery"
	"github.com/luke/android-mac/server/internal/extend"
	"github.com/luke/android-mac/server/internal/macvideo"
	"github.com/luke/android-mac/server/internal/menubar"
	"github.com/luke/android-mac/server/internal/monoclock"
	"github.com/luke/android-mac/server/internal/netqos"
	"github.com/luke/android-mac/server/internal/pairing"
	"github.com/luke/android-mac/server/internal/protov2"
	"github.com/luke/android-mac/server/internal/session"
	"github.com/luke/android-mac/server/internal/tablet"
)

const controlPort = 9000

// The menu bar app runs AppKit on the main thread, which is the main goroutine's.
func init() { runtime.LockOSThread() }

func main() {
	displayFlag := flag.Uint("display", 0, "CGDirectDisplayID of the target display (0 = main display)")
	gamma := flag.Float64("pressure-gamma", 1, "pressure curve exponent: 1 linear, below 1 makes light pressure heavier")
	mode := flag.String("mode", "tablet", "tablet (pen only, no video) or extend (virtual monitor with video)")
	size := flag.String("size", "native", "extend: largest transmit size WIDTHxHEIGHT, or native (the tablet panel); the monitor aspect is kept inside it")
	fps := flag.Int("fps", 120, "extend: highest frame rate to use (120 or 60)")
	bitrate := flag.Int("bitrate", 0, "extend: highest average video bitrate in bps (0 = by resolution: ~33 Mbps for 2960x1848 HEVC 120 fps)")
	pacing := flag.Int64("pacing", 0, "extend: send rate within a frame in bps (0 = 120 Mbps)")
	profiles := flag.String("profiles", "", "extend: per-network memory of what the link held (\"\" = ~/Library/Application Support/MacTab/adapt.json, - = none)")
	adapt := flag.String("adapt", "motion", "extend: on a weak link, motion (keep 120 fps, lower resolution), clarity (keep resolution, drop to 60 fps) or off")
	ppi := flag.Float64("ppi", 239, "extend: pixel density reported for the virtual monitor (Tab S9 Ultra ≈ 239)")
	cursor := flag.Bool("cursor", true, "extend: draw the Mac cursor into the video")
	codec := flag.String("codec", "auto", "extend: auto (HEVC when the tablet decodes it, else H.264), h264 or hevc")
	pairDir := flag.String("pairing", "", "folder for the Mac's TLS identity and paired tablets (\"\" = ~/Library/Application Support/MacTab)")
	unpair := flag.Bool("unpair", false, "forget every paired tablet before starting")
	appMode := flag.Bool("app", inAppBundle(), "run as the menu bar app (default inside MacTab.app)")
	login := flag.String("login", "", "inside MacTab.app: on, off or status of opening at login, then exit")
	flag.Parse()

	if *login != "" {
		on := menubar.LoginItem()
		switch *login {
		case "on", "off":
			on = menubar.SetLoginItem(*login == "on")
		case "status":
		default:
			log.Fatalf("-login %q: want on, off or status", *login)
		}
		fmt.Println("open at login:", on)
		return
	}

	dir := *pairDir
	if dir == "" {
		dir = pairing.Dir()
	}
	if *appMode {
		runApp(dir, uint32(*displayFlag))
		return
	}

	if *gamma <= 0 {
		log.Fatal("-pressure-gamma must be positive")
	}
	var maxW, maxH int
	if *size != "native" {
		if _, err := fmt.Sscanf(*size, "%dx%d", &maxW, &maxH); err != nil || maxW < 16 || maxH < 16 {
			log.Fatalf("-size %q: want WIDTHxHEIGHT or native", *size)
		}
	}
	if *adapt != "motion" && *adapt != "clarity" && *adapt != "off" {
		log.Fatalf("-adapt %q: want motion, clarity or off", *adapt)
	}
	if *codec != "auto" && *codec != "h264" && *codec != "hevc" {
		log.Fatalf("-codec %q: want auto, h264 or hevc", *codec)
	}
	if *mode != "tablet" && *mode != "extend" {
		log.Fatalf("-mode %q: want tablet or extend", *mode)
	}
	if *fps != 120 && *fps != 60 {
		log.Fatal("-fps must be 120 or 60")
	}
	if *mode == "extend" && !macvideo.ScreenCaptureAllowed(true) {
		log.Println("WARNING: Screen Recording permission is not granted; capture will fail.")
		log.Println("System Settings → Privacy & Security → Screen & System Audio Recording: allow this terminal or binary.")
	}
	if !tablet.AccessibilityTrusted() {
		log.Println("WARNING: Accessibility permission is not granted; pen events will be dropped.")
		log.Println("System Settings → Privacy & Security → Accessibility: allow this terminal or binary.")
	}

	var open func(session.Hello, net.Addr) (session.Display, error)
	if *mode == "extend" {
		open = extend.Open(extend.Options{MaxWidth: maxW, MaxHeight: maxH, FPS: *fps, Bitrate: *bitrate,
			PacingBps: *pacing, PPI: *ppi, ShowCursor: *cursor, Codec: *codec, Adapt: *adapt, ProfilePath: *profiles})
	}
	svc, err := startService(serviceOptions{
		dir: dir, unpair: *unpair, displayID: uint32(*displayFlag), gamma: *gamma,
		open: open, approve: terminalApprover(),
	})
	if err != nil {
		log.Fatal(err)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Println("shutting down...")
	svc.stop()
}

type serviceOptions struct {
	dir          string
	unpair       bool
	displayID    uint32
	gamma        float64
	open         func(session.Hello, net.Addr) (session.Display, error) // nil: tablet mode only
	approve      func(session.Hello, net.Addr, string) bool
	onSession    func(device string, started bool)
	onInputShare func(ctx context.Context, h session.Hello, remote net.Addr, command string) session.InputShareReply
}

type service struct {
	srv   *session.Server
	pairs *pairing.Store
	stop  func()
}

// startService starts input, control and mDNS. Every session uses the target
// display for tablet mode; opt.open, when set, serves extend mode.
func startService(opt serviceOptions) (*service, error) {
	identity, err := pairing.LoadIdentity(opt.dir + "/identity.pem")
	if err != nil {
		return nil, fmt.Errorf("pairing identity: %w", err)
	}
	pairs := pairing.OpenStore(opt.dir + "/trusted.json")
	if opt.unpair {
		pairs.Remove("")
	}
	log.Printf("pairing: Mac fingerprint %s…, %d paired tablet(s)",
		pairing.Fingerprint(identity.Certificate[0])[:12], len(pairs.List()))

	displayID := opt.displayID
	if displayID == 0 {
		displayID = tablet.MainDisplay()
	}
	target := func() (session.Config, error) {
		b := tablet.DisplayBounds(displayID)
		if b.Width <= 0 || b.Height <= 0 {
			return session.Config{}, fmt.Errorf("display 0x%x not found", displayID)
		}
		return session.Config{Display: b, Rotation: tablet.DisplayRotation(displayID), Area: tablet.FullArea}, nil
	}
	first, err := target()
	if err != nil {
		return nil, err
	}
	log.Printf("target display 0x%x: %.0fx%.0f pt at (%.0f,%.0f), rotation %d",
		displayID, first.Display.Width, first.Display.Height, first.Display.X, first.Display.Y, first.Rotation)

	sink := tablet.NewSink(tablet.CGPoster{}, tablet.Mapper{Display: first.Display, Area: first.Area}, tablet.PressureCurve{Gamma: opt.gamma})
	engine := session.NewEngine(sink, func(c session.Config) {
		sink.SetMapper(tablet.Mapper{Display: c.Display, Area: c.Area})
	})
	engine.NowMicros = monoclock.NowMicros // pen input latency log
	go engine.Run()

	inTCP, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, fmt.Errorf("input tcp: %w", err)
	}
	inUDP, err := net.ListenPacket("udp", ":0")
	if err != nil {
		return nil, fmt.Errorf("input udp: %w", err)
	}
	if uc, ok := inUDP.(*net.UDPConn); ok {
		log.Printf("input udp (clock pong): %s", netqos.Describe(uc, netqos.VO))
	}
	ctrlLn, err := net.Listen("tcp", fmt.Sprintf(":%d", controlPort))
	if err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	srv := &session.Server{
		Engine:       engine,
		Approve:      opt.approve,
		TLS:          pairing.ServerConfig(identity),
		Pairs:        pairs,
		Target:       target,
		Open:         opt.open,
		OnSession:    opt.onSession,
		OnInputShare: opt.onInputShare,
		NowMicros:    monoclock.NowMicros,
		InputTCPPort: inTCP.Addr().(*net.TCPAddr).Port,
		InputUDPPort: inUDP.LocalAddr().(*net.UDPAddr).Port,
	}
	go func() {
		deliver := func(m protov2.Message) {
			m.RecvUs = monoclock.NowMicros()
			engine.Deliver(m)
		}
		if err := session.ServeInputTCP(inTCP, srv.InputAuthorized, deliver); err != nil {
			log.Printf("input tcp: %v", err)
		}
	}()
	go func() {
		if err := session.ServeInputUDP(inUDP, engine.SessionID, monoclock.NowMicros, srv.NotePing); err != nil {
			log.Printf("input udp: %v", err)
		}
	}()
	go func() {
		if err := srv.Serve(ctrlLn); err != nil {
			log.Printf("control: %v", err)
		}
	}()

	hostname, _ := os.Hostname()
	mdns, err := discovery.NewServiceTXT(hostname, controlPort, []string{"proto=2"})
	if err != nil {
		return nil, fmt.Errorf("mDNS: %w", err)
	}
	log.Printf("ready: control %d, input tcp %d, input udp %d (mDNS proto=2)",
		controlPort, srv.InputTCPPort, srv.InputUDPPort)
	return &service{srv: srv, pairs: pairs, stop: func() {
		mdns.Stop()
		srv.Close()
		ctrlLn.Close()
		inTCP.Close()
		inUDP.Close()
		engine.Close()
	}}, nil
}

// terminalApprover asks on stdin while a tablet pairs (protocol v2 6.5),
// showing the code the tablet also shows. Without an answer within a minute
// the connection is refused.
func terminalApprover() func(session.Hello, net.Addr, string) bool {
	answers := make(chan string)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			answers <- strings.TrimSpace(sc.Text())
		}
		close(answers)
	}()
	var mu sync.Mutex
	return func(h session.Hello, addr net.Addr, code string) bool {
		mu.Lock()
		defer mu.Unlock()
		for drained := false; !drained; { // drop lines typed before the prompt
			select {
			case _, ok := <-answers:
				if !ok {
					drained = true
				}
			default:
				drained = true
			}
		}
		if code != "" {
			fmt.Printf("\n페어링 요청: %s (%s)\n태블릿에 표시된 코드가 %s %s 이면 y를 입력하고 Enter (60초 안에): ", h.Device, addr, code[:3], code[3:])
		} else {
			fmt.Printf("\n연결 요청: %s (%s). 승인하려면 y를 입력하고 Enter (60초 안에): ", h.Device, addr)
		}
		select {
		case a, ok := <-answers:
			approved := ok && strings.EqualFold(a, "y")
			if approved {
				fmt.Println("승인했습니다.")
			} else {
				fmt.Println("거부했습니다.")
			}
			return approved
		case <-time.After(time.Minute):
			fmt.Println("\n응답이 없어 거부했습니다.")
			return false
		}
	}
}
