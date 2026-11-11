// Command mactab runs the protocol v2 pen-tablet mode (design doc stage 1):
// no video, S Pen input from the tablet is posted as macOS tablet events.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/luke/android-mac/server/internal/discovery"
	"github.com/luke/android-mac/server/internal/monoclock"
	"github.com/luke/android-mac/server/internal/session"
	"github.com/luke/android-mac/server/internal/tablet"
)

const controlPort = 9000

func main() {
	displayFlag := flag.Uint("display", 0, "CGDirectDisplayID of the target display (0 = main display)")
	gamma := flag.Float64("pressure-gamma", 1, "pressure curve exponent: 1 linear, below 1 makes light pressure heavier")
	flag.Parse()
	if *gamma <= 0 {
		log.Fatal("-pressure-gamma must be positive")
	}

	if !tablet.AccessibilityTrusted() {
		log.Println("WARNING: Accessibility permission is not granted; pen events will be dropped.")
		log.Println("System Settings → Privacy & Security → Accessibility: allow this terminal or binary.")
	}

	displayID := uint32(*displayFlag)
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
		log.Fatal(err)
	}
	log.Printf("target display 0x%x: %.0fx%.0f pt at (%.0f,%.0f), rotation %d",
		displayID, first.Display.Width, first.Display.Height, first.Display.X, first.Display.Y, first.Rotation)

	sink := tablet.NewSink(tablet.CGPoster{}, tablet.Mapper{Display: first.Display, Area: first.Area}, tablet.PressureCurve{Gamma: *gamma})
	engine := session.NewEngine(sink, func(c session.Config) {
		sink.SetMapper(tablet.Mapper{Display: c.Display, Area: c.Area})
	})
	go engine.Run()

	inTCP, err := net.Listen("tcp", ":0")
	if err != nil {
		log.Fatalf("input tcp: %v", err)
	}
	inUDP, err := net.ListenPacket("udp", ":0")
	if err != nil {
		log.Fatalf("input udp: %v", err)
	}
	go func() {
		if err := session.ServeInputTCP(inTCP, engine.Deliver); err != nil {
			log.Printf("input tcp: %v", err)
		}
	}()
	go func() {
		if err := session.ServeInputUDP(inUDP, engine.Deliver, engine.SessionID, monoclock.NowMicros); err != nil {
			log.Printf("input udp: %v", err)
		}
	}()

	ctrlLn, err := net.Listen("tcp", fmt.Sprintf(":%d", controlPort))
	if err != nil {
		log.Fatalf("control: %v", err)
	}
	srv := &session.Server{
		Engine:       engine,
		Approve:      terminalApprover(),
		Target:       target,
		NowMicros:    monoclock.NowMicros,
		InputTCPPort: inTCP.Addr().(*net.TCPAddr).Port,
		InputUDPPort: inUDP.LocalAddr().(*net.UDPAddr).Port,
	}
	go func() {
		if err := srv.Serve(ctrlLn); err != nil {
			log.Printf("control: %v", err)
		}
	}()

	hostname, _ := os.Hostname()
	mdns, err := discovery.NewServiceTXT(hostname, controlPort, []string{"proto=2"})
	if err != nil {
		log.Fatalf("mDNS: %v", err)
	}
	log.Printf("pen tablet mode ready: control %d, input tcp %d, input udp %d (mDNS proto=2)",
		controlPort, srv.InputTCPPort, srv.InputUDPPort)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Println("shutting down...")
	mdns.Stop()
	srv.Close()
	ctrlLn.Close()
	inTCP.Close()
	inUDP.Close()
	engine.Close()
}

// terminalApprover asks on stdin before a session starts. Protocol v2
// section 7 requires approval on the Mac while sessions are plaintext;
// the menu bar UI does not exist yet, so the terminal stands in for it.
// Without an answer within a minute the connection is refused.
func terminalApprover() func(session.Hello, net.Addr) bool {
	answers := make(chan string)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			answers <- strings.TrimSpace(sc.Text())
		}
		close(answers)
	}()
	var mu sync.Mutex
	return func(h session.Hello, addr net.Addr) bool {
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
		fmt.Printf("\n연결 요청: %s (%s). 승인하려면 y를 입력하고 Enter (60초 안에): ", h.Device, addr)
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
