package palsave

import (
	"encoding/binary"
	"errors"
)

// A group's RawData blob (GroupSaveDataMap). Every group starts with its ID, a name and the
// handles of its characters (player and Pal instance IDs). Guilds go on with their bases, name,
// markers, admin and members; the layout of that tail changed in 2026 (chest roles, member roles
// and role permissions were added), so both layouts are tried and only one that ends exactly at
// the end of the blob is accepted. Anything else is refused rather than guessed.

type handle struct{ Player, Instance Guid }

type guildMember struct {
	UID  Guid
	rest []byte // last-online int64, name FString, and (new layout) role byte, as read
	role int    // -1 in the old layout
}

type groupBlob struct {
	ID      Guid
	name    []byte // FString, raw
	Handles []handle
	rest    []byte // non-guild groups: everything after the handles, raw

	guild bool
	// Guild fields, in order.
	orgType     byte
	leading     []byte // 4 bytes
	BaseIDs     []Guid
	unknown1    []byte // 4 bytes
	level       []byte // 4 bytes
	points      []Guid
	guildName   []byte // FString, raw
	LastRenamer Guid
	markers     [][]byte // 60 bytes each; owner Guid at offset 44
	newTail     bool
	chestRoles  []byte // TArray<uint8>, raw with count
	unknownI32  []byte
	Admin       Guid
	Members     []guildMember
	rolePerms   []byte // TArray of {role, TArray<uint8>}, raw with count
	trailing    []byte // 4 bytes
}

var errGroupLayout = errors.New("this guild's data has a layout Warden doesn't know (likely a newer game version)")

type br struct {
	b   []byte
	pos int
	err error
}

func (r *br) take(n int) []byte {
	if r.err != nil || n < 0 || r.pos+n > len(r.b) {
		r.err = errShort
		return nil
	}
	v := r.b[r.pos : r.pos+n]
	r.pos += n
	return v
}
func (r *br) u32() int {
	v := r.take(4)
	if v == nil {
		return 0
	}
	n := int(int32(binary.LittleEndian.Uint32(v)))
	if n < 0 || n > len(r.b) {
		r.err = errShort
		return 0
	}
	return n
}
func (r *br) guid() Guid {
	var g Guid
	copy(g[:], r.take(16))
	return g
}
func (r *br) fstring() []byte {
	s := r.pos
	n := r.take(4)
	if n == nil {
		return nil
	}
	l := int(int32(binary.LittleEndian.Uint32(n)))
	if l < 0 {
		l = -l * 2
	}
	r.take(l)
	if r.err != nil {
		return nil
	}
	return r.b[s:r.pos]
}
func (r *br) guids() []Guid {
	n := r.u32()
	var out []Guid
	for i := 0; i < n && r.err == nil; i++ {
		out = append(out, r.guid())
	}
	return out
}

func parseGroup(b []byte, groupType string) (*groupBlob, error) {
	r := &br{b: b}
	g := &groupBlob{ID: r.guid(), name: r.fstring()}
	n := r.u32()
	for i := 0; i < n && r.err == nil; i++ {
		g.Handles = append(g.Handles, handle{r.guid(), r.guid()})
	}
	if r.err != nil {
		return nil, errGroupLayout
	}
	if groupType != "EPalGroupType::Guild" {
		g.rest = b[r.pos:]
		return g, nil
	}
	g.guild = true
	if v := r.take(1); v != nil {
		g.orgType = v[0]
	}
	g.leading = r.take(4)
	g.BaseIDs = r.guids()
	g.unknown1 = r.take(4)
	g.level = r.take(4)
	g.points = r.guids()
	g.guildName = r.fstring()
	g.LastRenamer = r.guid()
	nm := r.u32()
	for i := 0; i < nm && r.err == nil; i++ {
		g.markers = append(g.markers, r.take(60))
	}
	if r.err != nil {
		return nil, errGroupLayout
	}
	tail := r.pos
	if tryNewTail(g, &br{b: b, pos: tail}) {
		return g, nil
	}
	g.Members, g.chestRoles, g.unknownI32, g.rolePerms, g.newTail = nil, nil, nil, nil, false
	r2 := &br{b: b, pos: tail}
	g.Admin = r2.guid()
	n = r2.u32()
	for i := 0; i < n && r2.err == nil; i++ {
		uid := r2.guid()
		s := r2.pos
		r2.take(8)
		r2.fstring()
		if r2.err == nil {
			g.Members = append(g.Members, guildMember{UID: uid, rest: b[s:r2.pos], role: -1})
		}
	}
	g.trailing = r2.take(4)
	if r2.err != nil || r2.pos != len(b) {
		return nil, errGroupLayout
	}
	return g, nil
}

func tryNewTail(g *groupBlob, r *br) bool {
	s := r.pos
	r.take(r.u32())
	g.chestRoles = r.b[s:r.pos]
	g.unknownI32 = r.take(4)
	g.Admin = r.guid()
	n := r.u32()
	g.Members = nil
	for i := 0; i < n && r.err == nil; i++ {
		uid := r.guid()
		ms := r.pos
		r.take(8)
		r.fstring()
		role := r.take(1)
		if r.err == nil {
			g.Members = append(g.Members, guildMember{UID: uid, rest: r.b[ms:r.pos], role: int(role[0])})
		}
	}
	ps := r.pos
	n = r.u32()
	for i := 0; i < n && r.err == nil; i++ {
		r.take(1)
		r.take(r.u32())
	}
	g.rolePerms = r.b[ps:r.pos]
	g.trailing = r.take(4)
	g.newTail = true
	return r.err == nil && r.pos == len(r.b)
}

func appendGuids(b []byte, gs []Guid) []byte {
	b = binary.LittleEndian.AppendUint32(b, uint32(len(gs)))
	for _, g := range gs {
		b = append(b, g[:]...)
	}
	return b
}

func (g *groupBlob) bytes() []byte {
	b := append([]byte(nil), g.ID[:]...)
	b = append(b, g.name...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(g.Handles)))
	for _, h := range g.Handles {
		b = append(b, h.Player[:]...)
		b = append(b, h.Instance[:]...)
	}
	if !g.guild {
		return append(b, g.rest...)
	}
	b = append(b, g.orgType)
	b = append(b, g.leading...)
	b = appendGuids(b, g.BaseIDs)
	b = append(b, g.unknown1...)
	b = append(b, g.level...)
	b = appendGuids(b, g.points)
	b = append(b, g.guildName...)
	b = append(b, g.LastRenamer[:]...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(g.markers)))
	for _, m := range g.markers {
		b = append(b, m...)
	}
	if g.newTail {
		b = append(b, g.chestRoles...)
		b = append(b, g.unknownI32...)
	}
	b = append(b, g.Admin[:]...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(g.Members)))
	for _, m := range g.Members {
		b = append(b, m.UID[:]...)
		if g.newTail {
			b = append(b, m.rest[:len(m.rest)-1]...)
			b = append(b, byte(m.role))
		} else {
			b = append(b, m.rest...)
		}
	}
	if g.newTail {
		b = append(b, g.rolePerms...)
	}
	return append(b, g.trailing...)
}

// guildName decodes the guild's display name.
func (g *groupBlob) displayName() string {
	r := &reader{b: g.guildName}
	s, _ := r.fstring()
	return s
}
