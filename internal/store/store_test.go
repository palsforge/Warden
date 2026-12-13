package store

import "testing"

func TestPlaytimeCountsOnlyNearbySightings(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.SawPlayer("steam_1", "B14D255A000000000000000000000000", "Moss", "Steam", 5, 1000, 180)
	s.SawPlayer("steam_1", "B14D255A000000000000000000000000", "Moss", "Steam", 6, 1060, 180) // +60 s
	s.SawPlayer("steam_1", "B14D255A000000000000000000000000", "Moss", "Steam", 6, 9000, 180) // a new session: no time added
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
	if NormUID("b14d255a-00000000-00000000-00000000") != "B14D255A000000000000000000000000" || NormUID("x") != "" {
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
	s.SawPlayer("ps5_1", "4472D842000000000000000000000000", "Ahyokah", "PS5", 15, 1000, 180)
	s.SawPlayer("steam_2", "B14D255A000000000000000000000000", "Moss", "Steam", 5, 1000, 180)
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
	s.SawPlayer("ps5_1", "", "Newchar", "PS5", 1, 5000, 180) // joins again: shows up as new
	if r, _ := s.Roster(); len(r) != 2 || r[0].Name != "Newchar" || r[0].Seconds != 0 {
		t.Fatalf("after rejoin: %+v", r)
	}
}
