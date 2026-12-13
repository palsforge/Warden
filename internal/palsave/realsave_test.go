package palsave

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestRealWorldCopy runs the wipe against a COPY of a real world folder (the one holding
// Level.sav and Players/), never committed: PALSAVE_REAL_WORLD=/tmp/copy/<world id> go test.
// It changes nothing on disk.
func TestRealWorldCopy(t *testing.T) {
	dir := os.Getenv("PALSAVE_REAL_WORLD")
	if dir == "" {
		t.Skip("set PALSAVE_REAL_WORLD to a copied world folder to run")
	}
	level, err := os.ReadFile(filepath.Join(dir, "Level.sav"))
	if err != nil {
		t.Fatal(err)
	}
	gvas, c, err := Unpack(level)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Level.sav: %s, %d bytes packed, %d unpacked", c.Magic, len(level), len(gvas))
	w, err := OpenWorld(gvas)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(w.Bytes(), gvas) {
		t.Fatal("round trip without changes is not byte-identical")
	}
	if g2, _, err := Unpack(Pack(gvas)); err != nil || !bytes.Equal(g2, gvas) {
		t.Fatalf("pack/unpack round trip failed: %v", err)
	}
	players, _ := filepath.Glob(filepath.Join(dir, "Players", "*.sav"))
	for i, pf := range players {
		if len(filepath.Base(pf)) != 36 {
			continue
		}
		b, _ := os.ReadFile(pf)
		refs, err := ReadPlayerFile(b)
		if err != nil {
			t.Fatalf("player %d: %v", i, err)
		}
		w, _ := OpenWorld(gvas)
		before, err := w.Count(refs)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(w.Bytes(), gvas) {
			t.Fatal("opening every part a wipe reads changed bytes")
		}
		rep, err := w.Wipe(refs)
		if err != nil {
			t.Fatalf("player %d: wipe: %v", i, err)
		}
		packed := Pack(w.Bytes())
		if err := VerifyWipe(packed, refs, before, rep); err != nil {
			t.Fatalf("player %d: %v", i, err)
		}
		t.Logf("player %d: character removed %v, pals %d, item containers %d, pal containers %d, slots %d, guild removed %v, left guild %v, admin moved %v, guild chest %v, builds %d (%d storage, %d work), residual %v; players %d -> %d, guilds %d; Level.sav %d -> %d bytes on disk (stored blocks until the game saves)",
			i, rep.CharacterRemoved, rep.PalsRemoved, rep.ItemContainersRemoved, rep.PalContainersRemoved, rep.SlotsCleared,
			rep.GuildRemoved, rep.LeftGuild, rep.NewAdmin != "", rep.GuildChestRemoved, rep.BuildsRemoved, rep.BuildContainersRemoved, rep.BuildWorkRemoved, rep.Residual, before.Players, before.Players-1, before.Guilds, len(level), len(packed))
	}
}
