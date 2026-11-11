package extend

import (
	"encoding/json"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// profiles remembers, per network, the rung and bitrate the link last held, so the next
// session there starts at it instead of rediscovering it (the "place profile" as part of
// adaptation). The network is the tablet's /24 (IPv4) or /64 (IPv6) subnet: a phone
// hotspot and the home router give different subnets.
type profiles struct {
	path string
	mu   sync.Mutex
	m    map[string]profile
}

type profile struct {
	Rung    string    `json:"rung"` // rungName
	Bitrate int       `json:"bitrate"`
	Updated time.Time `json:"updated"`
}

// openProfiles loads ~/Library/Application Support/MacTab/adapt.json; a missing or
// unreadable file starts empty. An empty path keeps profiles in memory only.
func openProfiles(path string) *profiles {
	p := &profiles{path: path, m: map[string]profile{}}
	if path == "" {
		return p
	}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &p.m); err != nil {
			log.Printf("extend: ignoring %s: %v", path, err)
			p.m = map[string]profile{}
		}
	}
	return p
}

func defaultProfilePath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "MacTab", "adapt.json")
}

func (p *profiles) get(key string) (profile, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.m[key]
	return v, ok
}

func (p *profiles) put(key string, v profile) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.m[key]; ok && old.Rung == v.Rung && old.Bitrate == v.Bitrate {
		return
	}
	v.Updated = time.Now()
	p.m[key] = v
	if p.path == "" {
		return
	}
	b, _ := json.MarshalIndent(p.m, "", "  ")
	if err := os.MkdirAll(filepath.Dir(p.path), 0o755); err == nil {
		tmp := p.path + ".tmp"
		if err = os.WriteFile(tmp, b, 0o644); err == nil {
			err = os.Rename(tmp, p.path)
		}
		if err != nil {
			log.Printf("extend: saving %s: %v", p.path, err)
		}
	}
}

// networkKey names the tablet's network by its subnet.
func networkKey(remote net.IP) string {
	if v4 := remote.To4(); v4 != nil {
		return (&net.IPNet{IP: v4.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)}).String()
	}
	return (&net.IPNet{IP: remote.Mask(net.CIDRMask(64, 128)), Mask: net.CIDRMask(64, 128)}).String()
}
