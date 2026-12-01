package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luke/android-mac/server/internal/extend"
	"github.com/luke/android-mac/server/internal/macvideo"
	"github.com/luke/android-mac/server/internal/menubar"
	"github.com/luke/android-mac/server/internal/session"
	"github.com/luke/android-mac/server/internal/settings"
	"github.com/luke/android-mac/server/internal/tablet"
)

// inAppBundle reports whether the executable is MacTab.app/Contents/MacOS/….
func inAppBundle() bool {
	exe, err := os.Executable()
	return err == nil && strings.Contains(exe, ".app/Contents/MacOS/")
}

const (
	screenRecordingURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	accessibilityURL   = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
)

// app is the menu bar state. Settings apply at once: stream settings to the
// running display, a mode change by reconnecting the tablet.
type app struct {
	dir     string
	path    string // settings.json
	svc     *service
	inShare *inputShareManager

	mu        sync.Mutex
	set       settings.Settings
	device    string // connected tablet, "" when idle
	stream    string // current stream, extend mode
	disp      *extend.Display // the running extend display, nil otherwise
	startErr  string
	screenOK  bool
	accessOK  bool
	lastCheck time.Time
}

func runApp(dir string, displayID uint32) {
	if logDir, err := os.UserHomeDir(); err == nil {
		logDir = filepath.Join(logDir, "Library", "Logs", "MacTab")
		if os.MkdirAll(logDir, 0o755) == nil {
			if f, err := os.OpenFile(filepath.Join(logDir, "mactab.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
				log.SetOutput(io.MultiWriter(os.Stderr, f))
			}
		}
	}
	a := &app{dir: dir, path: filepath.Join(dir, "settings.json")}
	a.inShare = newInputShareManager(dir, a.refresh)
	if a.inShare.readStatus().alive() {
		a.inShare.ensureWatching()
	}
	a.set = settings.Load(a.path)
	menubar.Run(a.action, func() {
		a.checkPermissions(true)
		svc, err := startService(serviceOptions{
			dir: dir, displayID: displayID, gamma: a.set.PressureGamma,
			open: a.open, approve: a.approve, onSession: a.session, onInputShare: a.inputShare,
		})
		a.mu.Lock()
		if err != nil {
			a.startErr = err.Error()
			log.Printf("app: %v", err)
		}
		a.svc = svc
		a.mu.Unlock()
		a.refresh()
	})
}

// open serves each connection with the settings of that moment.
func (a *app) open(h session.Hello, remote net.Addr) (session.Display, error) {
	if a.inShare != nil {
		a.inShare.stop()
	}
	a.mu.Lock()
	s := a.set
	a.mu.Unlock()
	if s.Mode == "tablet" {
		return nil, session.ErrTabletMode
	}
	opt := streamOptions(s)
	opt.PPI = 239
	opt.OnStream = func(desc string) {
		a.mu.Lock()
		a.stream = desc
		a.mu.Unlock()
		a.refresh()
	}
	d, err := extend.Open(opt)(h, remote)
	if err != nil {
		return nil, err
	}
	ed := d.(*extend.Display)
	a.mu.Lock()
	a.disp = ed
	a.mu.Unlock()
	return appDisplay{ed, a}, nil
}

// streamOptions are the menu's stream settings.
func streamOptions(s settings.Settings) extend.Options {
	o := extend.Options{FPS: s.FPS, Codec: s.Codec, Adapt: s.Adapt, ShowCursor: s.ShowCursor, BitrateScale: s.BitrateScale()}
	if s.MaxWidth > 0 {
		o.MaxWidth, o.MaxHeight = s.MaxWidth, 1<<16
	}
	return o
}

// appDisplay forgets the display when the session closes it.
type appDisplay struct {
	*extend.Display
	a *app
}

func (d appDisplay) Close() {
	d.a.mu.Lock()
	if d.a.disp == d.Display {
		d.a.disp = nil
	}
	d.a.mu.Unlock()
	d.Display.Close()
}

func (a *app) approve(h session.Hello, remote net.Addr, code string) bool {
	host, _, _ := net.SplitHostPort(remote.String())
	if code == "" {
		return menubar.Approve("태블릿 연결 요청", fmt.Sprintf("%s (%s)에서 연결하려고 합니다.", h.Device, host), "", 60)
	}
	return menubar.Approve(h.Device+"와 페어링", fmt.Sprintf(
		"태블릿 화면에 같은 코드가 보이면 승인하세요. 한 번 페어링한 태블릿은 다음부터 묻지 않고 연결합니다.\n\n%s", host), code, 60)
}

func (a *app) inputShare(ctx context.Context, h session.Hello, remote net.Addr, command string) session.InputShareReply {
	if a.inShare == nil {
		return session.InputShareReply{State: "unavailable", Status: "입력 공유를 사용할 수 없습니다"}
	}
	return a.inShare.handleRemote(ctx, h, remote, command)
}

func (a *app) session(device string, started bool) {
	if started && a.inShare != nil {
		a.inShare.stop()
	}
	a.mu.Lock()
	if started {
		a.device = device
	} else {
		a.device, a.stream = "", ""
	}
	a.mu.Unlock()
	a.refresh()
}

// checkPermissions reads the two TCC grants; request asks for Screen
// Recording (the system shows its own prompt once).
func (a *app) checkPermissions(request bool) {
	screen := macvideo.ScreenCaptureAllowed(request)
	access := tablet.AccessibilityTrusted()
	a.mu.Lock()
	a.screenOK, a.accessOK, a.lastCheck = screen, access, time.Now()
	a.mu.Unlock()
}

func (a *app) action(action, value string) {
	a.mu.Lock()
	s := a.set
	switch action {
	case "mode":
		s.Mode = value
	case "size":
		s.MaxWidth, _ = strconv.Atoi(value)
	case "fps":
		s.FPS, _ = strconv.Atoi(value)
	case "adapt":
		s.Adapt = value
	case "codec":
		s.Codec = value
	case "cursor":
		s.ShowCursor = !s.ShowCursor
	case "quality":
		s.Quality = value
	}
	old := a.set
	changed := s != old
	if changed {
		a.set = s.Valid()
		if err := settings.Save(a.path, a.set); err != nil {
			log.Printf("app: saving settings: %v", err)
		}
	}
	svc, disp, connected, now := a.svc, a.disp, a.device != "", a.set
	a.mu.Unlock()

	switch {
	case !changed || svc == nil || !connected:
	case now.Mode != old.Mode:
		log.Printf("app: mode %s → %s, reconnecting the tablet", old.Mode, now.Mode)
		svc.srv.Reconnect()
	case disp != nil: // the rest of the menu is stream settings
		go func() {
			if err := disp.Apply(streamOptions(now)); err != nil {
				log.Printf("app: applying settings: %v", err)
			}
		}()
	}

	switch action {
	case "disconnect":
		if svc != nil {
			svc.srv.Disconnect()
		}
	case "unpair":
		if svc != nil {
			svc.pairs.Remove(value)
		}
	case "unpairAll":
		if svc != nil && menubar.Approve("모든 태블릿의 페어링을 해제할까요?", "다음 연결부터 태블릿과 Mac에 코드를 다시 확인해야 합니다.", "", 60) {
			svc.pairs.Remove("")
		}
	case "open":
		menubar.OpenURL(value)
	case "recheck":
		a.checkPermissions(false)
	case "login":
		on := menubar.SetLoginItem(!menubar.LoginItem())
		log.Printf("app: open at login %v", on)
	case "logs":
		if home, err := os.UserHomeDir(); err == nil {
			menubar.OpenURL("file://" + filepath.Join(home, "Library", "Logs", "MacTab"))
		}
	case "inshare_start":
		if svc != nil && connected {
			svc.srv.Disconnect()
		}
		if a.inShare != nil {
			go func() {
				if err := a.inShare.start(true, ""); err != nil {
					log.Printf("app: input share start: %v", err)
				}
				time.Sleep(1500 * time.Millisecond)
				st := a.inShare.readStatus()
				if !st.Ready {
					_ = a.inShare.show()
				}
				a.refresh()
			}()
		}
	case "inshare_show":
		if a.inShare != nil {
			go func() {
				if err := a.inShare.show(); err != nil {
					log.Printf("app: input share show: %v", err)
				}
			}()
		}
	case "inshare_return":
		if a.inShare != nil {
			go func() {
				if err := a.inShare.returnToMac(); err != nil {
					log.Printf("app: input share return: %v", err)
				}
				a.refresh()
			}()
		}
	case "inshare_stop":
		if a.inShare != nil {
			go func() {
				a.inShare.stop()
				a.refresh()
			}()
		}
	case "quit":
		if a.inShare != nil {
			a.inShare.quit()
		}
		if svc != nil {
			svc.stop()
		}
		os.Exit(0)
	}
	a.refresh()
}

func check(title, action, value string, on bool) menubar.Item {
	return menubar.Item{Title: title, Action: action, Value: value, Checked: on}
}

func ifRemoteLabel(remote bool, label string) string {
	base := "연결됨"
	if remote {
		base = "갤럭시탭 조작 중"
	}
	if label != "" {
		return base + " · " + label
	}
	return base
}

// status is the menu's header card.
func status(title, detail, tone, symbol string) menubar.Item {
	return menubar.Item{Kind: "status", Title: title, Detail: detail, Tone: tone, Symbol: symbol}
}

// refresh rebuilds the menu from the current state.
func (a *app) refresh() {
	var inShareSt inputShareStatus
	inShareAvail := a.inShare != nil && a.inShare.available()
	if inShareAvail {
		inShareSt = a.inShare.readStatus()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.set
	var items []menubar.Item
	add := func(it ...menubar.Item) { items = append(items, it...) }
	sep := menubar.Item{Separator: true}
	warn := func(title, action, value string) {
		add(menubar.Item{Title: "⚠︎ " + title, Action: action, Value: value})
	}

	icon := menubar.IconIdle
	switch {
	case a.startErr != "":
		add(status("시작하지 못함", a.startErr, "warn", "exclamationmark.triangle.fill"))
		icon = menubar.IconAttention
	case a.device != "":
		detail := a.stream
		if detail == "" {
			detail = "연결됨"
			if s.Mode == "tablet" {
				detail = "펜 타블렛"
			}
		}
		add(status(a.device, detail, "ok", "checkmark"))
		icon = menubar.IconConnected
	case inShareAvail && inShareSt.Enabled && inShareSt.Ready:
		title := inShareSt.DeviceLabel
		if title == "" {
			title = "입력 공유"
		}
		detail := "입력 공유 연결됨"
		if inShareSt.Remote {
			detail = "입력 공유 · 갤럭시탭 조작 중"
		}
		add(status(title, detail, "ok", "keyboard"))
		icon = menubar.IconConnected
	default:
		add(status("대기 중", "태블릿 앱에서 이 Mac을 고르세요", "", "dot.radiowaves.left.and.right"))
	}
	if !a.screenOK && s.Mode == "extend" {
		warn("화면 기록 권한 필요 · 설정 열기…", "open", screenRecordingURL)
		icon = menubar.IconAttention
	}
	if !a.accessOK {
		warn("손쉬운 사용 권한 필요(펜·터치 입력) · 설정 열기…", "open", accessibilityURL)
		icon = menubar.IconAttention
	}
	if inShareAvail && inShareSt.Enabled && inShareSt.State == "need_permission" {
		warn("입력 공유 권한 필요 · 설정 열기…", "inshare_show", "")
		icon = menubar.IconAttention
	}
	if !a.screenOK || !a.accessOK {
		add(menubar.Item{Title: "권한 다시 확인", Action: "recheck"})
	}
	add(sep)

	// Each setting shows its current value at the right, so the menu reads without opening the submenus.
	add(menubar.Item{Kind: "header", Title: "화면"})
	add(menubar.Item{Title: "모드", Detail: map[string]string{"extend": "확장 모니터", "tablet": "펜 타블렛"}[s.Mode], Sub: []menubar.Item{
			check("확장 모니터", "mode", "extend", s.Mode == "extend"),
			check("펜 타블렛(주 모니터에 그리기)", "mode", "tablet", s.Mode == "tablet"),
		}})
	sizes := []menubar.Item{check("태블릿 원본(최대)", "size", "0", s.MaxWidth == 0)}
	for _, w := range []int{2560, 2220, 1920, 1600, 1480} {
		sizes = append(sizes, check(fmt.Sprintf("최대 너비 %d", w), "size", strconv.Itoa(w), s.MaxWidth == w))
	}
	sizeNow := "태블릿 원본"
	if s.MaxWidth != 0 {
		sizeNow = fmt.Sprintf("너비 %d", s.MaxWidth)
	}
	add(menubar.Item{Title: "전송 해상도", Detail: sizeNow, Sub: sizes})
	add(menubar.Item{Title: "프레임률", Detail: fmt.Sprintf("%dfps", s.FPS), Sub: []menubar.Item{
		check("120fps", "fps", "120", s.FPS == 120),
		check("60fps", "fps", "60", s.FPS == 60),
	}})
	add(menubar.Item{Title: "화질", Detail: map[string]string{"standard": "표준", "high": "높음"}[s.Quality], Sub: []menubar.Item{
			check("표준 · 전력 적게", "quality", "standard", s.Quality == "standard"),
			check("높음 · 비트레이트 2배(5GHz Wi‑Fi에서)", "quality", "high", s.Quality == "high"),
		}})
	add(menubar.Item{Title: "코덱", Detail: map[string]string{"auto": "자동", "hevc": "HEVC", "h264": "H.264"}[s.Codec], Sub: []menubar.Item{
			check("자동(HEVC 우선)", "codec", "auto", s.Codec == "auto"),
			check("HEVC", "codec", "hevc", s.Codec == "hevc"),
			check("H.264", "codec", "h264", s.Codec == "h264"),
		}})
	add(menubar.Item{Title: "연결이 약할 때", Detail: map[string]string{"motion": "120fps 유지", "clarity": "해상도 유지", "off": "조정 안 함"}[s.Adapt], Sub: []menubar.Item{
			check("120fps 유지 · 해상도 낮춤", "adapt", "motion", s.Adapt == "motion"),
			check("해상도 유지 · 60fps로 낮춤", "adapt", "clarity", s.Adapt == "clarity"),
			check("조정하지 않음", "adapt", "off", s.Adapt == "off"),
		}})
	add(check("영상에 Mac 커서 표시", "cursor", "", s.ShowCursor), sep)

	add(menubar.Item{Kind: "header", Title: "연결"})
	if inShareAvail {
		var sub []menubar.Item
		if inShareSt.Enabled {
			line := inShareSt.Status
			if inShareSt.Ready {
				line = ifRemoteLabel(inShareSt.Remote, inShareSt.DeviceLabel)
			}
			sub = append(sub, menubar.Item{Title: line, Disabled: true})
			if inShareSt.Ready {
				sub = append(sub, menubar.Item{Title: "Mac으로 돌아오기", Action: "inshare_return", Disabled: !inShareSt.Remote})
			}
			sub = append(sub, menubar.Item{Title: "입력 공유 중지", Action: "inshare_stop"})
		} else {
			sub = append(sub, menubar.Item{Title: "입력 공유 시작", Action: "inshare_start"})
		}
		sub = append(sub, menubar.Item{Title: "입력 공유 설정…", Action: "inshare_show"})
		now := "꺼짐"
		if inShareSt.Enabled && inShareSt.Ready {
			now = "연결됨"
		} else if inShareSt.Enabled {
			now = "연결 중"
		}
		add(menubar.Item{Title: "입력 공유", Detail: now, Sub: sub})
	}
	var tabs []menubar.Item
	if a.svc != nil {
		for _, d := range a.svc.pairs.List() {
			tabs = append(tabs, menubar.Item{Title: d.Name, Detail: "최근 " + d.LastSeen.Format("1/2 15:04"), Sub: []menubar.Item{
				{Title: "페어링 해제", Action: "unpair", Value: d.Fingerprint},
			}})
		}
	}
	paired := "없음"
	if n := len(tabs); n == 0 {
		tabs = append(tabs, menubar.Item{Title: "없음", Disabled: true})
	} else {
		paired = fmt.Sprintf("%d대", n)
		tabs = append(tabs, sep, menubar.Item{Title: "모두 페어링 해제…", Action: "unpairAll"})
	}
	add(menubar.Item{Title: "페어링된 태블릿", Detail: paired, Sub: tabs})
	add(menubar.Item{Title: "연결 끊기", Action: "disconnect", Disabled: a.device == ""})
	add(sep)

	add(check("로그인 시 자동 실행", "login", "", menubar.LoginItem()))
	add(menubar.Item{Title: "로그 폴더 열기", Action: "logs"})
	add(sep, menubar.Item{Title: "MacTab 종료", Action: "quit"})

	menubar.SetMenu(items)
	menubar.SetIcon(icon)
}
