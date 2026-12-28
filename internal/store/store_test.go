package store

import "testing"

func TestPlaytimeCountsOnlyNearbySightings(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.SawPlayer("steam_1", "2B3C4D5E000000000000000000000000", "Moss", "Steam", 5, 1000, 180, "")
	s.SawPlayer("steam_1", "2B3C4D5E000000000000000000000000", "Moss", "Steam", 6, 1060, 180, "") // +60 s
	s.SawPlayer("steam_1", "2B3C4D5E000000000000000000000000", "Moss", "Steam", 6, 9000, 180, "") // a new session: no time added
	r, _ := s.Roster()
	if len(r) != 1 || r[0].Seconds != 60 || r[0].Level != 6 || r[0].FirstSeen != 1000 || r[0].LastSeen != 9000 {
		t.Fatalf("roster: %+v", r)
	}
}

func TestAllowList(t *testing.T) {
	s, _ := Open(t.TempDir())
	s.Allow("steam_1", "owner", true)
	if !s.Allowed("steam_1") || s.Allowed("steam_2") {
		t.Fatal("allowed")
	}
	s.Allow("steam_1", "owner", false)
	if s.Allowed("steam_1") {
		t.Fatal("removed")
	}
}

func TestGamePlayersComeFromTheGame(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if NormUID("2b3c4d5e-00000000-00000000-00000000") != "2B3C4D5E000000000000000000000000" || NormUID("x") != "" {
		t.Fatal("NormUID")
	}
	s.SyncGamePlayers("W1", []GamePlayer{{UID: "AAAAAAAA000000000000000000000000", Name: "Apo", FirstJoined: 500}, {UID: "BBBBBBBB000000000000000000000000", FirstJoined: 900}})
	// A restore re-creates files later: the first-join time must not move later; a name stays once known.
	s.SyncGamePlayers("W1", []GamePlayer{{UID: "AAAAAAAA000000000000000000000000", FirstJoined: 800}})
	gs, _ := s.GamePlayers("W1")
	if len(gs) != 1 || gs[0].FirstJoined != 500 || gs[0].Name != "Apo" {
		t.Fatalf("after resync: %+v (a player whose save is gone drops out; first join and name kept)", gs)
	}
	if other, _ := s.GamePlayers("W2"); len(other) != 0 {
		t.Fatal("worlds are separate")
	}
}

func TestForgetPlayer(t *testing.T) {
	s, _ := Open(t.TempDir())
	s.SawPlayer("ps5_1", "A1B2C3D4000000000000000000000000", "Rowan", "PS5", 15, 1000, 180, "")
	s.SawPlayer("steam_2", "2B3C4D5E000000000000000000000000", "Moss", "Steam", 5, 1000, 180, "")
	s.SetBanned("steam_2", true)
	if err := s.ForgetPlayer("steam_2"); err == nil {
		t.Fatal("forgot a banned player (the ban would vanish from view)")
	}
	if err := s.ForgetPlayer("ps5_1"); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetPlayer("ps5_1"); err == nil {
		t.Fatal("forgot twice")
	}
	r, _ := s.Roster()
	if len(r) != 1 || r[0].UserID != "steam_2" {
		t.Fatalf("roster: %+v", r)
	}
	s.SawPlayer("ps5_1", "", "Newchar", "PS5", 1, 5000, 180, "") // joins again: shows up as new
	if r, _ := s.Roster(); len(r) != 2 || r[0].Name != "Newchar" || r[0].Seconds != 0 {
		t.Fatalf("after rejoin: %+v", r)
	}
}

// A player's time is counted per world: a new world starts at zero while the all-time figure keeps growing.
func TestHistoryIsPerWorld(t *testing.T) {
	s := testStore(t)
	s.SawPlayer("ps5_1", "A1B2C3D4000000000000000000000000", "Old", "PS5", 40, 1000, 180, "WORLD_A")
	s.SawPlayer("ps5_1", "A1B2C3D4000000000000000000000000", "Old", "PS5", 40, 1100, 180, "WORLD_A") // +100 s in A
	s.SawPlayer("ps5_1", "A1B2C3D4000000000000000000000000", "New", "PS5", 1, 90000, 180, "WORLD_B") // a new world
	s.SawPlayer("ps5_1", "A1B2C3D4000000000000000000000000", "New", "PS5", 2, 90060, 180, "WORLD_B") // +60 s in B
	a, b := s.WorldStats("WORLD_A")["ps5_1"], s.WorldStats("WORLD_B")["ps5_1"]
	if a.Seconds != 100 || a.FirstSeen != 1000 || a.LastSeen != 1100 {
		t.Fatalf("world A: %+v", a)
	}
	if b.Seconds != 60 || b.FirstSeen != 90000 || b.LastSeen != 90060 {
		t.Fatalf("world B: %+v", b)
	}
	ro, _ := s.Roster()
	if len(ro) != 1 || ro[0].Seconds != 160 || ro[0].FirstSeen != 1000 {
		t.Fatalf("all-time: %+v", ro)
	}
}

// History from before per-world counting: a player first seen after the world began played all their time
// in it; one known from an earlier world gets at most the time since the game made their save here.
func TestBackfillWorld(t *testing.T) {
	s := testStore(t)
	// old-timer: 26 hours over earlier worlds, then a few minutes in the new one
	s.SawPlayer("ps5_1", "A1B2C3D4000000000000000000000000", "Vet", "PS5", 5, 1000, 180, "")
	s.DB.Exec(`UPDATE players SET seconds=93600,last_seen=500240 WHERE user_id='ps5_1'`)
	// newcomer: first seen after the world began
	s.SawPlayer("ps5_2", "1A2B3C4D000000000000000000000000", "Fresh", "PS5", 1, 400100, 180, "")
	s.DB.Exec(`UPDATE players SET seconds=9000,last_seen=420000 WHERE user_id='ps5_2'`)
	// someone whose character is not in this world
	s.SawPlayer("xbox_3", "AAAAAAAA000000000000000000000000", "Gone", "Xbox", 31, 2000, 180, "")
	s.SyncGamePlayers("W", []GamePlayer{{UID: "A1B2C3D4000000000000000000000000", FirstJoined: 500000}, {UID: "1A2B3C4D000000000000000000000000", FirstJoined: 400000}})
	s.BackfillWorld("W")
	ws := s.WorldStats("W")
	if v := ws["ps5_1"]; v.Seconds != 240 || v.FirstSeen != 500000 || v.LastSeen != 500240 {
		t.Fatalf("old-timer: %+v", v)
	}
	if f := ws["ps5_2"]; f.Seconds != 9000 || f.FirstSeen != 400100 {
		t.Fatalf("newcomer: %+v", f)
	}
	if _, ok := ws["xbox_3"]; ok || len(ws) != 2 {
		t.Fatalf("only players with a character here get a row: %+v", ws)
	}
	s.SawPlayer("ps5_2", "1A2B3C4D000000000000000000000000", "Fresh", "PS5", 2, 420060, 180, "W") // live counting carries on
	s.DB.Exec(`UPDATE players SET seconds=1 WHERE user_id='ps5_1'`)
	s.BackfillWorld("W") // runs once per world: no second pass
	ws = s.WorldStats("W")
	if ws["ps5_2"].Seconds != 9060 || ws["ps5_1"].Seconds != 240 {
		t.Fatalf("after: %+v", ws)
	}
}

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A player who turns up in a new world gets that world's own first-join date, not the old world's.
func TestFirstJoinedDoesNotCarryAcrossWorlds(t *testing.T) {
	s := testStore(t)
	s.SyncGamePlayers("OLD", []GamePlayer{{UID: "A1B2C3D4000000000000000000000000", FirstJoined: 1000}})
	s.SyncGamePlayers("NEW", []GamePlayer{{UID: "A1B2C3D4000000000000000000000000", FirstJoined: 500000}})
	g, _ := s.GamePlayers("NEW")
	if len(g) != 1 || g[0].FirstJoined != 500000 {
		t.Fatalf("new world: %+v", g)
	}
	s.SyncGamePlayers("NEW", []GamePlayer{{UID: "A1B2C3D4000000000000000000000000", FirstJoined: 600000}}) // a restore: later file date
	if g, _ = s.GamePlayers("NEW"); g[0].FirstJoined != 500000 {
		t.Fatalf("same world keeps the earlier date: %+v", g)
	}
}
