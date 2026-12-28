package nightly

import (
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/palsforge/warden/internal/backup"
)

// The state backup is Warden's own data folder: its database (accounts, players, audit log,
// history), its settings and the records its features keep (player actions,
// events...). Without it a restored server comes back with an empty Warden. It is small and made
// with every nightly data backup, and goes to the same second places.
//
// Left out: the backups themselves, logs, the desktop window's browser profile (large and
// rebuilt on its own), and the SFTP private key (a secret: make a new one with warden sftp-setup
// after a restore). Each SQLite database is copied with VACUUM INTO, a consistent snapshot taken
// while Warden keeps running.

// stateSkip says whether a path in the data folder (slash-separated, relative) stays out.
func stateSkip(rel string, isDir bool) bool {
	base := filepath.Base(rel)
	if isDir {
		return base == "backups" || base == "desktop" || strings.HasPrefix(base, ".state-")
	}
	switch {
	case base == "sftp_ed25519",
		strings.HasSuffix(base, ".log"),
		strings.HasSuffix(base, ".tmp"),
		strings.HasSuffix(base, ".part"),
		strings.HasSuffix(base, ".db-wal"),
		strings.HasSuffix(base, ".db-shm"),
		strings.HasSuffix(base, ".db-journal"):
		return true
	}
	return false
}

// stage copies what the state backup holds into a fresh folder next to the backups.
func (b *Backups) stage() (string, error) {
	if err := os.MkdirAll(b.LocalDir(), 0o750); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(b.LocalDir(), ".state-")
	if err != nil {
		return "", err
	}
	local, _ := filepath.Abs(b.LocalDir())
	err = filepath.WalkDir(b.DataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(b.DataDir, path)
		if rel == "." {
			return nil
		}
		if abs, _ := filepath.Abs(path); d.IsDir() && abs == local {
			return filepath.SkipDir // backups kept inside the data folder
		}
		if stateSkip(filepath.ToSlash(rel), d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		dst := filepath.Join(stage, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o750)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if strings.HasSuffix(path, ".db") {
			return snapshotDB(path, dst)
		}
		return copyFile(path, dst)
	})
	if err != nil {
		os.RemoveAll(stage)
		return "", err
	}
	return stage, nil
}

// snapshotDB writes a consistent copy of a SQLite database (it may be in use).
func snapshotDB(src, dst string) error {
	db, err := sql.Open("sqlite", src+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`VACUUM INTO ?`, dst); err != nil {
		return fmt.Errorf("couldn't copy %s: %w", filepath.Base(src), err)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// makeState makes the state backup for time t.
func (b *Backups) makeState(t time.Time) (*backup.Archive, error) {
	stage, err := b.stage()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	empty := true
	filepath.WalkDir(stage, func(_ string, d fs.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			empty = false
			return filepath.SkipAll
		}
		return nil
	})
	if empty {
		return nil, nil // a brand-new Warden with nothing of its own yet
	}
	return backup.Make(b.LocalDir(), backup.FileName(b.Cfg.Backups.Tag, backup.State, t), stage, []string{"."}, nil)
}
