// Package store keeps Warden's own data in one SQLite file: admins, the audit log, the history
// of server metrics and every player ever seen.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure Go: warden stays one file, no C compiler
)

// Store is the database.
type Store struct{ DB *sql.DB }

var schema = []string{
	`CREATE TABLE IF NOT EXISTS users (
		name TEXT PRIMARY KEY, hash TEXT NOT NULL, role TEXT NOT NULL,
		created INTEGER NOT NULL, last_login INTEGER)`,
	`CREATE TABLE IF NOT EXISTS audit (
		id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, who TEXT NOT NULL,
		action TEXT NOT NULL, target TEXT, detail TEXT, ok INTEGER NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS samples (
		ts INTEGER PRIMARY KEY, online INTEGER NOT NULL, players INTEGER, fps REAL, frametime REAL)`,
	`ALTER TABLE users ADD COLUMN totp TEXT`,
	`ALTER TABLE samples ADD COLUMN cpu REAL`,
	`CREATE TABLE IF NOT EXISTS api_keys (name TEXT PRIMARY KEY, hash TEXT UNIQUE NOT NULL, role TEXT NOT NULL, created INTEGER, last_used INTEGER, by TEXT)`,
	`CREATE TABLE IF NOT EXISTS allowed (user_id TEXT PRIMARY KEY, added INTEGER, by TEXT)`,
	`ALTER TABLE samples ADD COLUMN mem REAL`,
	`ALTER TABLE samples ADD COLUMN netin REAL`,
	`ALTER TABLE samples ADD COLUMN netout REAL`,
	`ALTER TABLE users ADD COLUMN totp_pending TEXT`,
	`CREATE TABLE IF NOT EXISTS runs (id INTEGER PRIMARY KEY, kind TEXT, started INTEGER, ok INTEGER, report TEXT)`,
	`CREATE TABLE IF NOT EXISTS events (id INTEGER PRIMARY KEY, ts INTEGER, kind TEXT, text TEXT)`,
	`CREATE TABLE IF NOT EXISTS players (
		user_id TEXT PRIMARY KEY, name TEXT NOT NULL, platform TEXT, level INTEGER,
		first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, seconds INTEGER NOT NULL DEFAULT 0,
		banned INTEGER NOT NULL DEFAULT 0, note TEXT)`,
	`ALTER TABLE players ADD COLUMN player_uid TEXT`,
	`CREATE TABLE IF NOT EXISTS game_players (player_uid TEXT PRIMARY KEY, world TEXT NOT NULL, name TEXT, guild TEXT, first_joined INTEGER, checked INTEGER)`,
	`ALTER TABLE players ADD COLUMN last_x INTEGER`,
	// A player's history in ONE world (the players table holds the all-time figures). A new world starts at zero.
	`CREATE TABLE IF NOT EXISTS player_worlds (user_id TEXT NOT NULL, world TEXT NOT NULL, first_seen INTEGER NOT NULL,
		last_seen INTEGER NOT NULL, seconds INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id, world))`,
	`CREATE TABLE IF NOT EXISTS world_backfill (world TEXT PRIMARY KEY, ts INTEGER)`,
	// First-join times used to carry over from an earlier world (same player ID, new character). Until the first
	// per-world backfill has run, forget them: the next look at the save files sets this world's own.
	`UPDATE game_players SET first_joined=0 WHERE NOT EXISTS (SELECT 1 FROM world_backfill)`,
	`ALTER TABLE players ADD COLUMN last_y INTEGER`,
	`CREATE INDEX IF NOT EXISTS audit_ts ON audit(ts)`,
}

// DefaultDir is where Warden keeps its data when -data is not given.
func DefaultDir() string {
	if pd := os.Getenv("ProgramData"); pd != "" {
		return filepath.Join(pd, "Warden")
	}
	return "/var/lib/warden"
}

// Open opens (and creates) the database in dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "warden.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: one writer; keeps it simple and safe
	for _, q := range schema {
		if _, err := db.Exec(q); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return nil, fmt.Errorf("database setup: %w", err)
		}
	}
	return &Store{DB: db}, nil
}

// Audit records one admin action.
func (s *Store) Audit(who, action, target, detail string, ok bool) {
	s.DB.Exec(`INSERT INTO audit(ts,who,action,target,detail,ok) VALUES(?,?,?,?,?,?)`,
		time.Now().Unix(), who, action, target, detail, ok)
}

// AuditEntry is one line of the audit log.
type AuditEntry struct {
	TS     int64  `json:"ts"`
	Who    string `json:"who"`
	Action string `json:"action"`
	Target string `json:"target"`
	Detail string `json:"detail"`
	OK     bool   `json:"ok"`
}

// RecentAudit returns the newest n entries.
func (s *Store) RecentAudit(n int) ([]AuditEntry, error) {
	rows, err := s.DB.Query(`SELECT ts,who,action,COALESCE(target,''),COALESCE(detail,''),ok FROM audit ORDER BY id DESC LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		rows.Scan(&e.TS, &e.Who, &e.Action, &e.Target, &e.Detail, &e.OK)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Sample is one point of history.
type Sample struct {
	TS        int64   `json:"ts"`
	Online    bool    `json:"online"`
	Players   int     `json:"players"`
	FPS       float64 `json:"fps"`
	FrameTime float64 `json:"frametime"`
	CPU       float64 `json:"cpu"`    // the machine's CPU use, %
	Mem       float64 `json:"mem"`    // the machine's memory use, %
	NetIn     float64 `json:"netIn"`  // KB/s received
	NetOut    float64 `json:"netOut"` // KB/s sent
}

// AddSample stores one history point.
func (s *Store) AddSample(p Sample) {
	s.DB.Exec(`INSERT OR REPLACE INTO samples(ts,online,players,fps,frametime,cpu,mem,netin,netout) VALUES(?,?,?,?,?,?,?,?,?)`,
		p.TS, p.Online, p.Players, p.FPS, p.FrameTime, p.CPU, p.Mem, p.NetIn, p.NetOut)
}

// History returns samples since a time, and drops ones older than 30 days.
func (s *Store) History(since time.Time) ([]Sample, error) {
	s.DB.Exec(`DELETE FROM samples WHERE ts < ?`, time.Now().Add(-30*24*time.Hour).Unix())
	rows, err := s.DB.Query(`SELECT ts,online,COALESCE(players,0),COALESCE(fps,0),COALESCE(frametime,0),COALESCE(cpu,0),COALESCE(mem,0),COALESCE(netin,0),COALESCE(netout,0) FROM samples WHERE ts >= ? ORDER BY ts`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Sample{}
	for rows.Next() {
		var p Sample
		rows.Scan(&p.TS, &p.Online, &p.Players, &p.FPS, &p.FrameTime, &p.CPU, &p.Mem, &p.NetIn, &p.NetOut)
		out = append(out, p)
	}
	return out, rows.Err()
}

// SeenPlayer is one player in the roster.
type SeenPlayer struct {
	UserID    string `json:"userId"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Level     int    `json:"level"`
	FirstSeen int64  `json:"firstSeen"`
	LastSeen  int64  `json:"lastSeen"`
	Seconds   int64  `json:"seconds"`
	// AllFirstSeen/AllSeconds: the all-time figures, set when FirstSeen/LastSeen/Seconds were
	// replaced by the running world's own.
	AllFirstSeen int64  `json:"allFirstSeen,omitempty"`
	AllSeconds   int64  `json:"allSeconds,omitempty"`
	Banned       bool   `json:"banned"`
	Note         string `json:"note"`
	PlayerUID    string `json:"playerUid,omitempty"`
	Guild        string `json:"guild,omitempty"`
	InWorld      bool   `json:"inWorld,omitempty"` // the game has a save for them in the running world
	Unseen       bool   `json:"unseen,omitempty"`  // known only from the game: Warden never saw them online
	// NoCharacter: Warden linked them to a character, and the running world no longer has it
	// (wiped, or the world changed). Joining again makes them a new one.
	NoCharacter bool `json:"noCharacter,omitempty"`
}

// SawPlayer records that a player was online at ts, adding elapsed seconds since the last sighting
// when it is recent enough to count as the same session. world is the running world's name
// ("" when unknown): the same sighting is also counted in that world's own history.
func (s *Store) SawPlayer(userID, playerUID, name, platform string, level int, ts int64, gap int64, world string) {
	if uid := NormUID(playerUID); uid != "" {
		defer s.DB.Exec(`UPDATE players SET player_uid=? WHERE user_id=?`, uid, userID)
	}
	if world != "" {
		var wl int64
		if err := s.DB.QueryRow(`SELECT last_seen FROM player_worlds WHERE user_id=? AND world=?`, userID, world).Scan(&wl); err == sql.ErrNoRows {
			s.DB.Exec(`INSERT INTO player_worlds(user_id,world,first_seen,last_seen,seconds) VALUES(?,?,?,?,0)`, userID, world, ts, ts)
		} else if err == nil {
			add := int64(0)
			if d := ts - wl; d > 0 && d <= gap {
				add = d
			}
			s.DB.Exec(`UPDATE player_worlds SET last_seen=?,seconds=seconds+? WHERE user_id=? AND world=?`, ts, add, userID, world)
		}
	}
	var last int64
	err := s.DB.QueryRow(`SELECT last_seen FROM players WHERE user_id=?`, userID).Scan(&last)
	if err == sql.ErrNoRows {
		s.DB.Exec(`INSERT INTO players(user_id,name,platform,level,first_seen,last_seen,seconds) VALUES(?,?,?,?,?,?,0)`,
			userID, name, platform, level, ts, ts)
		return
	}
	add := int64(0)
	if d := ts - last; d > 0 && d <= gap {
		add = d
	}
	s.DB.Exec(`UPDATE players SET name=?,platform=?,level=?,last_seen=?,seconds=seconds+? WHERE user_id=?`,
		name, platform, level, ts, add, userID)
}

// WorldStat is one player's history in one world.
type WorldStat struct{ FirstSeen, LastSeen, Seconds int64 }

// WorldStats returns every player's history in a world, by user ID.
func (s *Store) WorldStats(world string) map[string]WorldStat {
	out := map[string]WorldStat{}
	rows, err := s.DB.Query(`SELECT user_id,first_seen,last_seen,seconds FROM player_worlds WHERE world=?`, world)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var w WorldStat
		rows.Scan(&id, &w.FirstSeen, &w.LastSeen, &w.Seconds)
		out[id] = w
	}
	return out
}

// BackfillWorld gives a world its history from before Warden kept one per world. It runs once
// per world, after the game's own player list for it is known, and only for players who have a
// character there. Someone first seen after the world began played all their time in it; someone
// known from an earlier world can't have played longer than since the game made their save.
func (s *Store) BackfillWorld(world string) {
	if world == "" {
		return
	}
	var n int
	if s.DB.QueryRow(`SELECT COUNT(*) FROM world_backfill WHERE world=?`, world).Scan(&n); n > 0 {
		return
	}
	var start int64
	s.DB.QueryRow(`SELECT COALESCE(MIN(first_joined),0) FROM game_players WHERE world=? AND first_joined>0`, world).Scan(&start)
	if start == 0 {
		return // the game's list isn't in yet: try again at the next sync
	}
	rows, err := s.DB.Query(`SELECT p.user_id,p.first_seen,p.last_seen,p.seconds,COALESCE(g.first_joined,0) FROM players p
		JOIN game_players g ON g.player_uid=p.player_uid AND g.world=?`, world)
	if err != nil {
		return
	}
	type row struct {
		id                        string
		first, last, secs, joined int64
	}
	var rs []row
	for rows.Next() {
		var r row
		rows.Scan(&r.id, &r.first, &r.last, &r.secs, &r.joined)
		rs = append(rs, r)
	}
	rows.Close()
	for _, r := range rs {
		first, secs := r.first, r.secs
		if r.first < start { // known from an earlier world
			first = r.joined
			if first == 0 {
				first = start
			}
			if span := r.last - first; span < 0 {
				continue // not seen since this world began
			} else if secs > span {
				secs = span
			}
		}
		s.DB.Exec(`INSERT OR IGNORE INTO player_worlds(user_id,world,first_seen,last_seen,seconds) VALUES(?,?,?,?,?)`, r.id, world, first, r.last, secs)
	}
	s.DB.Exec(`INSERT OR IGNORE INTO world_backfill(world,ts) VALUES(?,?)`, world, time.Now().Unix())
}

// NormUID writes a game player ID one way: 32 upper-case hex digits (the game, its REST API,
// PalDefender and the save files each format it differently).
func NormUID(s string) string {
	s = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
	if len(s) != 32 {
		return ""
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789ABCDEF", c) {
			return ""
		}
	}
	return s
}

// GamePlayer is a player the game itself knows in a world: from the world's player saves and,
// when connected, PalDefender (which reads the running game).
type GamePlayer struct {
	UID         string `json:"playerUid"`
	Name        string `json:"name"`
	Guild       string `json:"guild"`
	FirstJoined int64  `json:"firstJoined"` // when the game created their save (0 = unknown)
}

// SyncGamePlayers replaces the world's list with what the game says now. Within one world a
// first-join time only ever moves earlier (a restore re-creates files with new dates); a player
// who turns up in a different world starts with that world's own date.
func (s *Store) SyncGamePlayers(world string, ps []GamePlayer) {
	now := time.Now().UnixNano() // marks this sync; rows it didn't touch are gone from the world
	for _, p := range ps {
		s.DB.Exec(`INSERT INTO game_players(player_uid,world,name,guild,first_joined,checked) VALUES(?,?,?,?,?,?)
			ON CONFLICT(player_uid) DO UPDATE SET world=excluded.world,
			  name=CASE WHEN excluded.name<>'' THEN excluded.name ELSE game_players.name END,
			  guild=CASE WHEN excluded.name<>'' THEN excluded.guild ELSE game_players.guild END,
			  first_joined=CASE WHEN game_players.world=excluded.world AND game_players.first_joined>0 AND (excluded.first_joined=0 OR game_players.first_joined<excluded.first_joined) THEN game_players.first_joined ELSE excluded.first_joined END,
			  checked=excluded.checked`, p.UID, world, p.Name, p.Guild, p.FirstJoined, now)
	}
	s.DB.Exec(`DELETE FROM game_players WHERE world=? AND checked<>?`, world, now)
}

// GamePlayers lists the players the game knows in a world.
func (s *Store) GamePlayers(world string) ([]GamePlayer, error) {
	rows, err := s.DB.Query(`SELECT player_uid,COALESCE(name,''),COALESCE(guild,''),COALESCE(first_joined,0) FROM game_players WHERE world=?`, world)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GamePlayer{}
	for rows.Next() {
		var p GamePlayer
		rows.Scan(&p.UID, &p.Name, &p.Guild, &p.FirstJoined)
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetBanned marks a player banned or not in the roster.
func (s *Store) SetBanned(userID string, banned bool) {
	s.DB.Exec(`UPDATE players SET banned=? WHERE user_id=?`, banned, userID)
}

// Roster returns everyone seen, most recent first.
func (s *Store) Roster() ([]SeenPlayer, error) {
	rows, err := s.DB.Query(`SELECT user_id,name,COALESCE(platform,''),COALESCE(level,0),first_seen,last_seen,seconds,banned,COALESCE(note,''),COALESCE(player_uid,'') FROM players ORDER BY last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeenPlayer{}
	for rows.Next() {
		var p SeenPlayer
		rows.Scan(&p.UserID, &p.Name, &p.Platform, &p.Level, &p.FirstSeen, &p.LastSeen, &p.Seconds, &p.Banned, &p.Note, &p.PlayerUID)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Run is one nightly routine (or a manual run), with its JSON report.
type Run struct {
	ID      int64           `json:"id"`
	Kind    string          `json:"kind"`
	Started int64           `json:"started"`
	OK      bool            `json:"ok"`
	Report  json.RawMessage `json:"report"`
}

// AddRun stores a routine report.
func (s *Store) AddRun(kind string, started time.Time, ok bool, report any) {
	b, _ := json.Marshal(report)
	s.DB.Exec(`INSERT INTO runs(kind, started, ok, report) VALUES(?,?,?,?)`, kind, started.Unix(), ok, string(b))
	s.DB.Exec(`DELETE FROM runs WHERE id NOT IN (SELECT id FROM runs ORDER BY id DESC LIMIT 200)`)
}

// Runs returns the newest n runs.
func (s *Store) Runs(n int) ([]Run, error) {
	rows, err := s.DB.Query(`SELECT id, kind, started, ok, report FROM runs ORDER BY id DESC LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		var rep string
		if err := rows.Scan(&r.ID, &r.Kind, &r.Started, &r.OK, &rep); err == nil {
			r.Report = json.RawMessage(rep)
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// Event is a server event: a crash, a restart, an update.
type Event struct {
	TS   int64  `json:"ts"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// AddEvent records a server event (keeps the newest 1000).
func (s *Store) AddEvent(ts time.Time, kind, text string) {
	s.DB.Exec(`INSERT INTO events(ts, kind, text) VALUES(?,?,?)`, ts.Unix(), kind, text)
	s.DB.Exec(`DELETE FROM events WHERE id NOT IN (SELECT id FROM events ORDER BY id DESC LIMIT 1000)`)
}

// Events returns the newest n events.
func (s *Store) Events(n int) ([]Event, error) {
	rows, err := s.DB.Query(`SELECT ts, kind, text FROM events ORDER BY id DESC LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.TS, &e.Kind, &e.Text); err == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

// SetNote stores an admin's note about a player.
// ForgetPlayer removes a player from the roster (Warden's own history: time played, notes). A
// banned player is kept so the ban stays visible; unban first.
func (s *Store) ForgetPlayer(userID string) error {
	var banned bool
	if err := s.DB.QueryRow(`SELECT banned FROM players WHERE user_id=?`, userID).Scan(&banned); err != nil {
		return fmt.Errorf("no player %s in the roster", userID)
	}
	if banned {
		return errors.New("they're banned: unban them first, or keep the record so the ban stays visible")
	}
	s.DB.Exec(`DELETE FROM player_worlds WHERE user_id=?`, userID)
	_, err := s.DB.Exec(`DELETE FROM players WHERE user_id=?`, userID)
	return err
}

func (s *Store) SetNote(userID, note string) error {
	res, err := s.DB.Exec(`UPDATE players SET note=? WHERE user_id=?`, note, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no player %s in the roster yet", userID)
	}
	return nil
}

// Allow puts a player on the allow-list (or takes them off).
func (s *Store) Allow(userID, by string, on bool) error {
	if on {
		_, err := s.DB.Exec(`INSERT OR REPLACE INTO allowed(user_id, added, by) VALUES(?,?,?)`, userID, time.Now().Unix(), by)
		return err
	}
	_, err := s.DB.Exec(`DELETE FROM allowed WHERE user_id=?`, userID)
	return err
}

// Allowed says whether a player is on the allow-list. If the list can't be read, it says yes:
// a database hiccup must never kick the server's own players.
func (s *Store) Allowed(userID string) bool {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM allowed WHERE user_id=?`, userID).Scan(&n); err != nil {
		return true
	}
	return n > 0
}

// AllowList returns everyone on the allow-list, with the name Warden last saw them under.
func (s *Store) AllowList() ([]map[string]any, error) {
	rows, err := s.DB.Query(`SELECT a.user_id, COALESCE(p.name,''), a.added, COALESCE(a.by,'') FROM allowed a LEFT JOIN players p ON p.user_id=a.user_id ORDER BY a.added`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, by string
		var added int64
		rows.Scan(&id, &name, &added, &by)
		out = append(out, map[string]any{"userId": id, "name": name, "added": added, "by": by})
	}
	return out, rows.Err()
}

// Known says whether Warden has seen a player before now (in the roster).
func (s *Store) Known(userID string) bool {
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM players WHERE user_id=?`, userID).Scan(&n)
	return n > 0
}

// SetPosition remembers where a player was last seen on the map.
func (s *Store) SetPosition(userID string, x, y int) {
	s.DB.Exec(`UPDATE players SET last_x=?, last_y=? WHERE user_id=?`, x, y, userID)
}

// LastPositions returns where offline players were last seen.
func (s *Store) LastPositions() ([]map[string]any, error) {
	rows, err := s.DB.Query(`SELECT user_id, name, last_x, last_y, last_seen FROM players WHERE last_x IS NOT NULL ORDER BY last_seen DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name string
		var x, y, seen int64
		rows.Scan(&id, &name, &x, &y, &seen)
		out = append(out, map[string]any{"userId": id, "name": name, "mapX": x, "mapY": y, "lastSeen": seen})
	}
	return out, rows.Err()
}
