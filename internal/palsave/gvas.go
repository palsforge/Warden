package palsave

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf16"
)

// A GVAS document (Unreal Engine's save-game format), read lazily: every property keeps its
// tag and value bytes exactly as read, and only the parts an edit needs are opened up. Writing
// it back without changes gives the same bytes.

// Doc is a parsed GVAS file.
type Doc struct {
	Header  []byte // everything before the first property (versions, engine, class name)
	Props   *PropList
	Trailer []byte // after the final "None" (usually four zero bytes)
}

// Prop is one property: its tag and its value.
type Prop struct {
	Name  string
	Type  string
	head  []byte // name and type FStrings, as read
	index []byte // the ArrayIndex int32, as read
	extra []byte // the type-specific tag fields and the property-GUID flag (and GUID), as read
	Value []byte // the value, exactly Size bytes; nil while Sub/Map is open
	Sub   *PropList
	Map   *MapValue
	Arr   *ArrayValue
}

// PropList is a property list ended by "None".
type PropList struct {
	Props []*Prop
	none  []byte // the "None" FString, as read
}

// Get returns the first property called name.
func (l *PropList) Get(name string) *Prop {
	if l == nil {
		return nil
	}
	for _, p := range l.Props {
		if p.Name == name {
			return p
		}
	}
	return nil
}

type reader struct {
	b   []byte
	pos int
}

var errShort = errors.New("gvas: data ends early")

func (r *reader) need(n int) error {
	if n < 0 || r.pos+n > len(r.b) {
		return errShort
	}
	return nil
}

func (r *reader) i32() (int32, error) {
	if err := r.need(4); err != nil {
		return 0, err
	}
	v := int32(binary.LittleEndian.Uint32(r.b[r.pos:]))
	r.pos += 4
	return v, nil
}

func (r *reader) take(n int) ([]byte, error) {
	if err := r.need(n); err != nil {
		return nil, err
	}
	v := r.b[r.pos : r.pos+n]
	r.pos += n
	return v, nil
}

// fstring reads an Unreal FString: int32 length (negative for UTF-16), NUL-terminated.
func (r *reader) fstring() (string, error) {
	n, err := r.i32()
	if err != nil {
		return "", err
	}
	switch {
	case n == 0:
		return "", nil
	case n > 0:
		if n > 1<<24 {
			return "", fmt.Errorf("gvas: string of %d bytes", n)
		}
		b, err := r.take(int(n))
		if err != nil {
			return "", err
		}
		return string(bytes.TrimSuffix(b, []byte{0})), nil
	default:
		if n < -(1 << 23) {
			return "", fmt.Errorf("gvas: string of %d units", -n)
		}
		b, err := r.take(int(-n) * 2)
		if err != nil {
			return "", err
		}
		u := make([]uint16, 0, -n)
		for i := 0; i+1 < len(b); i += 2 {
			u = append(u, binary.LittleEndian.Uint16(b[i:]))
		}
		if len(u) > 0 && u[len(u)-1] == 0 {
			u = u[:len(u)-1]
		}
		return string(utf16.Decode(u)), nil
	}
}

// Parse reads a decompressed GVAS file.
func Parse(b []byte) (*Doc, error) {
	r := &reader{b: b}
	if len(b) < 4 || string(b[:4]) != "GVAS" {
		return nil, errors.New("gvas: not a GVAS file")
	}
	r.pos = 4
	saveVer, err := r.i32()
	if err != nil {
		return nil, err
	}
	if _, err := r.i32(); err != nil { // UE4 package version
		return nil, err
	}
	if saveVer >= 3 {
		ue5, err := r.i32()
		if err != nil {
			return nil, err
		}
		if ue5 >= 1012 {
			return nil, fmt.Errorf("gvas: UE5 package version %d uses property tags this reader doesn't know", ue5)
		}
	}
	if _, err := r.take(10); err != nil { // engine major, minor, patch (u16 each), changelist (u32)
		return nil, err
	}
	if _, err := r.fstring(); err != nil { // branch
		return nil, err
	}
	if _, err := r.i32(); err != nil { // custom version format
		return nil, err
	}
	n, err := r.i32()
	if err != nil {
		return nil, err
	}
	if n < 0 || n > 4096 {
		return nil, errors.New("gvas: implausible custom version count")
	}
	if _, err := r.take(int(n) * 20); err != nil {
		return nil, err
	}
	if _, err := r.fstring(); err != nil { // save game class
		return nil, err
	}
	d := &Doc{Header: b[:r.pos]}
	if d.Props, err = r.propList(len(b)); err != nil {
		return nil, err
	}
	d.Trailer = b[r.pos:]
	return d, nil
}

// propList reads properties until "None", not past end.
func (r *reader) propList(end int) (*PropList, error) {
	l := &PropList{}
	for {
		if r.pos >= end {
			return nil, errShort
		}
		start := r.pos
		name, err := r.fstring()
		if err != nil {
			return nil, err
		}
		if name == "None" {
			l.none = r.b[start:r.pos]
			return l, nil
		}
		typ, err := r.fstring()
		if err != nil {
			return nil, err
		}
		p := &Prop{Name: name, Type: typ, head: r.b[start:r.pos]}
		size, err := r.i32()
		if err != nil {
			return nil, err
		}
		if p.index, err = r.take(4); err != nil {
			return nil, err
		}
		es := r.pos
		switch typ {
		case "StructProperty":
			if _, err = r.fstring(); err == nil {
				_, err = r.take(16)
			}
		case "BoolProperty":
			_, err = r.take(1)
		case "ByteProperty", "EnumProperty", "ArrayProperty", "SetProperty":
			_, err = r.fstring()
		case "MapProperty":
			if _, err = r.fstring(); err == nil {
				_, err = r.fstring()
			}
		}
		if err != nil {
			return nil, err
		}
		g, err := r.take(1)
		if err != nil {
			return nil, err
		}
		if g[0] == 1 {
			if _, err := r.take(16); err != nil {
				return nil, err
			}
		} else if g[0] != 0 {
			return nil, fmt.Errorf("gvas: property %q: bad GUID flag", name)
		}
		p.extra = r.b[es:r.pos]
		if size < 0 || r.pos+int(size) > end {
			return nil, fmt.Errorf("gvas: property %q: size %d runs past its parent", name, size)
		}
		p.Value, _ = r.take(int(size))
		l.Props = append(l.Props, p)
	}
}

// StructType is a StructProperty's struct name ("" for other types).
func (p *Prop) StructType() string {
	if p.Type != "StructProperty" {
		return ""
	}
	r := &reader{b: p.extra}
	s, _ := r.fstring()
	return s
}

// tagStrings returns the FStrings in the tag after the size (inner/key/value type names).
func (p *Prop) tagStrings() []string {
	r := &reader{b: p.extra}
	var out []string
	n := 0
	switch p.Type {
	case "ByteProperty", "EnumProperty", "ArrayProperty", "SetProperty", "StructProperty":
		n = 1
	case "MapProperty":
		n = 2
	}
	for i := 0; i < n; i++ {
		s, err := r.fstring()
		if err != nil {
			break
		}
		out = append(out, s)
	}
	return out
}

// Open parses a StructProperty's value as a property list (for structs that are serialised as
// properties, not natively like Guid or Vector).
func (p *Prop) Open() (*PropList, error) {
	if p.Sub != nil {
		return p.Sub, nil
	}
	if p.Type != "StructProperty" {
		return nil, fmt.Errorf("gvas: %q is a %s, not a struct", p.Name, p.Type)
	}
	l, err := parsePropListExact(p.Value)
	if err != nil {
		return nil, fmt.Errorf("gvas: %q: %w", p.Name, err)
	}
	p.Sub, p.Value = l, nil
	return l, nil
}

func parsePropListExact(b []byte) (*PropList, error) {
	r := &reader{b: b}
	l, err := r.propList(len(b))
	if err != nil {
		return nil, err
	}
	if r.pos != len(b) {
		return nil, fmt.Errorf("%d bytes left after the property list", len(b)-r.pos)
	}
	return l, nil
}

// Elem says how a map key or value, or an array element, is serialised.
type Elem int

const (
	ElemGuid  Elem = iota // a native 16-byte Guid
	ElemProps             // a property list ended by "None"
	ElemFString
	ElemInt32
	ElemInt64
	ElemByte
)

// MapValue is an opened MapProperty.
type MapValue struct {
	prefix  []byte // the int32 count of keys to remove (and those keys, always none here)
	Entries []*MapEntry
	k, v    Elem
}

// MapEntry is one key and value. A props-kind key or value can be opened with OpenKey/OpenValue.
type MapEntry struct {
	Key, Value       []byte
	KeyList, ValList *PropList
}

// OpenValue parses the entry's value as a property list.
func (e *MapEntry) OpenValue() (*PropList, error) {
	if e.ValList == nil {
		l, err := parsePropListExact(e.Value)
		if err != nil {
			return nil, err
		}
		e.ValList, e.Value = l, nil
	}
	return e.ValList, nil
}

// OpenKey parses the entry's key as a property list.
func (e *MapEntry) OpenKey() (*PropList, error) {
	if e.KeyList == nil {
		l, err := parsePropListExact(e.Key)
		if err != nil {
			return nil, err
		}
		e.KeyList, e.Key = l, nil
	}
	return e.KeyList, nil
}

func elemFor(typ string, hint Elem) (Elem, error) {
	switch typ {
	case "StructProperty":
		return hint, nil
	case "NameProperty", "StrProperty", "EnumProperty":
		return ElemFString, nil
	case "IntProperty", "UInt32Property", "FloatProperty":
		return ElemInt32, nil
	case "Int64Property", "UInt64Property", "DoubleProperty":
		return ElemInt64, nil
	case "BoolProperty", "ByteProperty":
		return ElemByte, nil
	}
	return 0, fmt.Errorf("gvas: map element type %s not handled", typ)
}

func (r *reader) elem(e Elem, end int) error {
	switch e {
	case ElemGuid:
		_, err := r.take(16)
		return err
	case ElemProps:
		_, err := r.propList(end)
		return err
	case ElemFString:
		_, err := r.fstring()
		return err
	case ElemInt32:
		_, err := r.take(4)
		return err
	case ElemInt64:
		_, err := r.take(8)
		return err
	case ElemByte:
		_, err := r.take(1)
		return err
	}
	return errors.New("gvas: unknown element kind")
}

// OpenMap parses a MapProperty's entries. keyHint and valHint say how struct keys and values are
// serialised (the tag only says "StructProperty").
func (p *Prop) OpenMap(keyHint, valHint Elem) (*MapValue, error) {
	if p.Map != nil {
		return p.Map, nil
	}
	if p.Type != "MapProperty" {
		return nil, fmt.Errorf("gvas: %q is a %s, not a map", p.Name, p.Type)
	}
	ts := p.tagStrings()
	if len(ts) != 2 {
		return nil, fmt.Errorf("gvas: %q: bad map tag", p.Name)
	}
	ke, err := elemFor(ts[0], keyHint)
	if err != nil {
		return nil, err
	}
	ve, err := elemFor(ts[1], valHint)
	if err != nil {
		return nil, err
	}
	r := &reader{b: p.Value}
	rm, err := r.i32()
	if err != nil {
		return nil, err
	}
	if rm != 0 {
		return nil, fmt.Errorf("gvas: %q: map with removed keys", p.Name)
	}
	m := &MapValue{prefix: p.Value[:4], k: ke, v: ve}
	n, err := r.i32()
	if err != nil {
		return nil, err
	}
	if n < 0 || int(n) > len(p.Value) {
		return nil, fmt.Errorf("gvas: %q: implausible entry count", p.Name)
	}
	for i := 0; i < int(n); i++ {
		ks := r.pos
		if err := r.elem(ke, len(p.Value)); err != nil {
			return nil, fmt.Errorf("gvas: %q entry %d key: %w", p.Name, i, err)
		}
		vs := r.pos
		if err := r.elem(ve, len(p.Value)); err != nil {
			return nil, fmt.Errorf("gvas: %q entry %d value: %w", p.Name, i, err)
		}
		m.Entries = append(m.Entries, &MapEntry{Key: p.Value[ks:vs], Value: p.Value[vs:r.pos]})
	}
	if r.pos != len(p.Value) {
		return nil, fmt.Errorf("gvas: %q: %d bytes left after the map", p.Name, len(p.Value)-r.pos)
	}
	p.Map, p.Value = m, nil
	return m, nil
}

// ArrayValue is an opened ArrayProperty of structs.
type ArrayValue struct {
	proto    []byte // the element tag: name, type, size, index, struct name, GUID, flag
	protoHdr []byte // the part of proto before the size field
	protoIdx []byte
	protoExt []byte
	Elems    [][]byte
	Lists    []*PropList // opened elements (same index as Elems), nil if not opened
	kind     Elem
}

// OpenStructArray parses an ArrayProperty of StructProperty whose elements are property lists
// (kind ElemProps) or Guids (kind ElemGuid).
func (p *Prop) OpenStructArray(kind Elem) (*ArrayValue, error) {
	if p.Arr != nil {
		return p.Arr, nil
	}
	ts := p.tagStrings()
	if p.Type != "ArrayProperty" || len(ts) != 1 || ts[0] != "StructProperty" {
		return nil, fmt.Errorf("gvas: %q is not an array of structs", p.Name)
	}
	r := &reader{b: p.Value}
	n, err := r.i32()
	if err != nil {
		return nil, err
	}
	a := &ArrayValue{kind: kind}
	ps := r.pos
	if _, err := r.fstring(); err != nil {
		return nil, err
	}
	if _, err := r.fstring(); err != nil {
		return nil, err
	}
	a.protoHdr = p.Value[ps:r.pos]
	size, err := r.i32()
	if err != nil {
		return nil, err
	}
	if a.protoIdx, err = r.take(4); err != nil {
		return nil, err
	}
	es := r.pos
	if _, err := r.fstring(); err != nil {
		return nil, err
	}
	if _, err := r.take(17); err != nil {
		return nil, err
	}
	if p.Value[r.pos-1] == 1 {
		if _, err := r.take(16); err != nil {
			return nil, err
		}
	}
	a.protoExt = p.Value[es:r.pos]
	if r.pos+int(size) != len(p.Value) {
		return nil, fmt.Errorf("gvas: %q: array size mismatch", p.Name)
	}
	if n < 0 || int(n) > len(p.Value) {
		return nil, fmt.Errorf("gvas: %q: implausible element count", p.Name)
	}
	for i := 0; i < int(n); i++ {
		s := r.pos
		if err := r.elem(kind, len(p.Value)); err != nil {
			return nil, fmt.Errorf("gvas: %q element %d: %w", p.Name, i, err)
		}
		a.Elems = append(a.Elems, p.Value[s:r.pos])
	}
	if r.pos != len(p.Value) {
		return nil, fmt.Errorf("gvas: %q: bytes left after the array", p.Name)
	}
	a.Lists = make([]*PropList, len(a.Elems))
	p.Arr, p.Value = a, nil
	return a, nil
}

// OpenElem parses element i as a property list.
func (a *ArrayValue) OpenElem(i int) (*PropList, error) {
	if a.Lists[i] == nil {
		l, err := parsePropListExact(a.Elems[i])
		if err != nil {
			return nil, err
		}
		a.Lists[i] = l
	}
	return a.Lists[i], nil
}

// Remove drops element i.
func (a *ArrayValue) Remove(i int) {
	a.Elems = append(a.Elems[:i:i], a.Elems[i+1:]...)
	a.Lists = append(a.Lists[:i:i], a.Lists[i+1:]...)
}

// Writing.

func appendI32(b []byte, v int32) []byte { return binary.LittleEndian.AppendUint32(b, uint32(v)) }

// Bytes serialises the document.
func (d *Doc) Bytes() []byte {
	out := append([]byte(nil), d.Header...)
	out = d.Props.appendTo(out)
	return append(out, d.Trailer...)
}

func (l *PropList) appendTo(b []byte) []byte {
	for _, p := range l.Props {
		b = p.appendTo(b)
	}
	if l.none == nil {
		return append(b, 5, 0, 0, 0, 'N', 'o', 'n', 'e', 0)
	}
	return append(b, l.none...)
}

// Bytes serialises the list (with its "None").
func (l *PropList) Bytes() []byte { return l.appendTo(nil) }

// ValueBytes is the property's value as it will be written.
func (p *Prop) ValueBytes() []byte {
	switch {
	case p.Sub != nil:
		return p.Sub.appendTo(nil)
	case p.Map != nil:
		return p.Map.appendTo(nil)
	case p.Arr != nil:
		return p.Arr.appendTo(nil)
	}
	return p.Value
}

func (p *Prop) appendTo(b []byte) []byte {
	v := p.ValueBytes()
	b = append(b, p.head...)
	b = appendI32(b, int32(len(v)))
	b = append(b, p.index...)
	b = append(b, p.extra...)
	return append(b, v...)
}

func (m *MapValue) appendTo(b []byte) []byte {
	b = append(b, m.prefix...)
	b = appendI32(b, int32(len(m.Entries)))
	for _, e := range m.Entries {
		if e.KeyList != nil {
			b = e.KeyList.appendTo(b)
		} else {
			b = append(b, e.Key...)
		}
		if e.ValList != nil {
			b = e.ValList.appendTo(b)
		} else {
			b = append(b, e.Value...)
		}
	}
	return b
}

func (a *ArrayValue) appendTo(b []byte) []byte {
	var body []byte
	for i, e := range a.Elems {
		if a.Lists[i] != nil {
			body = a.Lists[i].appendTo(body)
		} else {
			body = append(body, e...)
		}
	}
	b = appendI32(b, int32(len(a.Elems)))
	b = append(b, a.protoHdr...)
	b = appendI32(b, int32(len(body)))
	b = append(b, a.protoIdx...)
	b = append(b, a.protoExt...)
	return append(b, body...)
}

// Remove drops the property list entry.
func (l *PropList) Remove(p *Prop) {
	for i, q := range l.Props {
		if q == p {
			l.Props = append(l.Props[:i:i], l.Props[i+1:]...)
			return
		}
	}
}
