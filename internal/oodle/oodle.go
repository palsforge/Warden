// Package oodle reads the block-compressed streams Palworld uses for its saves since version 0.6
// ("PlM" files: the codec family usually called Kraken / Mermaid / Selkie) and writes streams of
// stored blocks, which every decoder of the format accepts.
//
// The decoder is a Go port of lztans (https://github.com/patodois/lztans, MIT OR Apache-2.0,
// used here under MIT; see LICENSE-lztans in this folder), which was written from a prose
// description of the format, not from any existing decoder's source. Kraken and Mermaid/Selkie are
// supported; Leviathan, LZNA, BitKnit and checksummed blocks are refused. "Kraken", "Mermaid",
// "Selkie" and "Leviathan" are used as format names only; this package is not affiliated with
// their owners.
package oodle

import (
	"errors"
	"fmt"
)

const (
	blockSize    = 262_144
	subchunkSize = 131_072
)

// ErrTruncated: the input ended before the stream was complete.
var ErrTruncated = errors.New("oodle: input ended unexpectedly")

var errTruncated = ErrTruncated

// CorruptError says which rule of the format the stream breaks.
type CorruptError struct{ What string }

func (e *CorruptError) Error() string { return "oodle: corrupt stream: " + e.What }

func corrupt(what string) error { return &CorruptError{what} }

// UnsupportedError: a feature this package doesn't decode.
type UnsupportedError struct{ What string }

func (e *UnsupportedError) Error() string { return "oodle: unsupported: " + e.What }

const (
	codecKraken  = 0x06
	codecMermaid = 0x0A
)

// Decode decodes src into a buffer of exactly size bytes (the size is stored outside the
// stream) and returns it with the number of input bytes the stream used.
func Decode(src []byte, size int) (out []byte, used int, err error) {
	if size < 0 || size > 1<<31 {
		return nil, 0, fmt.Errorf("oodle: implausible size %d", size)
	}
	defer func() {
		if r := recover(); r != nil { // a decoder bug must never take the program down
			out, used, err = nil, 0, fmt.Errorf("oodle: decoder fault: %v", r)
		}
	}()
	dst := make([]byte, size)
	ip, produced, base := 0, 0, 0
	for produced < size {
		left := min(size-produced, blockSize)
		if ip+2 > len(src) {
			return nil, 0, errTruncated
		}
		b0, b1 := src[ip], src[ip+1]
		ip += 2
		if b0&0x0F != 0x0C || b0&0x30 != 0 {
			return nil, 0, corrupt("bad block header")
		}
		if b1&0x80 != 0 {
			return nil, 0, &UnsupportedError{"checksummed blocks"}
		}
		codec := b1 & 0x7F
		switch codec {
		case codecKraken, codecMermaid:
		case 0x0C:
			return nil, 0, &UnsupportedError{"Leviathan blocks"}
		case 0x05, 0x0B:
			return nil, 0, &UnsupportedError{"LZNA and BitKnit codecs"}
		default:
			return nil, 0, corrupt("unknown codec id")
		}
		if b0&0x80 != 0 {
			base = produced
		}
		if b0&0x40 != 0 { // stored
			if ip+left > len(src) {
				return nil, 0, errTruncated
			}
			copy(dst[produced:], src[ip:ip+left])
			ip += left
			produced += left
			continue
		}
		if ip+3 > len(src) {
			return nil, 0, errTruncated
		}
		v := int(src[ip])<<16 | int(src[ip+1])<<8 | int(src[ip+2])
		ip += 3
		qsize := v & 0x3FFFF
		switch {
		case qsize != 0x3FFFF:
			if ip+qsize+1 > len(src) {
				return nil, 0, errTruncated
			}
			payload := src[ip : ip+qsize+1]
			ip += qsize + 1
			if err := decodePayload(payload, codec, dst, produced, left, base); err != nil {
				if errors.Is(err, errTruncated) {
					return nil, 0, corrupt("field runs past its enclosing region")
				}
				return nil, 0, err
			}
		case v>>18 == 1: // memset
			if ip >= len(src) {
				return nil, 0, errTruncated
			}
			fill := src[ip]
			ip++
			for i := produced; i < produced+left; i++ {
				dst[i] = fill
			}
		default:
			return nil, 0, corrupt("bad quantum header")
		}
		produced += left
	}
	return dst, ip, nil
}

func decodePayload(payload []byte, codec byte, dst []byte, blockStart, left, base int) error {
	q, d := 0, 0
	wk := &work{}
	for d < left {
		subLen := min(left-d, subchunkSize)
		if len(payload)-q < 4 {
			return errTruncated
		}
		h := int(payload[q])<<16 | int(payload[q+1])<<8 | int(payload[q+2])
		start := blockStart + d
		if h&0x80_0000 == 0 {
			arr, used, err := readArray(payload[q:], subLen, 0, wk)
			if err != nil {
				return err
			}
			if len(arr) != subLen {
				return corrupt("entropy sub-chunk has the wrong size")
			}
			copy(dst[start:start+subLen], arr)
			q += used
		} else {
			mode := uint32(h>>19) & 0xF
			n := h & 0x7_FFFF
			if q+3+n > len(payload) {
				return errTruncated
			}
			body := payload[q+3 : q+3+n]
			switch {
			case n < subLen:
				pl := place{base: base, start: start, end: start + subLen}
				var err error
				if codec == codecKraken {
					err = krakenDecode(body, mode, dst, pl, wk)
				} else {
					err = mermaidDecode(body, mode, dst, pl, wk)
				}
				if err != nil {
					return err
				}
			case n == subLen && mode == 0:
				copy(dst[start:start+subLen], body)
			default:
				return corrupt("bad sub-chunk header")
			}
			q += 3 + n
		}
		d += subLen
	}
	if q != len(payload) {
		return corrupt("quantum payload not exactly consumed")
	}
	return nil
}

// EncodeStored writes data as a stream of stored (uncompressed) blocks, each 262,144 output bytes
// and independent of the others: header 0xCC (block marker, window restart, stored) and the
// Mermaid codec id, then the bytes. It is larger than a compressed stream but is valid input for
// any decoder of the format, and the game compresses the world again at its next save.
func EncodeStored(data []byte) []byte {
	out := make([]byte, 0, len(data)+2*(len(data)/blockSize+1))
	for p := 0; p < len(data); p += blockSize {
		end := min(p+blockSize, len(data))
		out = append(out, 0xCC, codecMermaid)
		out = append(out, data[p:end]...)
	}
	return out
}
