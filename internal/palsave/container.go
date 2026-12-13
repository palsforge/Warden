// Package palsave reads and edits Palworld save files (Level.sav, Players/<id>.sav).
//
// A .sav file is a 12-byte header (uncompressed size, compressed size, "PlM" or "PlZ", a save
// type byte) and a compressed GVAS document. "PlM" (the game's format since 0.6) is Oodle
// compressed and read with the oodle package; "PlZ" (older saves) is zlib. Warden writes PlM
// with stored (uncompressed) Oodle blocks: valid for the game's decoder, bigger on disk until the
// game saves the world again.
package palsave

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/palsforge/warden/internal/oodle"
)

// Container says how a .sav file was packed.
type Container struct {
	Magic    string // "PlM" or "PlZ"
	SaveType byte
}

// Unpack returns the GVAS bytes inside a .sav file.
func Unpack(b []byte) ([]byte, Container, error) {
	if len(b) < 12 {
		return nil, Container{}, errors.New("save file too short")
	}
	ulen := int(binary.LittleEndian.Uint32(b))
	clen := int(binary.LittleEndian.Uint32(b[4:]))
	c := Container{Magic: string(b[8:11]), SaveType: b[11]}
	data := b[12:]
	switch {
	case c.Magic == "PlM" && c.SaveType == 0x31:
		if clen != len(data) {
			return nil, c, fmt.Errorf("save file: header says %d compressed bytes, file has %d", clen, len(data))
		}
		out, used, err := oodle.Decode(data, ulen)
		if err != nil {
			return nil, c, err
		}
		if used != len(data) {
			return nil, c, fmt.Errorf("save file: %d bytes after the compressed stream", len(data)-used)
		}
		return out, c, nil
	case c.Magic == "PlZ" && (c.SaveType == 0x31 || c.SaveType == 0x32):
		out, err := inflate(data)
		if err == nil && c.SaveType == 0x32 {
			out, err = inflate(out)
		}
		if err != nil {
			return nil, c, err
		}
		if len(out) != ulen {
			return nil, c, fmt.Errorf("save file: unpacked to %d bytes, header says %d", len(out), ulen)
		}
		return out, c, nil
	}
	return nil, c, fmt.Errorf("save file: unknown format %q type 0x%02x", c.Magic, c.SaveType)
}

func inflate(b []byte) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 1<<31))
}

// Pack writes GVAS bytes as a PlM .sav file (stored Oodle blocks).
func Pack(gvas []byte) []byte {
	body := oodle.EncodeStored(gvas)
	out := make([]byte, 12, 12+len(body))
	binary.LittleEndian.PutUint32(out, uint32(len(gvas)))
	binary.LittleEndian.PutUint32(out[4:], uint32(len(body)))
	copy(out[8:], "PlM")
	out[11] = 0x31
	return append(out, body...)
}
