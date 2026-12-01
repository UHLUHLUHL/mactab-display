package pairing

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Device is a paired tablet, keyed by its certificate fingerprint.
type Device struct {
	Fingerprint string    `json:"-"`
	Name        string    `json:"name"`
	Added       time.Time `json:"added"`
	LastSeen    time.Time `json:"lastSeen"`
}

// Store is the list of paired tablets (trusted.json). An empty path keeps it
// in memory only.
type Store struct {
	path string
	mu   sync.Mutex
	m    map[string]Device
}

// OpenStore loads path; a missing or unreadable file starts empty.
func OpenStore(path string) *Store {
	s := &Store{path: path, m: map[string]Device{}}
	if path == "" {
		return s
	}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &s.m); err != nil {
			log.Printf("pairing: ignoring %s: %v", path, err)
			s.m = map[string]Device{}
		}
	}
	return s
}

// Contains checks a background recovery offer without rewriting trusted.json on each poll.
func (s *Store) Contains(fp string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.m[fp]
	return ok
}

// Trusted reports whether fp is paired and, if so, records it as seen now.
func (s *Store) Trusted(fp string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.m[fp]
	if ok {
		d.LastSeen = time.Now()
		s.m[fp] = d
		s.saveLocked()
	}
	return ok
}

// Add pairs fp under name.
func (s *Store) Add(fp, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.m[fp] = Device{Name: name, Added: now, LastSeen: now}
	s.saveLocked()
}

// Remove unpairs fp; "" removes every tablet.
func (s *Store) Remove(fp string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fp == "" {
		s.m = map[string]Device{}
	} else {
		delete(s.m, fp)
	}
	s.saveLocked()
}

// List returns the paired tablets, most recently seen first.
func (s *Store) List() []Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Device, 0, len(s.m))
	for fp, d := range s.m {
		d.Fingerprint = fp
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

func (s *Store) saveLocked() {
	if s.path == "" {
		return
	}
	b, _ := json.MarshalIndent(s.m, "", "  ")
	err := os.MkdirAll(filepath.Dir(s.path), 0o700)
	if err == nil {
		err = writeFile(s.path, b, 0o600)
	}
	if err != nil {
		log.Printf("pairing: saving %s: %v", s.path, err)
	}
}
