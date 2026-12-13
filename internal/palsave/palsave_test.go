package palsave_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/palsforge/warden/internal/palsave"
	pt "github.com/palsforge/warden/internal/palsave/palsavetest"
)

func refsOf(t *testing.T, p pt.Player) palsave.PlayerRefs {
	t.Helper()
	r, err := palsave.ReadPlayerFile(palsave.Pack(p.PlayerFile()))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestGuid(t *testing.T) {
	g, err := palsave.ParseGuid("1A2B3C4D000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	if g[0] != 0x4D || g[3] != 0x1A || g.String() != "1A2B3C4D000000000000000000000000" {
		t.Fatalf("%x %s", g, g)
	}
	if _, err := palsave.ParseGuid("xyz"); err == nil {
		t.Fatal("accepted a bad ID")
	}
}

func TestRoundTripUnchanged(t *testing.T) {
	w, players := pt.Sample()
	lvl := w.Level()
	d, err := palsave.Parse(lvl)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(d.Bytes(), lvl) {
		t.Fatal("parse/write without changes isn't byte-identical")
	}
	// Opening every part a wipe reads must not change a byte either.
	ow, err := palsave.OpenWorld(lvl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ow.Count(refsOf(t, players[0])); err != nil {
		t.Fatal(err)
	}
	if ow.PlayerName(players[1].UID) != "Bob" {
		t.Fatal("name not read")
	}
	if !bytes.Equal(ow.Bytes(), lvl) {
		t.Fatal("opened world isn't byte-identical")
	}
	// The container: pack, unpack.
	g, c, err := palsave.Unpack(palsave.Pack(lvl))
	if err != nil || c.Magic != "PlM" || !bytes.Equal(g, lvl) {
		t.Fatalf("pack/unpack: %v %v", err, c)
	}
}

func TestPlZ(t *testing.T) {
	// Older saves: zlib inside "PlZ".
	lvl := pt.World{}.Level()
	var z bytes.Buffer
	zw := zlibWriter(&z)
	zw.Write(lvl)
	zw.Close()
	f := append(le32(len(lvl)), le32(z.Len())...)
	f = append(append(f, 'P', 'l', 'Z', 0x31), z.Bytes()...)
	g, _, err := palsave.Unpack(f)
	if err != nil || !bytes.Equal(g, lvl) {
		t.Fatalf("PlZ: %v", err)
	}
	if _, _, err := palsave.Unpack(append(f[:8:8], 'X', 'Y', 'Z', 1)); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestReadPlayerFile(t *testing.T) {
	_, players := pt.Sample()
	r := refsOf(t, players[0])
	if r.UID != players[0].UID || r.Instance != players[0].Instance || len(r.ItemContainers) != 6 || len(r.PalContainers) != 2 {
		t.Fatalf("%+v", r)
	}
}

func wipe(t *testing.T, w pt.World, p pt.Player) (*palsave.WipeReport, *palsave.World, *palsave.Census) {
	t.Helper()
	ow, err := palsave.OpenWorld(w.Level())
	if err != nil {
		t.Fatal(err)
	}
	refs := refsOf(t, p)
	before, err := ow.Count(refs)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ow.Wipe(refs)
	if err != nil {
		t.Fatal(err)
	}
	if err := palsave.VerifyWipe(palsave.Pack(ow.Bytes()), refs, before, rep); err != nil {
		t.Fatal(err)
	}
	after, _ := palsave.OpenWorld(ow.Bytes())
	return rep, after, before
}

func TestWipeLoneGuild(t *testing.T) {
	w, players := pt.Sample()
	rep, after, before := wipe(t, w, players[0]) // Alice: alone in her guild, no bases
	if !rep.CharacterRemoved || rep.PalsRemoved != 3 || rep.ItemContainersRemoved != 6 || rep.PalContainersRemoved != 2 ||
		!rep.GuildRemoved || !rep.GuildChestRemoved || rep.LeftGuild || rep.PlayerName != "Alice" {
		t.Fatalf("%+v", rep)
	}
	if rep.Residual != nil {
		t.Fatalf("mentions left: %v", rep.Residual)
	}
	c, _ := after.Count(refsOf(t, players[0]))
	if c.Players != 2 || c.Guilds != before.Guilds-1 || c.Pals[players[1].UID] != 2 || c.Pals[players[2].UID] != 1 {
		t.Fatalf("%+v", c)
	}
	// Bob and Cara's guild is untouched.
	id, _, members, _, err := after.GuildOf(players[2].UID)
	if err != nil || id != w.Guilds[1].ID || members != 2 {
		t.Fatalf("guild: %v %v %d", err, id, members)
	}
	if after.PlayerName(players[0].UID) != "" {
		t.Fatal("Alice is still there")
	}
}

func TestWipeSharedGuildLeader(t *testing.T) {
	w, players := pt.Sample()
	rep, after, _ := wipe(t, w, players[1]) // Bob leads a guild Cara is in
	if !rep.LeftGuild || rep.GuildRemoved || rep.NewAdmin != players[2].UID.String() || rep.PalsRemoved != 2 || rep.SlotsCleared != 1 {
		t.Fatalf("%+v", rep)
	}
	id, _, members, _, err := after.GuildOf(players[2].UID)
	if err != nil || id != w.Guilds[1].ID || members != 1 {
		t.Fatalf("guild after: %v %d", err, members)
	}
	if after.PlayerName(players[1].UID) != "" || after.PlayerName(players[2].UID) != "Cara" {
		t.Fatal("wrong player removed")
	}
}

func TestWipeMemberTakesBoxedPal(t *testing.T) {
	w, players := pt.Sample()
	rep, _, _ := wipe(t, w, players[2]) // Cara: her box holds one of Bob's Pals; it goes with the box
	if rep.PalsRemoved != 2 || !rep.LeftGuild || rep.NewAdmin != "" {
		t.Fatalf("%+v", rep)
	}
}

func TestWipeOldGuildLayout(t *testing.T) {
	w, players := pt.Sample()
	for i := range w.Guilds {
		w.Guilds[i].OldTail = true
	}
	rep, _, _ := wipe(t, w, players[1])
	if !rep.LeftGuild || rep.NewAdmin == "" {
		t.Fatalf("%+v", rep)
	}
}

func TestWipeUTF16Name(t *testing.T) {
	w, players := pt.Sample()
	w.Players[0].Name, w.Players[0].UTF16 = "Ålice", true
	rep, _, _ := wipe(t, w, players[0])
	if rep.PlayerName != "Ålice" {
		t.Fatalf("%q", rep.PlayerName)
	}
}

func TestWipeRefusesGuildWithBases(t *testing.T) {
	w, players := pt.Sample()
	w.Guilds[0].Bases = []palsave.Guid{pt.G(950, false)}
	ow, _ := palsave.OpenWorld(w.Level())
	_, err := ow.Wipe(refsOf(t, players[0]))
	var gb *palsave.GuildBasesError
	if !errors.As(err, &gb) || len(gb.Bases) != 1 || gb.Name != "Lone" {
		t.Fatalf("%v", err)
	}
	// A guild with others in it keeps its bases: Bob's wipe goes ahead.
	w.Guilds[1].Bases = []palsave.Guid{pt.G(951, false)}
	wipe(t, w, players[1])
}

func TestWipeRefusesUnknownGuildLayout(t *testing.T) {
	w, players := pt.Sample()
	w.Guilds[0].Extra = []byte{1, 2, 3} // neither known layout ends where the blob does
	ow, err := palsave.OpenWorld(w.Level())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ow.Wipe(refsOf(t, players[0])); err == nil {
		t.Fatal("wiped through a guild it couldn't read")
	}
	// A guild the player isn't in may be unreadable: Bob's wipe goes ahead.
	wipe(t, w, players[1])
}

func TestWipeUnknownPlayer(t *testing.T) {
	w, _ := pt.Sample()
	ow, _ := palsave.OpenWorld(w.Level())
	if _, err := ow.Wipe(palsave.PlayerRefs{UID: pt.G(99, true)}); err == nil {
		t.Fatal("wiped a player who isn't there")
	}
}

func TestVerifyCatchesDamage(t *testing.T) {
	w, players := pt.Sample()
	ow, _ := palsave.OpenWorld(w.Level())
	refs := refsOf(t, players[0])
	before, _ := ow.Count(refs)
	rep, err := ow.Wipe(refs)
	if err != nil {
		t.Fatal(err)
	}
	// Pretend the wipe had also lost one of Cara's Pals: verification must say no.
	other, _ := palsave.OpenWorld(pt.World{Players: w.Players[1:], Guilds: w.Guilds[1:]}.Level())
	if err := palsave.VerifyWipe(palsave.Pack(other.Bytes()), refs, before, rep); err == nil {
		t.Fatal("verification passed a damaged world")
	}
	if err := palsave.VerifyWipe([]byte("junk"), refs, before, rep); err == nil {
		t.Fatal("verification passed junk")
	}
}

func TestWipeRemovesLooseBuilds(t *testing.T) {
	w, players := pt.Sample()
	alice, bob := players[0], players[1]
	w.MapObjects = []pt.MapObject{
		{Kind: "ItemChest", Instance: pt.G(901, false), Concrete: pt.G(902, false), Builder: alice.UID, Container: pt.G(803, false), Work: pt.G(904, false)},
		{Kind: "Wooden_foundation", Instance: pt.G(905, false), Concrete: pt.G(906, false), Builder: alice.UID},
		// Built by Alice inside a base: the base's guild keeps it.
		{Kind: "PlayerBed_02", Instance: pt.G(907, false), Concrete: pt.G(908, false), Base: pt.G(950, false), Builder: alice.UID},
		{Kind: "Wooden_foundation", Instance: pt.G(909, false), Concrete: pt.G(910, false), Builder: bob.UID},
	}
	rep, after, before := wipe(t, w, alice)
	if rep.BuildsRemoved != 2 || rep.BuildContainersRemoved != 1 || rep.BuildWorkRemoved != 1 ||
		rep.BuildKinds["ItemChest"] != 1 || rep.BuildKinds["Wooden_foundation"] != 1 {
		t.Fatalf("%+v", rep)
	}
	if before.MapObjects != 4 || before.LooseBuilds != 2 || before.Work != 2 {
		t.Fatalf("before: %+v", before)
	}
	c, _ := after.Count(refsOf(t, alice))
	if c.MapObjects != 2 || c.LooseBuilds != 0 || c.Work != 1 || c.ItemConts != before.ItemConts-rep.ItemContainersRemoved-2 {
		t.Fatalf("after: %+v", c)
	}
	if rep.Residual["MapObjectSaveData"] != 1 { // the bed in the base
		t.Fatalf("residual: %v", rep.Residual)
	}
	// Bob's own wipe takes his foundation and leaves Alice's builds alone.
	rep, _, _ = wipe(t, w, bob)
	if rep.BuildsRemoved != 1 || rep.BuildContainersRemoved != 0 || rep.BuildWorkRemoved != 0 {
		t.Fatalf("bob: %+v", rep)
	}
}

func TestWipeOnlyBuildsLeft(t *testing.T) {
	// A character already gone (an earlier wipe) whose loose builds stayed: those still go.
	w, players := pt.Sample()
	gone := pt.Player{UID: pt.G(9, true), Instance: pt.G(90, false), Party: pt.G(91, false), Box: pt.G(92, false)}
	w.MapObjects = []pt.MapObject{{Kind: "CampFire", Instance: pt.G(931, false), Concrete: pt.G(932, false), Builder: gone.UID}}
	rep, _, _ := wipe(t, w, gone)
	if rep.CharacterRemoved || rep.BuildsRemoved != 1 {
		t.Fatalf("%+v", rep)
	}
	_ = players
}
