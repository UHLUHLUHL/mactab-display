package main

import (
	"bufio"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var defaultDesktopMode string

func main() {
	port := flag.Int("port", 49200, "TCP port to listen on")
	name := flag.String("name", "", "Display name advertised over mDNS (defaults to hostname)")
	token := flag.String("token", "", "Override the persistent connection key")
	macEdge := flag.String("mac-edge", "left", "Windows screen edge where Mac is located (left, right, top, bottom)")
	scaleDPI := flag.Bool("dpi-scale", true, "Scale pointer delta by Windows DPI factor")
	restoreDisplays := flag.Bool("restore-displays", false, "Restore the saved Windows display arrangement, then exit")
	bridge := flag.Bool("exchange-bridge", false, "Private IPC helper for the isolated Mac app")
	dragProbe := flag.Bool("native-drag-probe", defaultDesktopMode == "native-drag-probe", "Run the isolated local OLE feasibility probe")
	probeFolder := flag.String("probe-folder", "", "Private fixture folder for the native drag diagnostic")
	flag.Parse()
	if *dragProbe {
		log.SetOutput(os.Stdout)
		if err := runNativeDragProbe(*probeFolder); err != nil {
			log.Print("G0 startup failed: ", err)
			if defaultDesktopMode == "native-drag-probe" {
				fmt.Print("Press Enter to close this diagnostic console...")
				_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
			}
			os.Exit(1)
		}
		return
	}
	if *bridge {
		runExchangeBridge()
		return
	}
	if *restoreDisplays {
		m := newWorkspaceManager()
		reply := m.handle(Message{Type: "displayProfile", Profile: "laptop"})
		if !reply.Success {
			log.Fatal(reply.Message)
		}
		log.Println(reply.Message)
		return
	}
	startDesktopDiagnostics()
	security, err := loadDesktopSecurity(*token)
	if err != nil {
		log.Fatalf("Cannot load the Input Share identity: %v", err)
	}
	*token = security.Token
	log.Printf("Device code: %s", security.Fingerprint[:16])
	fmt.Fprintf(os.Stdout, "Connection key (enter only in your Mac Input Share app): %s\n", security.Token)

	InitPlatform()
	elevated := IsElevated()
	screen := GetVirtualScreen()

	hostName, err := os.Hostname()
	if err != nil || hostName == "" {
		hostName = "Windows-PC"
	}
	if *name == "" {
		*name = hostName
	}
	deviceID := stableID(hostName)

	log.Printf("MacTab Input Share Windows Agent starting...")
	log.Printf("  Host: %s | Screen: %dx%d (origin %d,%d) | DPI: %.0f (%.2fx)",
		*name, screen.Width, screen.Height, screen.Left, screen.Top, screen.DPI, screen.DPIScale())
	log.Printf("  Mac edge: %s | DPI delta scaling: %v | Elevated (UIPI bypass): %v",
		*macEdge, *scaleDPI, elevated)
	if !elevated {
		log.Printf("  [Note] Not running as Administrator. Input over elevated windows (Task Manager, UAC, etc.) will be blocked by UIPI.")
	}

	ln, err := tls.Listen("tcp", fmt.Sprintf(":%d", *port), &tls.Config{Certificates: []tls.Certificate{security.Certificate}, MinVersion: tls.VersionTLS13})
	if err != nil {
		log.Fatalf("Failed to listen on :%d: %v", *port, err)
	}
	defer ln.Close()

	txt := []string{
		"os=windows",
		"proto=2",
		fmt.Sprintf("w=%d", screen.Width),
		fmt.Sprintf("h=%d", screen.Height),
	}
	adv := NewMDNSAdvertiser(*name, *port, txt)
	if err := adv.Start(); err != nil {
		log.Printf("Warning: mDNS advertiser failed (%v). You can still connect by IP.", err)
	} else {
		log.Printf("  mDNS advertising _mactab-input._tcp on port %d", *port)
		defer adv.Stop()
	}

	beacon := NewUDPBeacon(*name, *port)
	if err := beacon.Start(); err != nil {
		log.Printf("Warning: UDP beacon failed (%v)", err)
	} else {
		defer beacon.Stop()
	}

	workspace := newWorkspaceManager()
	exchange := &exchangeHub{}
	hook := NewMouseHook()
	hook.Start()
	defer hook.Stop()

	kbdHook := NewKeyboardHook()
	kbdHook.PreparePaste = exchange.paste
	kbdHook.CancelExchange = exchange.cancelIfBusy
	kbdHook.EmergencyRelease = func() { hook.SetCapturing(false, 0, 0) }
	kbdHook.RestoreDisplays = func() {
		reply := workspace.handle(Message{Type: "displayProfile", Profile: "laptop", SwitchInput: true})
		log.Println(reply.Message)
	}
	kbdHook.Start()
	defer kbdHook.Stop()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Println("Shutting down...")
		ln.Close()
	}()

	log.Printf("Ready. Listening on 0.0.0.0:%d", *port)
	log.Printf("Windows 화면 복구: Ctrl + Alt + Shift + F12")
	var activeSession atomic.Bool
	pending := make(chan struct{}, 8)
	var sessions sync.WaitGroup
	var connections sync.Map
	for {
		rawConn, err := ln.Accept()
		if err != nil {
			break
		}
		select {
		case pending <- struct{}{}:
		default:
			rawConn.Close()
			continue
		}
		sessions.Add(1)
		connections.Store(rawConn, struct{}{})
		go func(rawConn net.Conn) {
			defer func() { <-pending; connections.Delete(rawConn); sessions.Done() }()
			_ = rawConn.SetDeadline(time.Now().Add(10 * time.Second))
			if conn, ok := rawConn.(*tls.Conn); ok {
				if err := conn.Handshake(); err != nil {
					rawConn.Close()
					return
				}
			}
			_ = rawConn.SetDeadline(time.Time{})
			runSession(rawConn, sessionConfig{
				deviceID:   deviceID,
				deviceName: *name,
				token:      *token,
				macEdge:    *macEdge,
				scaleDPI:   *scaleDPI,
				elevated:   elevated,
				workspace:  workspace,
				exchange:   exchange,
				acquire:    func() bool { return activeSession.CompareAndSwap(false, true) },
				release:    func() { activeSession.Store(false) },
			}, hook, kbdHook)
		}(rawConn)
	}
	connections.Range(func(key, value any) bool { _ = key.(net.Conn).Close(); return true })
	sessions.Wait()
}

type sessionConfig struct {
	exchange       *exchangeHub
	deviceID       string
	deviceName     string
	token          string
	macEdge        string
	scaleDPI       bool
	elevated       bool
	workspace      *workspaceManager
	acquire        func() bool
	release        func()
	injectKeyboard func([8]byte, [8]byte)
}

func resolveReturnCursorPos(s VirtualScreen, mons []MonitorInfo, bridges []EdgeBridge, fallbackWinEdge, targetID, macEdge string, macPos float64) (int, int, bool) {
	pos := clamp01(macPos)
	if macPos == 0 {
		pos = 0.5
	}
	const inset = 6
	for _, b := range bridges {
		if macEdge != "" && b.MacEdge != macEdge {
			continue
		}
		for _, m := range mons {
			if m.ID != b.MonitorID {
				continue
			}
			span := b.MacMax - b.MacMin
			t := 0.5
			if span > 0.001 {
				t = clamp01((pos - b.MacMin) / span)
			}
			winFrac := clamp01(b.WinMin + t*(b.WinMax-b.WinMin))
			return edgePointInMonitor(s, m, b.WinEdge, winFrac, inset)
		}
	}
	if m, ok := FindTargetMonitor(mons, targetID, 0, 0); ok {
		return edgePointInMonitor(s, m, fallbackWinEdge, pos, inset)
	}
	return 0, 0, false
}

func edgePointInMonitor(s VirtualScreen, m MonitorInfo, winEdge string, frac float64, inset int) (int, int, bool) {
	f := clamp01(frac)
	left := s.Left + m.X
	top := s.Top + m.Y
	switch winEdge {
	case "left":
		return left + inset, top + int(math.Round(f*float64(m.Height-1))), true
	case "right":
		return left + m.Width - 1 - inset, top + int(math.Round(f*float64(m.Height-1))), true
	case "top":
		return left + int(math.Round(f*float64(m.Width-1))), top + inset, true
	case "bottom":
		return left + int(math.Round(f*float64(m.Width-1))), top + m.Height - 1 - inset, true
	}
	return 0, 0, false
}

func monitorsSignature(mons []MonitorInfo) string {
	var b []byte
	for _, m := range mons {
		b = append(b, fmt.Sprintf("%s:%d,%d,%dx%d;", m.ID, m.X, m.Y, m.Width, m.Height)...)
	}
	return string(b)
}

func stableID(seed string) string {
	sum := sha256.Sum256([]byte("mactab-win:" + seed))
	return hex.EncodeToString(sum[:8])
}
