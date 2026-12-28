package nightly

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/palsforge/warden/internal/backup"
	"github.com/palsforge/warden/internal/config"
)

// fakeArchive writes a file with a backup's name and the given size, made `daysAgo` days before
// base, and returns it as listed.
func fakeArchive(t *testing.T, dir string, base time.Time, daysAgo int, size int) *backup.Archive {
	t.Helper()
	at := base.Add(-time.Duration(daysAgo) * 24 * time.Hour)
	name := backup.FileName("test", backup.Data, at)
	if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	all, _ := backup.ListTag(dir, "test")
	for i := range all {
		if all[i].Name == name {
			return &all[i]
		}
	}
	t.Fatal("not listed")
	return nil
}

func sizeRig(t *testing.T) (*Backups, string, time.Time) {
	data := t.TempDir()
	b := &Backups{Cfg: config.Warden{Backups: config.Backups{Tag: "test"}}, DataDir: data}
	os.MkdirAll(b.LocalDir(), 0o755)
	return b, b.LocalDir(), time.Date(2026, 12, 17, 4, 0, 0, 0, time.Local)
}

func TestSmallBackupWarns(t *testing.T) {
	b, dir, now := sizeRig(t)
	for d := 5; d >= 1; d-- {
		fakeArchive(t, dir, now, d, 5000)
	}
	normal := fakeArchive(t, dir, now, 0, 4900) // a normal one: no warning
	b.noteSize(normal)
	if CurrentSizeWarning(b.DataDir) != nil {
		t.Fatal("warned about a normal backup")
	}
	small := fakeArchive(t, dir, now.Add(24*time.Hour), 0, 190)
	b.noteSize(small)
	w := CurrentSizeWarning(b.DataDir)
	if w == nil || w.Name != small.Name || w.Usual != 5000 || w.Kept != normal.Name {
		t.Fatalf("warning %+v", w)
	}
	// the last normal backup is kept from pruning
	if pin, err := os.ReadFile(filepath.Join(dir, normal.Name+".keep")); err != nil || !strings.Contains(string(pin), "much smaller") {
		t.Fatalf("not pinned: %v %q", err, pin)
	}
	// a second small one keeps pointing at the first normal backup
	small2 := fakeArchive(t, dir, now.Add(48*time.Hour), 0, 200)
	b.noteSize(small2)
	if w := CurrentSizeWarning(b.DataDir); w.Name != small2.Name || w.Kept != normal.Name {
		t.Fatalf("second warning %+v", w)
	}
	// dismissed: the small size becomes the new normal (only later backups count)
	if err := DismissSizeWarning(b.DataDir, now.Add(49*time.Hour)); err != nil {
		t.Fatal(err)
	}
	small3 := fakeArchive(t, dir, now.Add(72*time.Hour), 0, 195)
	b.noteSize(small3)
	if w := CurrentSizeWarning(b.DataDir); w != nil {
		t.Fatalf("warned again after a dismissal: %+v", w)
	}
}

func TestSmallBackupNeedsHistory(t *testing.T) {
	b, dir, now := sizeRig(t)
	fakeArchive(t, dir, now, 2, 5000)
	fakeArchive(t, dir, now, 1, 5000)
	b.noteSize(fakeArchive(t, dir, now, 0, 10)) // two earlier backups aren't enough to know "usual"
	if CurrentSizeWarning(b.DataDir) != nil {
		t.Fatal("warned with too little history")
	}
}

func TestHumanSize(t *testing.T) {
	for n, want := range map[int64]string{190 * 1024: "190 KB", 5 << 20: "5.0 MB", 3 << 30: "3.0 GB", 12: "12 bytes"} {
		if got := humanSize(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}
