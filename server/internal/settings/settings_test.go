package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTripAndRepair(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s", "settings.json")
	if got := Load(p); got != Default() {
		t.Fatalf("missing file: %+v", got)
	}
	s := Default()
	s.Mode, s.MaxWidth, s.FPS, s.Adapt = "tablet", 1920, 60, "clarity"
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	if got := Load(p); got != s {
		t.Fatalf("got %+v", got)
	}
	os.WriteFile(p, []byte(`{"mode":"x","fps":30,"adapt":"y","maxWidth":10,"showCursor":false}`), 0o600)
	got := Load(p)
	want := Default()
	want.ShowCursor = false
	if got != want {
		t.Fatalf("repair: %+v", got)
	}
}

func TestQuality(t *testing.T) {
	for q, want := range map[string]float64{"standard": 1, "high": 2, "max": 1, "": 1} {
		s := Default()
		s.Quality = q
		s = s.Valid()
		if got := s.BitrateScale(); got != want {
			t.Errorf("quality %q: scale %v, want %v", q, got, want)
		}
	}
}
