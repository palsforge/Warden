package palsave

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
)

// PlayerRefs is what a player's own save file (Players/<id>.sav) points at in the world.
type PlayerRefs struct {
	UID            Guid
	Instance       Guid   // their character's instance ID
	PalContainers  []Guid // party and Pal box (CharacterContainerSaveData)
	ItemContainers []Guid // inventory, equipment, food, etc. (ItemContainerSaveData)
}

// ReadPlayerFile reads the references from a player's .sav file.
func ReadPlayerFile(sav []byte) (PlayerRefs, error) {
	var r PlayerRefs
	g, _, err := Unpack(sav)
	if err != nil {
		return r, err
	}
	d, err := Parse(g)
	if err != nil {
		return r, err
	}
	sdp := d.Props.Get("SaveData")
	if sdp == nil {
		return r, errors.New("player save: no SaveData")
	}
	sd, err := sdp.Open()
	if err != nil {
		return r, err
	}
	var ok bool
	if r.UID, ok = guidProp(sd, "PlayerUId"); !ok {
		return r, errors.New("player save: no PlayerUId")
	}
	if ip := sd.Get("IndividualId"); ip != nil {
		if il, err := ip.Open(); err == nil {
			r.Instance, _ = guidProp(il, "InstanceId")
		}
	}
	for _, n := range []string{"OtomoCharacterContainerId", "PalStorageContainerId"} {
		if id, ok := containerID(sd, n); ok && !id.IsZero() {
			r.PalContainers = append(r.PalContainers, id)
		}
	}
	if ip := sd.Get("InventoryInfo"); ip != nil {
		if il, err := ip.Open(); err == nil {
			for _, p := range il.Props {
				if id, ok := containerID(il, p.Name); ok && !id.IsZero() {
					r.ItemContainers = append(r.ItemContainers, id)
				}
			}
		}
	}
	return r, nil
}

// World is an opened Level.sav.
type World struct {
	doc                                    *Doc
	wsd                                    *PropList
	chars, items, charConts, groups, extra *MapValue
}

// OpenWorld parses a decompressed Level.sav and opens the parts a wipe touches.
func OpenWorld(gvas []byte) (*World, error) {
	d, err := Parse(gvas)
	if err != nil {
		return nil, err
	}
	wp := d.Props.Get("worldSaveData")
	if wp == nil {
		return nil, errors.New("Level.sav: no worldSaveData")
	}
	w := &World{doc: d}
	if w.wsd, err = wp.Open(); err != nil {
		return nil, err
	}
	open := func(name string, k Elem) (*MapValue, error) {
		p := w.wsd.Get(name)
		if p == nil {
			return nil, nil
		}
		return p.OpenMap(k, ElemProps)
	}
	if w.chars, err = open("CharacterSaveParameterMap", ElemProps); err != nil {
		return nil, err
	}
	if w.chars == nil {
		return nil, errors.New("Level.sav: no CharacterSaveParameterMap")
	}
	if w.items, err = open("ItemContainerSaveData", ElemProps); err != nil {
		return nil, err
	}
	if w.charConts, err = open("CharacterContainerSaveData", ElemProps); err != nil {
		return nil, err
	}
	if w.groups, err = open("GroupSaveDataMap", ElemGuid); err != nil {
		return nil, err
	}
	if w.extra, err = open("GuildExtraSaveDataMap", ElemGuid); err != nil {
		return nil, err
	}
	return w, nil
}

// Bytes serialises the (possibly edited) world as GVAS.
func (w *World) Bytes() []byte { return w.doc.Bytes() }

// character is what a wipe needs to know about one CharacterSaveParameterMap entry.
type character struct {
	key      Guid // PlayerUId in the key (zero for Pals)
	instance Guid
	isPlayer bool
	owner    Guid
	slot     Guid // the container the character sits in
	group    Guid // the group ID after the properties in RawData
	name     string
}

func readCharacter(e *MapEntry) (character, error) {
	var c character
	k, err := e.OpenKey()
	if err != nil {
		return c, err
	}
	c.key, _ = guidProp(k, "PlayerUId")
	c.instance, _ = guidProp(k, "InstanceId")
	v, err := e.OpenValue()
	if err != nil {
		return c, err
	}
	raw, err := byteArray(v.Get("RawData"))
	if err != nil {
		return c, err
	}
	r := &reader{b: raw}
	l, err := r.propList(len(raw))
	if err != nil {
		return c, fmt.Errorf("character data: %w", err)
	}
	if g, ok := guidAt(raw, r.pos+4); ok {
		c.group = g
	}
	sp := l.Get("SaveParameter")
	if sp == nil {
		return c, errors.New("character data: no SaveParameter")
	}
	s, err := sp.Open()
	if err != nil {
		return c, err
	}
	c.isPlayer = boolProp(s, "IsPlayer")
	c.owner, _ = guidProp(s, "OwnerPlayerUId")
	c.name = stringProp(s, "NickName")
	if sl := s.Get("SlotId"); sl != nil {
		if sll, err := sl.Open(); err == nil {
			c.slot, _ = containerID(sll, "ContainerId")
		}
	}
	return c, nil
}

func containerKey(e *MapEntry) (Guid, error) {
	k, err := e.OpenKey()
	if err != nil {
		return Guid{}, err
	}
	g, ok := guidProp(k, "ID")
	if !ok {
		return Guid{}, errors.New("container without an ID")
	}
	return g, nil
}

func groupType(e *MapEntry) (string, []byte, *Prop, error) {
	v, err := e.OpenValue()
	if err != nil {
		return "", nil, nil, err
	}
	rp := v.Get("RawData")
	raw, err := byteArray(rp)
	if err != nil {
		return "", nil, nil, err
	}
	return stringProp(v, "GroupType"), raw, rp, nil
}

// WipeReport says what a full wipe removed.
type WipeReport struct {
	PlayerName            string `json:"player_name,omitempty"`
	CharacterRemoved      bool   `json:"character_removed"`
	PalsRemoved           int    `json:"pals_removed"`
	PalContainersRemoved  int    `json:"pal_containers_removed"`
	ItemContainersRemoved int    `json:"item_containers_removed"`
	SlotsCleared          int    `json:"slots_cleared"`
	GuildName             string `json:"guild_name,omitempty"`
	GuildRemoved          bool   `json:"guild_removed"`
	LeftGuild             bool   `json:"left_guild"`
	NewAdmin              string `json:"new_admin,omitempty"`
	GuildChestRemoved     bool   `json:"guild_chest_removed"`
	// Loose builds: what they placed outside any base (chests, beds, walls...), with the storage
	// and work behind them. Builds inside a base belong to that base's guild and stay.
	BuildsRemoved          int            `json:"builds_removed"`
	BuildKinds             map[string]int `json:"build_kinds,omitempty"`
	BuildContainersRemoved int            `json:"build_containers_removed"`
	BuildWorkRemoved       int            `json:"build_work_removed"`
	Residual               map[string]int `json:"residual,omitempty"` // other mentions of the ID left, by section
	removedInstances       map[Guid]bool
	removedByOwner         map[Guid]int
	removedGuild           Guid
	leftGuild              Guid
	removedBuildIDs        map[Guid]bool
}

// GuildBasesError: the player is the only member of a guild that still has bases. Bases are
// removed through the game (PalDefender) first; Warden doesn't edit base data in the save.
type GuildBasesError struct {
	Guild Guid
	Name  string
	Bases []Guid
}

func (e *GuildBasesError) Error() string {
	return fmt.Sprintf("their guild %q still has %d base(s); remove those first", e.Name, len(e.Bases))
}

// GuildOf returns the guild the player belongs to (zero ID if none) and its bases and members.
func (w *World) GuildOf(uid Guid) (id Guid, name string, members int, bases []Guid, err error) {
	if w.groups == nil {
		return
	}
	for _, e := range w.groups.Entries {
		typ, raw, _, err := groupType(e)
		if err != nil || typ != "EPalGroupType::Guild" || !bytes.Contains(raw, uid[:]) {
			continue
		}
		g, perr := parseGroup(raw, typ)
		if perr != nil {
			return Guid{}, "", 0, nil, perr
		}
		for _, m := range g.Members {
			if m.UID == uid {
				return g.ID, g.displayName(), len(g.Members), g.BaseIDs, nil
			}
		}
	}
	return
}

// Wipe removes the player's whole footprint (see WipeReport). The world is changed in memory;
// nothing is written. On error the world must be thrown away.
func (w *World) Wipe(refs PlayerRefs) (*WipeReport, error) {
	uid := refs.UID
	if uid.IsZero() {
		return nil, errors.New("no player ID")
	}
	rep := &WipeReport{removedInstances: map[Guid]bool{}, removedByOwner: map[Guid]int{}}
	palConts := map[Guid]bool{}
	for _, c := range refs.PalContainers {
		palConts[c] = true
	}
	itemConts := map[Guid]bool{}
	for _, c := range refs.ItemContainers {
		itemConts[c] = true
	}

	// 1. The guild: refuse early if it can't be handled.
	type groupEdit struct {
		e    *MapEntry
		prop *Prop
		g    *groupBlob
	}
	var edits []groupEdit
	var soleGuild *MapEntry
	if w.groups != nil {
		for _, e := range w.groups.Entries {
			typ, raw, rp, err := groupType(e)
			if err != nil {
				return nil, fmt.Errorf("group data: %w", err)
			}
			g, perr := parseGroup(raw, typ)
			if perr != nil {
				if bytes.Contains(raw, uid[:]) {
					return nil, perr
				}
				continue // can't hold handles we need to drop without holding the player too
			}
			edits = append(edits, groupEdit{e, rp, g})
			if !g.guild {
				continue
			}
			for _, m := range g.Members {
				if m.UID != uid {
					continue
				}
				rep.GuildName = g.displayName()
				if len(g.Members) == 1 {
					if len(g.BaseIDs) > 0 {
						return nil, &GuildBasesError{g.ID, g.displayName(), g.BaseIDs}
					}
					soleGuild, rep.removedGuild = e, g.ID
				}
			}
		}
	}

	// 2. Characters: the player, their Pals, and Pals of a guild that goes away.
	var keep []*MapEntry
	playerFound := false
	for _, e := range w.chars.Entries {
		c, err := readCharacter(e)
		if err != nil {
			return nil, fmt.Errorf("character data: %w", err)
		}
		drop := false
		switch {
		case c.isPlayer && (c.key == uid || (!refs.Instance.IsZero() && c.instance == refs.Instance)):
			drop, playerFound, rep.PlayerName = true, true, c.name
		case c.isPlayer:
		case c.owner == uid, palConts[c.slot]:
			drop = true
			rep.PalsRemoved++
		case !rep.removedGuild.IsZero() && c.group == rep.removedGuild:
			drop = true
			rep.PalsRemoved++
		}
		if drop {
			rep.removedInstances[c.instance] = true
			if !c.isPlayer {
				rep.removedByOwner[c.owner]++
			}
		} else {
			keep = append(keep, e)
		}
	}
	w.chars.Entries = keep
	rep.CharacterRemoved = playerFound

	// 3. Groups: drop the player and their characters' handles; the guild if they were alone.
	for _, ge := range edits {
		g, changed := ge.g, false
		hs := g.Handles[:0:0]
		for _, h := range g.Handles {
			if h.Player == uid || rep.removedInstances[h.Instance] {
				changed = true
				continue
			}
			hs = append(hs, h)
		}
		g.Handles = hs
		if g.guild && ge.e != soleGuild {
			ms := g.Members[:0:0]
			var leaving *guildMember
			for i, m := range g.Members {
				if m.UID == uid {
					leaving = &g.Members[i]
					continue
				}
				ms = append(ms, m)
			}
			if leaving != nil {
				changed, rep.LeftGuild, rep.leftGuild = true, true, g.ID
				if g.Admin == uid && len(ms) > 0 {
					g.Admin = ms[0].UID
					if g.newTail && leaving.role >= 0 {
						ms[0].role = leaving.role
					}
					rep.NewAdmin = ms[0].UID.String()
				}
			}
			g.Members = ms
			if g.LastRenamer == uid {
				g.LastRenamer, changed = Guid{}, true
			}
			for _, m := range g.markers {
				if bytes.Equal(m[44:60], uid[:]) {
					copy(m[44:60], make([]byte, 16))
					changed = true
				}
			}
		}
		if changed {
			setByteArray(ge.prop, g.bytes())
		}
	}
	var guildChest Guid
	if soleGuild != nil {
		w.groups.Entries = removeEntry(w.groups.Entries, soleGuild)
		rep.GuildRemoved = true
		if w.extra != nil {
			var ex []*MapEntry
			for _, e := range w.extra.Entries {
				if g, ok := guidAt(e.Key, 0); ok && g == rep.removedGuild {
					guildChest = guildChestID(e)
					continue
				}
				ex = append(ex, e)
			}
			w.extra.Entries = ex
		}
	}

	// 4. Containers: their inventory and Pal boxes, the guild chest if the guild went away, and
	// slots elsewhere that held their Pals.
	if w.items != nil {
		var ks []*MapEntry
		for _, e := range w.items.Entries {
			id, err := containerKey(e)
			if err != nil {
				return nil, err
			}
			if itemConts[id] {
				rep.ItemContainersRemoved++
				continue
			}
			if !guildChest.IsZero() && id == guildChest {
				rep.GuildChestRemoved = true
				continue
			}
			ks = append(ks, e)
		}
		w.items.Entries = ks
	}
	if w.charConts != nil {
		var ks []*MapEntry
		for _, e := range w.charConts.Entries {
			id, err := containerKey(e)
			if err != nil {
				return nil, err
			}
			if palConts[id] {
				rep.PalContainersRemoved++
				continue
			}
			n, err := clearSlots(e, uid, rep.removedInstances)
			if err != nil {
				return nil, err
			}
			rep.SlotsCleared += n
			ks = append(ks, e)
		}
		w.charConts.Entries = ks
	}
	if err := w.removeBuilds(uid, rep); err != nil {
		return nil, err
	}
	if !playerFound && rep.PalsRemoved == 0 && rep.ItemContainersRemoved == 0 && rep.GuildName == "" && rep.BuildsRemoved == 0 {
		return nil, errors.New("that player isn't in this world")
	}
	rep.Residual = w.mentions(uid)
	return rep, nil
}

// A map object's Model.RawData starts with its instance ID, its concrete model's ID and the base
// camp it belongs to (zero when it isn't in a base); the builder's player ID sits at byte 200
// (Palworld 1.0 layout, 261 bytes, checked against a real world on 26 Nov 2026).
const (
	mapObjBaseAt    = 32
	mapObjBuilderAt = 200
)

// looseBuild reads a MapObjectSaveData element: whether uid built it outside any base, and the
// IDs other sections use for it. Elements it can't read are never a match.
func looseBuild(l *PropList, uid Guid) (ok bool, ids []Guid) {
	mp := l.Get("Model")
	if mp == nil {
		return false, nil
	}
	m, err := mp.Open()
	if err != nil {
		return false, nil
	}
	raw, err := byteArray(m.Get("RawData"))
	if err != nil || len(raw) < mapObjBuilderAt+16 {
		return false, nil
	}
	var builder, base Guid
	copy(builder[:], raw[mapObjBuilderAt:])
	copy(base[:], raw[mapObjBaseAt:])
	if builder != uid || !base.IsZero() {
		return false, nil
	}
	var inst, concrete Guid
	copy(inst[:], raw[0:16])
	copy(concrete[:], raw[16:32])
	for _, g := range []Guid{inst, concrete} {
		if !g.IsZero() {
			ids = append(ids, g)
		}
	}
	return true, ids
}

// removeBuilds takes out the player's loose builds, the item containers they hold (a chest's
// contents, a campfire's fuel) and the work entries (crafting, repairs) tied to them.
func (w *World) removeBuilds(uid Guid, rep *WipeReport) error {
	mp := w.wsd.Get("MapObjectSaveData")
	if mp == nil {
		return nil
	}
	a, err := mp.OpenStructArray(ElemProps)
	if err != nil {
		return fmt.Errorf("map objects: %w", err)
	}
	var gone [][]byte
	ids := map[Guid]bool{}
	for i := len(a.Elems) - 1; i >= 0; i-- {
		if !bytes.Contains(a.Elems[i], uid[:]) {
			continue
		}
		l, err := a.OpenElem(i)
		if err != nil {
			return fmt.Errorf("map object %d: %w", i, err)
		}
		ok, objIDs := looseBuild(l, uid)
		if !ok {
			continue
		}
		for _, g := range objIDs {
			ids[g] = true
		}
		if rep.BuildKinds == nil {
			rep.BuildKinds = map[string]int{}
		}
		rep.BuildKinds[stringProp(l, "MapObjectId")]++
		gone = append(gone, a.Elems[i])
		a.Remove(i)
	}
	rep.BuildsRemoved = len(gone)
	if len(gone) == 0 {
		return nil
	}
	if w.items != nil {
		ks := w.items.Entries[:0:0]
		for _, e := range w.items.Entries {
			id, err := containerKey(e)
			if err != nil {
				return err
			}
			held := false
			for _, b := range gone {
				if bytes.Contains(b, id[:]) {
					held = true
					break
				}
			}
			if held {
				rep.BuildContainersRemoved++
				continue
			}
			ks = append(ks, e)
		}
		w.items.Entries = ks
	}
	if wp := w.wsd.Get("WorkSaveData"); wp != nil {
		wa, err := wp.OpenStructArray(ElemProps)
		if err != nil {
			return fmt.Errorf("work data: %w", err)
		}
		for i := len(wa.Elems) - 1; i >= 0; i-- {
			if containsAny(wa.Elems[i], ids) {
				wa.Remove(i)
				rep.BuildWorkRemoved++
			}
		}
	}
	rep.removedBuildIDs = ids
	return nil
}

func removeEntry(es []*MapEntry, x *MapEntry) []*MapEntry {
	out := es[:0:0]
	for _, e := range es {
		if e != x {
			out = append(out, e)
		}
	}
	return out
}

// guildChestID reads the container ID from a GuildExtraSaveDataMap value's GuildItemStorage.
func guildChestID(e *MapEntry) Guid {
	v, err := e.OpenValue()
	if err != nil {
		return Guid{}
	}
	gs := v.Get("GuildItemStorage")
	if gs == nil {
		return Guid{}
	}
	s, err := gs.Open()
	if err != nil {
		return Guid{}
	}
	raw, err := byteArray(s.Get("RawData"))
	if err != nil {
		return Guid{}
	}
	g, _ := guidAt(raw, 0)
	return g
}

// clearSlots empties a character container's slots that held a removed character and clears the
// player's ID from the others. It returns how many slots changed.
func clearSlots(e *MapEntry, uid Guid, removed map[Guid]bool) (int, error) {
	v, err := e.OpenValue()
	if err != nil {
		return 0, err
	}
	sp := v.Get("Slots")
	if sp == nil {
		return 0, nil
	}
	if !bytes.Contains(sp.ValueBytes(), uid[:]) && !containsAny(sp.ValueBytes(), removed) {
		return 0, nil
	}
	a, err := sp.OpenStructArray(ElemProps)
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range a.Elems {
		l, err := a.OpenElem(i)
		if err != nil {
			return 0, err
		}
		rp := l.Get("RawData")
		if rp == nil {
			continue
		}
		raw, err := byteArray(rp)
		if err != nil || len(raw) < 32 {
			continue
		}
		inst, _ := guidAt(raw, 16)
		switch {
		case removed[inst]:
			setByteArray(rp, nil)
			n++
		case bytes.Equal(raw[:16], uid[:]):
			nr := append([]byte(nil), raw...)
			copy(nr[:16], make([]byte, 16))
			setByteArray(rp, nr)
			n++
		}
	}
	return n, nil
}

func containsAny(b []byte, ids map[Guid]bool) bool {
	for id := range ids {
		if bytes.Contains(b, id[:]) {
			return true
		}
	}
	return false
}

// mentions counts the places in worldSaveData that still hold the ID's bytes, by section.
func (w *World) mentions(uid Guid) map[string]int {
	out := map[string]int{}
	for _, p := range w.wsd.Props {
		if n := bytes.Count(p.ValueBytes(), uid[:]); n > 0 {
			out[p.Name] += n
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Census is a count of what's in a world, for checking that a wipe touched only one player.
type Census struct {
	Players       int
	Pals          map[Guid]int // by owner
	Guilds        int
	Members       map[Guid]int // guild ID -> members
	ItemConts     int
	CharConts     int
	PlayerIDs     map[Guid]bool
	OwnerRefs     int // characters owned by, or keyed to, the counted ID
	MemberRefs    int // guild memberships and handles of the counted ID
	ContainerRefs int // the counted player's containers still present
	MapObjects    int // everything placed in the world
	LooseBuilds   int // the counted player's builds outside any base
	Work          int // work entries (crafting, repairs)
}

// Count takes a census, counting references to refs' player.
func (w *World) Count(refs PlayerRefs) (*Census, error) {
	c := &Census{Pals: map[Guid]int{}, Members: map[Guid]int{}, PlayerIDs: map[Guid]bool{}}
	for _, e := range w.chars.Entries {
		ch, err := readCharacter(e)
		if err != nil {
			return nil, err
		}
		if ch.isPlayer {
			c.Players++
			c.PlayerIDs[ch.key] = true
			if ch.key == refs.UID {
				c.OwnerRefs++
			}
			continue
		}
		c.Pals[ch.owner]++
		if ch.owner == refs.UID {
			c.OwnerRefs++
		}
	}
	if w.groups != nil {
		for _, e := range w.groups.Entries {
			typ, raw, _, err := groupType(e)
			if err != nil {
				return nil, err
			}
			g, err := parseGroup(raw, typ)
			if err != nil {
				if bytes.Contains(raw, refs.UID[:]) {
					return nil, err
				}
				continue
			}
			for _, h := range g.Handles {
				if h.Player == refs.UID {
					c.MemberRefs++
				}
			}
			if g.guild {
				c.Guilds++
				c.Members[g.ID] = len(g.Members)
				for _, m := range g.Members {
					if m.UID == refs.UID {
						c.MemberRefs++
					}
				}
			}
		}
	}
	conts := map[Guid]bool{}
	for _, id := range append(append([]Guid(nil), refs.ItemContainers...), refs.PalContainers...) {
		conts[id] = true
	}
	for _, m := range []*MapValue{w.items, w.charConts} {
		if m == nil {
			continue
		}
		for _, e := range m.Entries {
			id, err := containerKey(e)
			if err != nil {
				return nil, err
			}
			if conts[id] {
				c.ContainerRefs++
			}
		}
	}
	if mp := w.wsd.Get("MapObjectSaveData"); mp != nil {
		a, err := mp.OpenStructArray(ElemProps)
		if err != nil {
			return nil, fmt.Errorf("map objects: %w", err)
		}
		c.MapObjects = len(a.Elems)
		for i := range a.Elems {
			if !bytes.Contains(a.Elems[i], refs.UID[:]) {
				continue
			}
			l, err := a.OpenElem(i)
			if err != nil {
				return nil, fmt.Errorf("map object %d: %w", i, err)
			}
			if ok, _ := looseBuild(l, refs.UID); ok {
				c.LooseBuilds++
			}
		}
	}
	if wp := w.wsd.Get("WorkSaveData"); wp != nil {
		a, err := wp.OpenStructArray(ElemProps)
		if err != nil {
			return nil, fmt.Errorf("work data: %w", err)
		}
		c.Work = len(a.Elems)
	}
	if w.items != nil {
		c.ItemConts = len(w.items.Entries)
	}
	if w.charConts != nil {
		c.CharConts = len(w.charConts.Entries)
	}
	return c, nil
}

// VerifyWipe re-reads a wiped world from its packed bytes and checks it against the census taken
// before: the player and everything they owned are gone, and nobody else lost anything.
func VerifyWipe(packed []byte, refs PlayerRefs, before *Census, rep *WipeReport) error {
	g, _, err := Unpack(packed)
	if err != nil {
		return fmt.Errorf("the new Level.sav doesn't unpack: %w", err)
	}
	w, err := OpenWorld(g)
	if err != nil {
		return fmt.Errorf("the new Level.sav doesn't parse: %w", err)
	}
	if !bytes.Equal(w.Bytes(), g) {
		return errors.New("the new Level.sav doesn't read back the same")
	}
	after, err := w.Count(refs)
	if err != nil {
		return fmt.Errorf("the new Level.sav: %w", err)
	}
	var problems []string
	if after.OwnerRefs != 0 || after.MemberRefs != 0 || after.ContainerRefs != 0 {
		problems = append(problems, fmt.Sprintf("references left: %d characters, %d memberships, %d containers", after.OwnerRefs, after.MemberRefs, after.ContainerRefs))
	}
	wantPlayers := before.Players
	if rep.CharacterRemoved {
		wantPlayers--
	}
	if after.Players != wantPlayers {
		problems = append(problems, fmt.Sprintf("players: %d, expected %d", after.Players, wantPlayers))
	}
	for owner, n := range before.Pals {
		if owner == refs.UID || owner.IsZero() {
			continue
		}
		if want := n - rep.removedByOwner[owner]; after.Pals[owner] != want {
			problems = append(problems, fmt.Sprintf("another player's Pals changed (%d -> %d, expected %d)", n, after.Pals[owner], want))
		}
	}
	wantGuilds := before.Guilds
	if rep.GuildRemoved {
		wantGuilds--
	}
	if after.Guilds != wantGuilds {
		problems = append(problems, fmt.Sprintf("guilds: %d, expected %d", after.Guilds, wantGuilds))
	}
	for id, n := range before.Members {
		if id == rep.removedGuild {
			continue
		}
		want := n
		if id == rep.leftGuild {
			want = n - 1
		}
		if after.Members[id] != want {
			problems = append(problems, fmt.Sprintf("a guild's members changed (%d -> %d)", n, after.Members[id]))
		}
	}
	if after.LooseBuilds != 0 {
		problems = append(problems, fmt.Sprintf("%d of their builds left", after.LooseBuilds))
	}
	if want := before.MapObjects - rep.BuildsRemoved; after.MapObjects != want {
		problems = append(problems, fmt.Sprintf("placed objects: %d, expected %d", after.MapObjects, want))
	}
	if want := before.ItemConts - rep.ItemContainersRemoved - rep.BuildContainersRemoved - chestRemoved(rep); after.ItemConts != want {
		problems = append(problems, fmt.Sprintf("item containers: %d, expected %d", after.ItemConts, want))
	}
	if want := before.Work - rep.BuildWorkRemoved; after.Work != want {
		problems = append(problems, fmt.Sprintf("work entries: %d, expected %d", after.Work, want))
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("the wiped world failed its checks: %v", problems)
	}
	return nil
}

// PlayerName is the player character's name in the world ("" if it isn't there).
func (w *World) PlayerName(uid Guid) string {
	for _, e := range w.chars.Entries {
		if c, err := readCharacter(e); err == nil && c.isPlayer && c.key == uid {
			return c.name
		}
	}
	return ""
}

func chestRemoved(rep *WipeReport) int {
	if rep.GuildChestRemoved {
		return 1
	}
	return 0
}
