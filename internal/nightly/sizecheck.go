package nightly

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/palsforge/warden/internal/backup"
	"github.com/palsforge/warden/internal/notify"
)

// A data backup much smaller than the ones before it can mean the world was reset on purpose,
// or that it was lost or replaced by an empty one. Warden can't tell which, so it says so, keeps
// the last normal-sized backup from being pruned, and waits for an admin to look.

// SizeWarning is a data backup that came out much smaller than usual.
type SizeWarning struct {
	At    time.Time `json:"at"`
	Name  string    `json:"name"`           // the small backup
	Size  int64     `json:"size"`           // its size in bytes
	Usual int64     `json:"usual"`          // the typical size of the ones before it
	Kept  string    `json:"kept,omitempty"` // the last normal-sized backup, pinned so it isn't pruned
}

type sizeState struct {
	Warning *SizeWarning `json:"warning,omitempty"`
	// Since: only backups made after this count as "usual" (set when a warning is dismissed, so a
	// world that was reset on purpose becomes the new normal).
	Since time.Time `json:"since,omitzero"`
}

func sizeFile(dataDir string) string { return filepath.Join(dataDir, "backup-size.json") }

func loadSize(dataDir string) sizeState {
	var s sizeState
	if b, err := os.ReadFile(sizeFile(dataDir)); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func saveSize(dataDir string, s sizeState) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := sizeFile(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, sizeFile(dataDir))
}

// CurrentSizeWarning is the warning waiting for an admin, if any.
func CurrentSizeWarning(dataDir string) *SizeWarning { return loadSize(dataDir).Warning }

// DismissSizeWarning clears the warning: the small size was expected (say, a fresh world). From
// now on only backups made after this moment set what "usual" is. The kept backup stays pinned;
// unpin it on the Backups page when it's no longer wanted.
func DismissSizeWarning(dataDir string, now time.Time) error {
	s := loadSize(dataDir)
	s.Warning, s.Since = nil, now
	return saveSize(dataDir, s)
}

// smallFactor: a backup under half the usual size is "much smaller". minEarlier: how many earlier
// backups are needed before there's a usual size at all.
const (
	smallFactor = 2
	minEarlier  = 3
	lookBack    = 7
)

// checkSize compares a new data backup with the ones made before it in the same place.
func checkSize(dir, tag string, a *backup.Archive, since time.Time) (w *SizeWarning, lastNormal string) {
	all, err := backup.ListTag(dir, tag)
	if err != nil {
		return nil, ""
	}
	var earlier []backup.Archive
	for _, x := range all {
		if x.Kind == backup.Data && x.Name != a.Name && x.When.Before(a.When) && x.When.After(since) {
			earlier = append(earlier, x)
		}
	}
	sort.Slice(earlier, func(i, j int) bool { return earlier[i].When.After(earlier[j].When) })
	if len(earlier) > lookBack {
		earlier = earlier[:lookBack]
	}
	if len(earlier) < minEarlier {
		return nil, ""
	}
	sizes := make([]int64, len(earlier))
	for i, x := range earlier {
		sizes[i] = x.Size
	}
	sort.Slice(sizes, func(i, j int) bool { return sizes[i] < sizes[j] })
	usual := sizes[len(sizes)/2]
	if a.Size*smallFactor >= usual {
		return nil, ""
	}
	for _, x := range earlier { // newest first: the latest that was itself normal-sized
		if x.Size*smallFactor >= usual {
			lastNormal = x.Name
			break
		}
	}
	return &SizeWarning{At: a.When, Name: a.Name, Size: a.Size, Usual: usual}, lastNormal
}

// noteSize checks a new data backup's size, and on a much smaller one keeps the last normal
// backup, records the warning and (the first time) sends an alert.
func (b *Backups) noteSize(a *backup.Archive) {
	s := loadSize(b.DataDir)
	w, keep := checkSize(b.LocalDir(), b.Cfg.Backups.Tag, a, s.Since)
	if w == nil {
		return
	}
	if keep != "" && backup.Pin(b.LocalDir(), keep, "kept: a later data backup was much smaller than usual (check the world before unpinning)") == nil {
		w.Kept = keep
	}
	first := s.Warning == nil
	if !first && s.Warning.Kept != "" { // keep pointing at the first normal one
		w.Kept = s.Warning.Kept
	}
	s.Warning = w
	saveSize(b.DataDir, s)
	if first && b.Notify != nil {
		body := fmt.Sprintf("%s is %s; the backups before it were about %s. If the world was reset on purpose, dismiss this on the Backups page. If not, check the world: Warden won't prune %s.",
			w.Name, humanSize(w.Size), humanSize(w.Usual), orNone(w.Kept))
		b.Notify.Send(context.Background(), notify.Warn, "small-backup", "A backup is much smaller than usual", body)
	}
}

func orNone(s string) string {
	if s == "" {
		return "the earlier backups"
	}
	return s
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
