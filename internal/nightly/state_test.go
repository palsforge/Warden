package nightly

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/palsforge/warden/internal/backup"
	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/store"
)

func TestStateBackup(t *testing.T) {
	server, data := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(server, "Pal", "Saved", "SaveGames", "0", "W"), 0o755)
	os.WriteFile(filepath.Join(server, "Pal", "Saved", "SaveGames", "0", "W", "Level.sav"), []byte("world"), 0o644)
	// Warden's data folder as it is while running: a live database (WAL), settings, records,
	// logs, a browser profile, the SFTP key and its own backups.
	st, err := store.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer st.DB.Close()
	st.Audit("owner", "test action", "x", "y", true)
	for name, body := range map[string]string{
		"warden.json": "{}", "records.json": "{}", "servers/lab/warden.json": "{}",
		"warden.log": "log", "sftp_ed25519": "PRIVATE", "desktop/S-1/Cache/f": "cache", "x.tmp": "tmp",
	} {
		p := filepath.Join(data, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o600)
	}
	b := &Backups{Cfg: config.Warden{ServerDir: server, Backups: config.Backups{Tag: "test", Image: "off"}}, DataDir: data,
		Now: func() time.Time { return time.Date(2026, 12, 17, 4, 0, 0, 0, time.Local) }}
	names, err := b.MakeAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || !strings.Contains(names[1], "-state-") {
		t.Fatalf("names %v", names)
	}
	z, err := zip.OpenReader(filepath.Join(b.LocalDir(), names[1]))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var got []string
	for _, f := range z.File {
		got = append(got, f.Name)
	}
	sort.Strings(got)
	want := []string{"records.json", "servers/lab/warden.json", "warden.db", "warden.json"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("archive holds %v, want %v", got, want)
	}
	// The database copy is complete and readable on its own.
	tmp := t.TempDir()
	for _, f := range z.File {
		if f.Name == "warden.db" {
			r, _ := f.Open()
			out, _ := os.Create(filepath.Join(tmp, "warden.db"))
			buf := make([]byte, f.UncompressedSize64)
			n, _ := ioReadFull(r, buf)
			out.Write(buf[:n])
			out.Close()
			r.Close()
		}
	}
	st2, err := store.Open(tmp)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.DB.Close()
	log, _ := st2.RecentAudit(5)
	if len(log) == 0 || log[0].Action != "test action" {
		t.Fatalf("audit in the copy: %+v", log)
	}
	// It is listed as its own kind, and no staging folder is left behind.
	list, _ := backup.ListTag(b.LocalDir(), "test")
	kinds := map[string]bool{}
	for _, a := range list {
		kinds[a.Kind] = true
	}
	if !kinds[backup.Data] || !kinds[backup.State] {
		t.Fatalf("kinds %v", kinds)
	}
	ents, _ := os.ReadDir(b.LocalDir())
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".state-") {
			t.Fatal("staging folder left behind")
		}
	}
	// The quick backups before a player action leave it out.
	b.NoState = true
	b.Now = func() time.Time { return time.Date(2026, 12, 17, 5, 0, 0, 0, time.Local) }
	if names, err := b.MakeAll(context.Background()); err != nil || len(names) != 1 {
		t.Fatalf("NoState: %v %v", names, err)
	}
}

func ioReadFull(r interface{ Read([]byte) (int, error) }, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		m, err := r.Read(b[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}
