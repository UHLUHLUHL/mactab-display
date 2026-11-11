// Package settings is the menu bar app's saved configuration
// (~/Library/Application Support/MacTab/settings.json).
package settings

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
)

// Settings apply from the next tablet connection.
type Settings struct {
	Mode          string  `json:"mode"`          // "extend" or "tablet"
	MaxWidth      int     `json:"maxWidth"`      // largest transmit width, 0 for the tablet's own
	FPS           int     `json:"fps"`           // 120 or 60
	Adapt         string  `json:"adapt"`         // "motion", "clarity" or "off"
	Codec         string  `json:"codec"`         // "auto", "hevc" or "h264"
	ShowCursor    bool    `json:"showCursor"`    // draw the Mac cursor into the video
	PressureGamma float64 `json:"pressureGamma"` // 1 linear
}

// Default is what a first launch uses.
func Default() Settings {
	return Settings{Mode: "extend", FPS: 120, Adapt: "motion", Codec: "auto", ShowCursor: true, PressureGamma: 1}
}

// Valid replaces unknown values with defaults.
func (s Settings) Valid() Settings {
	d := Default()
	if s.Mode != "extend" && s.Mode != "tablet" {
		s.Mode = d.Mode
	}
	if s.FPS != 120 && s.FPS != 60 {
		s.FPS = d.FPS
	}
	if s.Adapt != "motion" && s.Adapt != "clarity" && s.Adapt != "off" {
		s.Adapt = d.Adapt
	}
	if s.Codec != "auto" && s.Codec != "hevc" && s.Codec != "h264" {
		s.Codec = d.Codec
	}
	if s.MaxWidth < 0 || (s.MaxWidth > 0 && s.MaxWidth < 320) {
		s.MaxWidth = 0
	}
	if s.PressureGamma <= 0 {
		s.PressureGamma = d.PressureGamma
	}
	return s
}

// Load reads path; a missing or broken file gives Default.
func Load(path string) Settings {
	s := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	if err := json.Unmarshal(b, &s); err != nil {
		log.Printf("settings: ignoring %s: %v", path, err)
		return Default()
	}
	return s.Valid()
}

// Save writes s to path atomically.
func Save(path string, s Settings) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
