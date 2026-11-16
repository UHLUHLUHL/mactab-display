package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type displayBackend interface {
	snapshot() ([]byte, error)
	split(string) error
	restore([]byte) error
	input(string) (uint32, error)
	setInput(string, uint32) error
	// active reports whether the shared monitor still has an active Windows
	// desktop path. Windows can re-enable it on its own (see ensureSplit).
	active(string) (bool, error)
}
type workspaceRecord struct {
	Original []byte `json:"original"`
	Shared   string `json:"shared"`
	External bool   `json:"external"`
	MacInput uint32 `json:"macInput,omitempty"`
	Profile  string `json:"profile,omitempty"`
}
type workspaceManager struct {
	mu      sync.Mutex
	backend displayBackend
	path    string
	record  workspaceRecord
	profile atomic.Value
}

func newWorkspaceManager() *workspaceManager {
	dir, _ := os.UserConfigDir()
	m := &workspaceManager{backend: newDisplayBackend(), path: filepath.Join(dir, "MacTabInputShareWindows", "display-session.json")}
	if data, err := os.ReadFile(m.path); err == nil {
		_ = json.Unmarshal(data, &m.record)
	}
	m.profile.Store(m.record.Profile)
	return m
}
func (m *workspaceManager) currentProfile() string {
	v := m.profile.Load()
	if v == nil {
		return ""
	}
	return v.(string)
}
func (m *workspaceManager) save() error {
	if m.path == "" {
		return nil
	}
	data, err := json.Marshal(m.record)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(m.path), 0700); err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err = os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}
func (m *workspaceManager) handle(request Message) Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer func() { m.profile.Store(m.record.Profile) }()
	reply := Message{Type: "displayProfile", Profile: request.Profile, SharedMonitor: m.record.Shared}
	shared := request.SharedMonitor
	if shared == "" {
		shared = m.record.Shared
	}
	if request.Type == "displayProbe" {
		reply.Type = "displayProbe"
		v, err := m.backend.input(shared)
		if err != nil {
			reply.Message = err.Error()
			return reply
		}
		reply.Success = true
		reply.InputSource = v
		return reply
	}
	if request.Profile != "independent" && request.Profile != "laptop" && request.Profile != "external" {
		reply.Message = "알 수 없는 화면 구성입니다"
		return reply
	}
	fail := func(err error) Message { reply.Message = err.Error(); return reply }
	macInput := request.InputSource
	if macInput == 0 {
		macInput = m.record.MacInput
	}
	if macInput == 0 {
		macInput = 0x11
	}
	if macInput != 0x11 && macInput != 0x12 {
		return fail(errors.New("Mac 입력은 HDMI 1 또는 HDMI 2여야 합니다"))
	}
	if request.Profile == "external" {
		if m.record.External {
			if request.SwitchInput {
				if err := m.backend.restore(m.record.Original); err != nil {
					return fail(err)
				}
				err := m.backend.setInput(m.record.Shared, macInput)
				splitErr := m.backend.split(m.record.Shared)
				if err != nil {
					return fail(err)
				}
				if splitErr != nil {
					return fail(splitErr)
				}
			}
			resplit := false
			if !request.SwitchInput {
				// The record only says that this agent disabled the Dell once.
				// SetDisplayConfig is applied without SAVE_TO_DATABASE, so a
				// hot-plug (the Dell DP link changing when its OSD input is
				// switched), sleep/wake or reboot makes Windows re-apply its
				// stored LG+Dell topology. Check the live topology instead of
				// trusting the record.
				var err error
				if resplit, err = m.ensureSplit(); err != nil {
					return fail(err)
				}
			}
			previousInput := m.record.MacInput
			m.record.MacInput = macInput
			if err := m.save(); err != nil {
				m.record.MacInput = previousInput
				return fail(err)
			}
			reply.Success = true
			reply.SharedMonitor = m.record.Shared
			reply.Message = "Mac 화면 구성을 유지합니다"
			if resplit {
				reply.Message = "Windows가 다시 켠 Dell 화면을 껐습니다"
			}
			return reply
		}
		original, err := m.backend.snapshot()
		if err != nil {
			return fail(err)
		}
		if shared == "" {
			return fail(errors.New("공유할 Alienware 모니터를 먼저 선택하세요"))
		}
		prior := m.record
		m.record = workspaceRecord{Original: original, Shared: shared, MacInput: macInput}
		if err = m.save(); err != nil {
			m.record = prior
			return fail(err)
		}
		switched := false
		if request.SwitchInput {
			if err = m.backend.setInput(shared, macInput); err != nil {
				_ = m.backend.setInput(shared, 0x0f)
				m.record = prior
				_ = m.save()
				return fail(err)
			}
			switched = true
		}
		if err = m.backend.split(shared); err != nil {
			_ = m.backend.restore(original)
			if switched {
				_ = m.backend.setInput(shared, 0x0f)
			}
			m.record = prior
			_ = m.save()
			return fail(err)
		}
		m.record.External = true
		m.record.Profile = "external"
		if err = m.save(); err != nil {
			_ = m.backend.restore(original)
			if switched {
				_ = m.backend.setInput(shared, 0x0f)
			}
			m.record = prior
			_ = m.save()
			return fail(err)
		}
		reply.SharedMonitor = shared
		reply.InputSource = macInput
	} else if m.record.External {
		if err := m.backend.restore(m.record.Original); err != nil {
			return fail(err)
		}
		if request.SwitchInput {
			if err := m.backend.setInput(m.record.Shared, 0x0f); err != nil {
				_ = m.backend.split(m.record.Shared)
				return fail(errors.New("DP 입력으로 전환하지 못해 Mac 화면 구성을 유지했습니다. 모니터 입력을 직접 바꾼 뒤 자동 전환을 끄고 다시 시도하세요"))
			}
		}
		m.record.External = false
		m.record.Profile = request.Profile
		if err := m.save(); err != nil {
			m.record.External = true
			m.record.Profile = "external"
			_ = m.backend.split(m.record.Shared)
			if request.SwitchInput {
				_ = m.backend.setInput(m.record.Shared, macInput)
			}
			return fail(err)
		}
		reply.InputSource = 0x0f
	} else {
		prior := m.record
		if shared != "" {
			m.record.Shared = shared
		}
		if request.SwitchInput {
			target := shared
			if target == "" {
				target = "AW2525HM"
			}
			if err := m.backend.setInput(target, 0x0f); err != nil {
				m.record = prior
				return fail(err)
			}
		}
		m.record.Profile = request.Profile
		if err := m.save(); err != nil {
			m.record = prior
			return fail(err)
		}
	}
	reply.Success = true
	if request.SwitchInput {
		reply.Message = "모니터 입력과 화면 구성을 적용했습니다"
	} else {
		reply.Message = "화면 구성을 적용했습니다. Dell 입력은 설정한 DP / HDMI 포트에서 직접 선택하세요"
	}
	return reply
}

// ensureSplit disables the shared monitor again when Windows has re-enabled
// it while the external profile is recorded. It reports whether it had to.
func (m *workspaceManager) ensureSplit() (bool, error) {
	if !m.record.External || m.record.Shared == "" {
		return false, nil
	}
	active, err := m.backend.active(m.record.Shared)
	if err != nil {
		return false, err
	}
	if !active {
		return false, nil
	}
	if err = m.backend.split(m.record.Shared); err != nil {
		return false, err
	}
	return true, nil
}

// enforce is the watcher entry point used by the session when the Windows
// monitor list changes while the external profile is in use.
func (m *workspaceManager) enforce() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ensureSplit()
}

// enforceBudget stops the watcher from fighting Windows forever: at most
// limit re-splits inside window. After that the user must re-apply manually.
type enforceBudget struct {
	attempts []time.Time
}

func (b *enforceBudget) allow(now time.Time, limit int, window time.Duration) bool {
	kept := b.attempts[:0]
	for _, t := range b.attempts {
		if now.Sub(t) < window {
			kept = append(kept, t)
		}
	}
	b.attempts = kept
	if len(b.attempts) >= limit {
		return false
	}
	b.attempts = append(b.attempts, now)
	return true
}
