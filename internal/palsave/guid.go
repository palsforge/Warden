package palsave

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Guid is an Unreal FGuid as stored in a save: four little-endian uint32s.
type Guid [16]byte

// ParseGuid reads the 32-hex-digit form Palworld uses in file names ("1A2B3C4D000…").
func ParseGuid(s string) (Guid, error) {
	var g Guid
	s = strings.ReplaceAll(s, "-", "")
	if len(s) != 32 {
		return g, errors.New("a player ID is 32 hex digits")
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return g, fmt.Errorf("not a player ID: %w", err)
	}
	for i := 0; i < 4; i++ {
		binary.LittleEndian.PutUint32(g[i*4:], binary.BigEndian.Uint32(b[i*4:]))
	}
	return g, nil
}

func (g Guid) String() string {
	var b [16]byte
	for i := 0; i < 4; i++ {
		binary.BigEndian.PutUint32(b[i*4:], binary.LittleEndian.Uint32(g[i*4:]))
	}
	return strings.ToUpper(hex.EncodeToString(b[:]))
}

// IsZero reports an all-zero Guid.
func (g Guid) IsZero() bool { return g == Guid{} }

func guidAt(b []byte, off int) (Guid, bool) {
	var g Guid
	if off < 0 || off+16 > len(b) {
		return g, false
	}
	copy(g[:], b[off:])
	return g, true
}

// guidProp returns the value of a StructProperty Guid.
func guidProp(l *PropList, name string) (Guid, bool) {
	p := l.Get(name)
	if p == nil || p.StructType() != "Guid" {
		return Guid{}, false
	}
	return guidAt(p.ValueBytes(), 0)
}

// containerID reads a PalContainerId struct ({ID: Guid}).
func containerID(l *PropList, name string) (Guid, bool) {
	p := l.Get(name)
	if p == nil || p.StructType() != "PalContainerId" {
		return Guid{}, false
	}
	s, err := p.Open()
	if err != nil {
		return Guid{}, false
	}
	return guidProp(s, "ID")
}

// stringProp reads a StrProperty / NameProperty / EnumProperty value.
func stringProp(l *PropList, name string) string {
	p := l.Get(name)
	if p == nil {
		return ""
	}
	r := &reader{b: p.ValueBytes()}
	s, _ := r.fstring()
	return s
}

// boolProp reads a BoolProperty (its value lives in the tag).
func boolProp(l *PropList, name string) bool {
	p := l.Get(name)
	return p != nil && p.Type == "BoolProperty" && len(p.extra) > 0 && p.extra[0] != 0
}

// byteArray returns the bytes of an ArrayProperty of ByteProperty (after its int32 count).
func byteArray(p *Prop) ([]byte, error) {
	if p == nil || p.Type != "ArrayProperty" {
		return nil, errors.New("not a byte array")
	}
	v := p.ValueBytes()
	if len(v) < 4 || int(binary.LittleEndian.Uint32(v)) != len(v)-4 {
		return nil, errors.New("byte array size mismatch")
	}
	return v[4:], nil
}

func setByteArray(p *Prop, b []byte) {
	v := binary.LittleEndian.AppendUint32(make([]byte, 0, 4+len(b)), uint32(len(b)))
	p.Value, p.Sub, p.Map, p.Arr = append(v, b...), nil, nil, nil
}
