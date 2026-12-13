// Package palsavetest builds small, synthetic Palworld saves for tests: the same layout as the
// game's files, with made-up players, Pals and guilds. No real save data is in here.
package palsavetest

import (
	"encoding/binary"

	"github.com/palsforge/warden/internal/palsave"
)

func i32(v int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(int32(v))) }

func cat(bs ...[]byte) []byte {
	var out []byte
	for _, b := range bs {
		out = append(out, b...)
	}
	return out
}

// FStr is an Unreal FString.
func FStr(s string) []byte {
	if s == "" {
		return i32(0)
	}
	return cat(i32(len(s)+1), []byte(s), []byte{0})
}

// FStrUTF16 is an FString stored as UTF-16 (the game does this for non-ASCII names).
func FStrUTF16(s string) []byte {
	var u []byte
	n := 0
	for _, r := range s {
		u = binary.LittleEndian.AppendUint16(u, uint16(r))
		n++
	}
	return cat(i32(-(n + 1)), u, []byte{0, 0})
}

func prop(name, typ string, extra, value []byte) []byte {
	return cat(FStr(name), FStr(typ), i32(len(value)), i32(0), extra, value)
}

// None ends a property list.
var None = FStr("None")

// List is a property list.
func List(props ...[]byte) []byte { return cat(append(props, None)...) }

// Struct is a StructProperty.
func Struct(name, structType string, value []byte) []byte {
	return prop(name, "StructProperty", cat(FStr(structType), make([]byte, 16), []byte{0}), value)
}

// GuidP is a Guid StructProperty.
func GuidP(name string, g palsave.Guid) []byte { return Struct(name, "Guid", g[:]) }

// Str is a StrProperty.
func Str(name, s string) []byte { return prop(name, "StrProperty", []byte{0}, FStr(s)) }

// Bool is a BoolProperty.
func Bool(name string, v bool) []byte {
	b := byte(0)
	if v {
		b = 1
	}
	return prop(name, "BoolProperty", []byte{b, 0}, nil)
}

// Int is an IntProperty.
func Int(name string, v int) []byte { return prop(name, "IntProperty", []byte{0}, i32(v)) }

// Enum is an EnumProperty.
func Enum(name, enumType, v string) []byte {
	return prop(name, "EnumProperty", cat(FStr(enumType), []byte{0}), FStr(v))
}

// Bytes is an ArrayProperty of ByteProperty.
func Bytes(name string, b []byte) []byte {
	return prop(name, "ArrayProperty", cat(FStr("ByteProperty"), []byte{0}), cat(i32(len(b)), b))
}

// Name is a NameProperty.
func Name(name, s string) []byte { return prop(name, "NameProperty", []byte{0}, FStr(s)) }

// Entry is one map entry (key and value, serialised).
type Entry struct{ K, V []byte }

// Map is a MapProperty.
func Map(name, keyType, valType string, es ...Entry) []byte {
	v := cat(i32(0), i32(len(es)))
	for _, e := range es {
		v = cat(v, e.K, e.V)
	}
	return prop(name, "MapProperty", cat(FStr(keyType), FStr(valType), []byte{0}), v)
}

// StructArray is an ArrayProperty of structs serialised as property lists.
func StructArray(name, structType string, elems ...[]byte) []byte {
	body := cat(elems...)
	v := cat(i32(len(elems)), FStr(name), FStr("StructProperty"), i32(len(body)), i32(0), FStr(structType), make([]byte, 16), []byte{0}, body)
	return prop(name, "ArrayProperty", cat(FStr("StructProperty"), []byte{0}), v)
}

// GVAS wraps top-level properties in a save-game header.
func GVAS(class string, props ...[]byte) []byte {
	h := cat([]byte("GVAS"), i32(3), i32(522), i32(1008), []byte{5, 0, 1, 0, 1, 0}, i32(0), FStr("++UE5+Release-5.1"), i32(3),
		i32(1), make([]byte, 16), i32(7), FStr(class))
	return cat(h, List(props...), i32(0))
}

// G makes a Guid from a short number (distinct for each n), or a player-style ID when player.
func G(n uint32, player bool) palsave.Guid {
	var g palsave.Guid
	binary.LittleEndian.PutUint32(g[:], 0x1000+n)
	if !player {
		binary.LittleEndian.PutUint32(g[4:], 0xA000+n)
		binary.LittleEndian.PutUint32(g[8:], 0xB000+n)
		binary.LittleEndian.PutUint32(g[12:], 0xC000+n)
	}
	return g
}

func containerID(name string, id palsave.Guid) []byte {
	return Struct(name, "PalContainerId", List(GuidP("ID", id)))
}

// Player describes one made-up player.
type Player struct {
	UID, Instance  palsave.Guid
	Name           string
	UTF16          bool // store the name as UTF-16
	Party, Box     palsave.Guid
	ItemContainers []palsave.Guid
	Guild          palsave.Guid
}

// Pal describes one made-up Pal.
type Pal struct {
	Instance palsave.Guid
	Owner    palsave.Guid
	Slot     palsave.Guid // container it sits in
	Group    palsave.Guid
}

// Member is a guild member.
type Member struct {
	UID  palsave.Guid
	Name string
	Role byte
}

// Guild describes a made-up guild.
type Guild struct {
	ID      palsave.Guid
	Name    string
	Admin   palsave.Guid
	Members []Member
	Handles [][2]palsave.Guid
	Bases   []palsave.Guid
	Chest   palsave.Guid
	OldTail bool   // the layout before the 2026 guild-roles update
	Extra   []byte // appended to the blob (a layout Warden doesn't know)
}

// Slot is a character container slot (empty when Instance is zero).
type Slot struct{ Player, Instance palsave.Guid }

// CharContainer is a CharacterContainerSaveData entry.
type CharContainer struct {
	ID    palsave.Guid
	Slots []Slot
}

// MapObject is something placed in the world (a chest, a wall...). Its Model.RawData is laid
// out like Palworld 1.0's: instance ID, concrete model ID, base camp ID (zero outside a base),
// ..., the builder's player ID at byte 200; 261 bytes in all.
type MapObject struct {
	Kind      string
	Instance  palsave.Guid
	Concrete  palsave.Guid
	Base      palsave.Guid
	Builder   palsave.Guid
	Container palsave.Guid // an item container it holds (zero: none)
	Work      palsave.Guid // a work entry tied to it (zero: none)
}

// World is a whole made-up world.
type World struct {
	Players        []Player
	Pals           []Pal
	Guilds         []Guild
	Neutral        []palsave.Guid // non-guild groups with handles of every character
	CharContainers []CharContainer
	ItemContainers []palsave.Guid
	MapObjects     []MapObject
}

func character(key, inst palsave.Guid, group palsave.Guid, params []byte) Entry {
	k := List(GuidP("PlayerUId", key), GuidP("InstanceId", inst), Str("DebugName", ""))
	raw := cat(List(Struct("SaveParameter", "PalIndividualCharacterSaveParameter", params)), make([]byte, 4), group[:], make([]byte, 4))
	return Entry{k, List(Bytes("RawData", raw), Bytes("CustomVersionData", make([]byte, 8)))}
}

// GuildBlob serialises a guild's RawData.
func GuildBlob(g Guild, handles [][2]palsave.Guid) []byte {
	b := cat(g.ID[:], FStr("guild-"+g.Name), i32(len(handles)))
	for _, h := range handles {
		b = cat(b, h[0][:], h[1][:])
	}
	b = cat(b, []byte{0}, make([]byte, 4), i32(len(g.Bases)))
	for _, id := range g.Bases {
		b = cat(b, id[:])
	}
	b = cat(b, i32(0), i32(3), i32(0), FStr(g.Name), make([]byte, 16), i32(1))
	mid := G(900, false)
	marker := cat(mid[:], make([]byte, 24), i32(2), g.Admin[:])
	b = cat(b, marker)
	if !g.OldTail {
		b = cat(b, i32(2), []byte{2, 3}, i32(0))
	}
	b = cat(b, g.Admin[:], i32(len(g.Members)))
	for _, m := range g.Members {
		b = cat(b, m.UID[:], make([]byte, 8), FStr(m.Name))
		if !g.OldTail {
			b = append(b, m.Role)
		}
	}
	if !g.OldTail {
		b = cat(b, i32(2), []byte{2}, i32(2), []byte{0, 3}, []byte{3}, i32(1), []byte{4})
	}
	return cat(b, make([]byte, 4), g.Extra)
}

// Level builds Level.sav's GVAS bytes.
func (w World) Level() []byte {
	var chars []Entry
	for _, p := range w.Players {
		name := Str("NickName", p.Name)
		if p.UTF16 {
			name = prop("NickName", "StrProperty", []byte{0}, FStrUTF16(p.Name))
		}
		chars = append(chars, character(p.UID, p.Instance, p.Guild, List(name, Bool("IsPlayer", true), GuidP("LastNickNameModifierPlayerUid", p.UID))))
	}
	for _, p := range w.Pals {
		slot := Struct("SlotId", "PalCharacterSlotId", List(containerID("ContainerId", p.Slot), Int("SlotIndex", 0)))
		chars = append(chars, character(palsave.Guid{}, p.Instance, p.Group, List(Str("CharacterID", "PinkCat"), GuidP("OwnerPlayerUId", p.Owner), slot)))
	}
	var items []Entry
	for _, id := range w.ItemContainers {
		items = append(items, Entry{List(GuidP("ID", id)), List(Int("SlotNum", 42), Bytes("RawData", make([]byte, 8)))})
	}
	var cc []Entry
	for _, c := range w.CharContainers {
		var slots [][]byte
		for _, s := range c.Slots {
			raw := []byte{}
			if !s.Instance.IsZero() {
				raw = cat(s.Player[:], s.Instance[:], []byte{0})
			}
			slots = append(slots, List(Int("SlotIndex", len(slots)), Bytes("RawData", raw)))
		}
		cc = append(cc, Entry{List(GuidP("ID", c.ID)), List(Bool("bReferenceSlot", false), StructArray("Slots", "PalCharacterSlotSaveData", slots...), Int("SlotNum", len(c.Slots)))})
	}
	var groups, extra []Entry
	all := [][2]palsave.Guid{}
	for _, p := range w.Players {
		all = append(all, [2]palsave.Guid{p.UID, p.Instance})
	}
	for _, p := range w.Pals {
		all = append(all, [2]palsave.Guid{{}, p.Instance})
	}
	for _, id := range w.Neutral {
		blob := cat(id[:], FStr(""), i32(len(all)))
		for _, h := range all {
			blob = cat(blob, h[0][:], h[1][:])
		}
		blob = cat(blob, []byte{2}, make([]byte, 8))
		groups = append(groups, Entry{id[:], List(Enum("GroupType", "EPalGroupType", "EPalGroupType::Neutral"), Bytes("RawData", blob))})
	}
	for _, g := range w.Guilds {
		groups = append(groups, Entry{g.ID[:], List(Enum("GroupType", "EPalGroupType", "EPalGroupType::Guild"), Bytes("RawData", GuildBlob(g, g.Handles)))})
		storage := Struct("GuildItemStorage", "PalGuildItemStorageSaveData", List(Bytes("RawData", cat(g.Chest[:], make([]byte, 4)))))
		extra = append(extra, Entry{g.ID[:], List(storage, Bytes("RawData", make([]byte, 0)))})
	}
	wsd := List(
		Map("CharacterSaveParameterMap", "StructProperty", "StructProperty", chars...),
		Map("ItemContainerSaveData", "StructProperty", "StructProperty", items...),
		Map("CharacterContainerSaveData", "StructProperty", "StructProperty", cc...),
		Map("GroupSaveDataMap", "StructProperty", "StructProperty", groups...),
		Map("GuildExtraSaveDataMap", "StructProperty", "StructProperty", extra...),
		Int("UntouchedSetting", 7),
	)
	if len(w.MapObjects) > 0 {
		var objs, work [][]byte
		for _, o := range w.MapObjects {
			raw := make([]byte, 261)
			copy(raw[0:], o.Instance[:])
			copy(raw[16:], o.Concrete[:])
			copy(raw[32:], o.Base[:])
			copy(raw[200:], o.Builder[:])
			concrete := []byte{}
			if !o.Container.IsZero() {
				concrete = cat(o.Concrete[:], o.Container[:])
			}
			objs = append(objs, List(Name("MapObjectId", o.Kind),
				Struct("Model", "PalMapObjectModelSaveData", List(Bytes("RawData", raw))),
				Struct("ConcreteModel", "PalMapObjectConcreteModelSaveData", List(Bytes("RawData", concrete)))))
			if !o.Work.IsZero() {
				work = append(work, List(Bytes("RawData", cat(o.Work[:], o.Instance[:]))))
			}
		}
		work = append(work, List(Bytes("RawData", make([]byte, 32)))) // someone else's work
		wsd = cat(wsd[:len(wsd)-len(None)], StructArray("MapObjectSaveData", "PalMapObjectSaveData", objs...),
			StructArray("WorkSaveData", "PalWorkSaveData", work...), None)
	}
	return GVAS("/Script/Pal.PalWorldSaveGame", Int("Version", 100), Struct("worldSaveData", "PalWorldSaveData", wsd))
}

// PlayerFile builds a player's Players/<id>.sav GVAS bytes.
func (p Player) PlayerFile() []byte {
	inv := []byte{}
	names := []string{"CommonContainerId", "DropSlotContainerId", "EssentialContainerId", "WeaponLoadOutContainerId", "PlayerEquipArmorContainerId", "FoodEquipContainerId"}
	var props [][]byte
	for i, id := range p.ItemContainers {
		if i < len(names) {
			props = append(props, containerID(names[i], id))
		}
	}
	inv = List(props...)
	sd := List(
		GuidP("PlayerUId", p.UID),
		Struct("IndividualId", "PalInstanceID", List(GuidP("PlayerUId", p.UID), GuidP("InstanceId", p.Instance))),
		containerID("OtomoCharacterContainerId", p.Party),
		Struct("InventoryInfo", "PalPlayerDataInventoryInfo", inv),
		containerID("PalStorageContainerId", p.Box),
	)
	return GVAS("/Script/Pal.PalWorldPlayerSaveGame", Int("Version", 100), Struct("SaveData", "PalWorldPlayerSaveData", sd))
}

// Sample is a world with three players: Alice alone in her guild (no bases), Bob leading a guild
// that Cara is in, and Cara. Each has Pals; one of Bob's Pals sits in Cara's box.
func Sample() (World, []Player) {
	mk := func(n uint32, name string, guild palsave.Guid) Player {
		p := Player{UID: G(n, true), Instance: G(n*10, false), Name: name, Party: G(n*10+1, false), Box: G(n*10+2, false), Guild: guild}
		for i := uint32(0); i < 6; i++ {
			p.ItemContainers = append(p.ItemContainers, G(n*100+i, false))
		}
		return p
	}
	gA, gB := G(501, false), G(502, false)
	alice, bob, cara := mk(1, "Alice", gA), mk(2, "Bob", gB), mk(3, "Cara", gB)
	pal := func(n uint32, owner Player, slot palsave.Guid) Pal {
		return Pal{Instance: G(n, false), Owner: owner.UID, Slot: slot, Group: owner.Guild}
	}
	w := World{Players: []Player{alice, bob, cara}, Neutral: []palsave.Guid{G(600, false)}}
	w.Pals = []Pal{
		pal(701, alice, alice.Party), pal(702, alice, alice.Box), pal(703, alice, alice.Box),
		pal(711, bob, bob.Party), pal(712, bob, cara.Box), // a Pal of Bob's in Cara's box
		pal(721, cara, cara.Party),
	}
	w.Guilds = []Guild{
		{ID: gA, Name: "Lone", Admin: alice.UID, Members: []Member{{alice.UID, "Alice", 1}}, Chest: G(801, false),
			Handles: [][2]palsave.Guid{{alice.UID, alice.Instance}, {{}, G(701, false)}, {{}, G(702, false)}, {{}, G(703, false)}}},
		{ID: gB, Name: "Shared", Admin: bob.UID, Members: []Member{{bob.UID, "Bob", 1}, {cara.UID, "Cara", 3}}, Chest: G(802, false),
			Handles: [][2]palsave.Guid{{bob.UID, bob.Instance}, {cara.UID, cara.Instance}, {{}, G(711, false)}, {{}, G(712, false)}, {{}, G(721, false)}}},
	}
	for _, p := range w.Players {
		w.ItemContainers = append(w.ItemContainers, p.ItemContainers...)
		w.CharContainers = append(w.CharContainers, CharContainer{ID: p.Party}, CharContainer{ID: p.Box})
	}
	w.ItemContainers = append(w.ItemContainers, G(801, false), G(802, false), G(803, false))
	for i, c := range w.CharContainers {
		for _, pl := range w.Pals {
			if pl.Slot == c.ID {
				w.CharContainers[i].Slots = append(w.CharContainers[i].Slots, Slot{pl.Owner, pl.Instance})
			}
		}
		w.CharContainers[i].Slots = append(w.CharContainers[i].Slots, Slot{})
	}
	return w, w.Players
}
