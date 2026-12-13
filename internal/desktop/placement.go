package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Default window size, in pixels.
const (
	DefaultWidth  = 1280
	DefaultHeight = 860
	MinWidth      = 720
	MinHeight     = 520
)

// Placement is the window's size and position, remembered per Windows user and instance.
type Placement struct {
	X, Y, W, H int
	Maximized  bool
}

// Valid says p is worth restoring (a window someone could actually see and use).
func (p Placement) Valid() bool {
	return p.W >= MinWidth && p.H >= MinHeight && p.W <= 16384 && p.H <= 16384 &&
		p.X > -16384 && p.Y > -16384 && p.X < 32768 && p.Y < 32768
}

// PlacementPath is where a user's window placement is kept: their own local app data, not
// Warden's protected data folder.
func PlacementPath(localAppData, name string) string {
	f := "window.json"
	if name != "" {
		f = "window-" + name + ".json"
	}
	return filepath.Join(localAppData, "Palsforge Warden", f)
}

// LoadPlacement reads a saved placement; ok is false when there's none worth using.
func LoadPlacement(path string) (Placement, bool) {
	var p Placement
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &p) != nil || !p.Valid() {
		return Placement{}, false
	}
	return p, true
}

// SavePlacement writes p (an invalid one, such as a minimized window's, is skipped).
func SavePlacement(path string, p Placement) error {
	if !p.Valid() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(p)
	return os.WriteFile(path, b, 0o600)
}
