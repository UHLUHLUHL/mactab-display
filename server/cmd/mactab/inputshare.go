package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/luke/android-mac/server/internal/adb"
	"github.com/luke/android-mac/server/internal/session"
)

type directTabletHandoff struct {
	Host              string  `json:"host"`
	Port              int     `json:"port"`
	Fingerprint       string  `json:"fingerprint"`
	TabletFingerprint string  `json:"tabletFingerprint,omitempty"`
	Token             string  `json:"token"`
	Model             string  `json:"model"`
	UpdatedAt         float64 `json:"updatedAt"`
}

type inputShareStatus struct {
	Transport             string  `json:"transport"`
	TransportReason       string  `json:"transportReason"`
	AllowDirectRecovery   bool    `json:"allowDirectRecovery"`
	TabletFingerprint     string  `json:"tabletFingerprint"`
	PID                   int     `json:"pid"`
	Enabled               bool    `json:"enabled"`
	Ready                 bool    `json:"ready"`
	Remote                bool    `json:"remote"`
	HasPermission         bool    `json:"hasPermission"`
	HasTrackpadPermission bool    `json:"hasTrackpadPermission"`
	DeviceCount           *int    `json:"deviceCount,omitempty"`
	DeviceLabel           string  `json:"deviceLabel,omitempty"`
	State                 string  `json:"state"`
	Status                string  `json:"status"`
	UpdatedAt             float64 `json:"updatedAt"`
}

func (s inputShareStatus) alive() bool {
	return s.PID > 0 && syscall.Kill(s.PID, 0) == nil
}

// inputShareManager launches and inspects the standalone MacTab Input Share.app
// helper bundle without linking its Swift/UI runtime into the Go server.
type inputShareManager struct {
	dir          string
	mu           sync.Mutex
	onChange     func()
	watching     bool
	recoveryPeer string
}

func newInputShareManager(dir string, onChange func()) *inputShareManager {
	return &inputShareManager{dir: dir, onChange: onChange}
}

func (m *inputShareManager) statusPath() string {
	return filepath.Join(m.dir, "input-share-status.json")
}

func (m *inputShareManager) directHandoffPath() string {
	return filepath.Join(m.dir, "input-share-direct.json")
}

func (m *inputShareManager) writeDirectHandoff(h directTabletHandoff, path string) error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (m *inputShareManager) findApp() string {
	var candidates []string
	if env := strings.TrimSpace(os.Getenv("MACTAB_INPUT_SHARE_APP")); env != "" {
		candidates = append(candidates, env)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Clean(filepath.Join(exeDir, "..", "Helpers", "MacTab Input Share.app")),
			filepath.Clean(filepath.Join(exeDir, "..", "Resources", "MacTab Input Share.app")),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, "input-share", ".build", "MacTab Input Share.app"),
			filepath.Clean(filepath.Join(cwd, "..", "input-share", ".build", "MacTab Input Share.app")),
			filepath.Clean(filepath.Join(cwd, "..", "..", "input-share", ".build", "MacTab Input Share.app")),
		)
	}
	for _, p := range candidates {
		if _, err := os.Stat(filepath.Join(p, "Contents", "Info.plist")); err == nil {
			return p
		}
	}
	return ""
}

func (m *inputShareManager) available() bool {
	return m.findApp() != ""
}

func (m *inputShareManager) readStatus() inputShareStatus {
	b, err := os.ReadFile(m.statusPath())
	if err != nil {
		return inputShareStatus{State: "stopped", Status: "중지됨"}
	}
	var st inputShareStatus
	if err := json.Unmarshal(b, &st); err != nil {
		return inputShareStatus{State: "stopped", Status: "중지됨"}
	}
	if !st.alive() {
		return inputShareStatus{
			HasPermission:         st.HasPermission,
			HasTrackpadPermission: st.HasTrackpadPermission,
			State:                 "stopped",
			Status:                "중지됨",
		}
	}
	return st
}

func (m *inputShareManager) openURL(background bool, action string, query url.Values) error {
	appPath := m.findApp()
	if appPath == "" {
		return errors.New("입력 공유 앱(MacTab Input Share.app)을 찾을 수 없습니다")
	}
	u := url.URL{Scheme: "mactab-inputshare", Host: action}
	if query != nil {
		u.RawQuery = query.Encode()
	}
	var args []string
	if background {
		args = append(args, "-g")
	}
	args = append(args, "-a", appPath)
	if mgr, err := adb.NewManager(); err == nil && mgr.Path() != "" {
		args = append(args, "--env", "ADB="+mgr.Path())
	}
	args = append(args, "-u", u.String())
	out, err := exec.Command("/usr/bin/open", args...).CombinedOutput()
	if err != nil {
		return errors.New(strings.TrimSpace(string(out)))
	}
	return nil
}

func (m *inputShareManager) startWithDirect(background bool, device string, direct bool) error {
	q := url.Values{}
	if background {
		q.Set("background", "1")
	}
	if device != "" {
		q.Set("device", device)
	}
	if direct {
		q.Set("direct", "1")
	}
	if err := m.openURL(background, "start", q); err != nil {
		return err
	}
	m.ensureWatching()
	return nil
}

func (m *inputShareManager) start(background bool, device string) error {
	return m.startWithDirect(background, device, false)
}

func (m *inputShareManager) show() error {
	if err := m.openURL(false, "show", nil); err != nil {
		return err
	}
	m.ensureWatching()
	return nil
}

func (m *inputShareManager) returnToMac() error {
	if !m.readStatus().alive() {
		return nil
	}
	return m.openURL(true, "return", nil)
}

func (m *inputShareManager) stop() {
	m.quit()
}

func (m *inputShareManager) quit() {
	if !m.readStatus().alive() {
		return
	}
	if err := m.openURL(true, "quit", nil); err != nil {
		log.Printf("inputshare: quit failed: %v", err)
		return
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !m.readStatus().alive() {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
}

// ensureWatching lightly refreshes the MacTab menu only while the helper process is alive.
func (m *inputShareManager) ensureWatching() {
	m.mu.Lock()
	if m.watching || m.onChange == nil {
		m.mu.Unlock()
		return
	}
	m.watching = true
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			m.watching = false
			m.mu.Unlock()
		}()
		prev := m.readStatus()
		deadPolls := 0
		for {
			time.Sleep(1500 * time.Millisecond)
			cur := m.readStatus()
			if cur != prev {
				prev = cur
				m.onChange()
			}
			if !cur.alive() {
				deadPolls++
				if deadPolls >= 2 {
					return
				}
			} else {
				deadPolls = 0
			}
		}
	}()
}

func (m *inputShareManager) toReply(st inputShareStatus) session.InputShareReply {
	state := st.State
	if !st.alive() {
		state = "stopped"
	} else if st.Ready && !st.HasPermission {
		state = "need_permission"
	}
	return session.InputShareReply{
		State:           state,
		Status:          st.Status,
		DeviceLabel:     st.DeviceLabel,
		Transport:       st.Transport,
		TransportReason: st.TransportReason,
		Message:         st.Status,
	}
}

func (m *inputShareManager) handleRemote(ctx context.Context, h session.Hello, remote net.Addr, command string) session.InputShareReply {
	switch command {
	case "recover":
		m.mu.Lock()
		defer m.mu.Unlock()
		st := m.readStatus()
		expected := m.recoveryPeer
		if expected == "" {
			expected = st.TabletFingerprint
		}
		if !st.alive() || !st.AllowDirectRecovery || expected == "" || expected != h.PeerFingerprint {
			return session.InputShareReply{State: "idle"}
		}
		if !m.storeEndpoint(h, remote, m.directHandoffPath()+".recovery") {
			return session.InputShareReply{State: "unavailable"}
		}
		return session.InputShareReply{State: "offered"}
	case "stop":
		m.mu.Lock()
		m.recoveryPeer = ""
		_ = os.Remove(m.directHandoffPath() + ".recovery")
		m.mu.Unlock()
		_ = os.Remove(m.directHandoffPath())
		m.stop()
		if m.onChange != nil {
			m.onChange()
		}
		return session.InputShareReply{State: "stopped", Status: "입력 공유가 중지됐습니다", Message: "입력 공유가 중지됐습니다"}
	case "status":
		return m.toReply(m.readStatus())
	default: // "start"
		if !m.available() {
			return session.InputShareReply{
				State:   "unavailable",
				Status:  "입력 공유 모듈이 포함되어 있지 않습니다",
				Message: "MacTab 앱을 다시 빌드하거나 MacTab Input Share.app 위치를 확인하세요.",
			}
		}
		m.mu.Lock()
		m.recoveryPeer = h.PeerFingerprint
		_ = os.Remove(m.directHandoffPath() + ".recovery")
		hasDirect := m.storeEndpoint(h, remote, m.directHandoffPath())
		m.mu.Unlock()
		cur := m.readStatus()
		if cur.alive() && cur.Enabled && cur.Ready && !hasDirect {
			return m.toReply(cur)
		}
		since := float64(time.Now().UnixNano()) / 1e9
		if cur.UpdatedAt > since {
			since = cur.UpdatedAt
		}
		if err := m.startWithDirect(true, h.Device, hasDirect); err != nil {
			return session.InputShareReply{State: "error", Status: err.Error(), Message: err.Error()}
		}
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return m.toReply(m.readStatus())
			}
			st := m.readStatus()
			fresh := st.alive() && (st.UpdatedAt >= since-0.25 || st.PID != cur.PID)
			if fresh {
				if st.State == "ready" || st.State == "need_adb" || st.State == "need_permission" || st.State == "error" {
					if m.onChange != nil {
						m.onChange()
					}
					return m.toReply(st)
				}
			}
			select {
			case <-ctx.Done():
				return m.toReply(m.readStatus())
			case <-time.After(150 * time.Millisecond):
			}
		}
		st := m.readStatus()
		if m.onChange != nil {
			m.onChange()
		}
		if st.alive() {
			return m.toReply(st)
		}
		return session.InputShareReply{State: "starting", Status: "맥에서 입력 공유를 시작하는 중입니다", Message: "맥에서 입력 공유를 시작하는 중입니다"}
	}
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func (m *inputShareManager) storeEndpoint(h session.Hello, remote net.Addr, path string) bool {
	info := h.InputShareDirect
	if info == nil || remote == nil || info.Port <= 0 || info.Port > 65535 ||
		len(info.Fingerprint) != 64 || info.Fingerprint != h.PeerFingerprint || len(info.Token) != 64 {
		return false
	}
	transportFP := info.Fingerprint
	if info.ServerFingerprint != "" {
		if !isHex64(info.ServerFingerprint) {
			return false
		}
		transportFP = strings.ToLower(info.ServerFingerprint)
	}
	host, _, err := net.SplitHostPort(remote.String())
	if err != nil || host == "" {
		return false
	}
	if err := m.writeDirectHandoff(directTabletHandoff{
		Host: host, Port: info.Port, Fingerprint: transportFP, TabletFingerprint: h.PeerFingerprint,
		Token: info.Token, Model: h.Device, UpdatedAt: float64(time.Now().UnixNano()) / 1e9,
	}, path); err != nil {
		log.Printf("inputshare: write direct handoff failed: %v", err)
		return false
	}
	return true
}
