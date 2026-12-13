package oodle

import "encoding/binary"

// The four bit-stream conventions of the format: MSB-first forward (mf) and backward (mb),
// LSB-first forward (lf) and backward (lb). Every reader supplies zero bits past its region and
// tracks exactly how many bits it consumed, so callers can check a stream ends where it should.

func load8BE(data []byte, idx int) uint64 {
	if idx >= 0 && idx+8 <= len(data) {
		return binary.BigEndian.Uint64(data[idx:])
	}
	var v uint64
	for i := 0; i < 8; i++ {
		var b byte
		if j := idx + i; j >= 0 && j < len(data) {
			b = data[j]
		}
		v = v<<8 | uint64(b)
	}
	return v
}

// load8FromEnd: eight bytes ending idx bytes before the end of data; the byte nearest the end is
// the most significant. Missing bytes are zero.
func load8FromEnd(data []byte, idx int) uint64 {
	n := len(data)
	if idx <= n && n-idx >= 8 {
		a := n - idx - 8
		return binary.LittleEndian.Uint64(data[a:])
	}
	var v uint64
	for i := 0; i < 8; i++ {
		var b byte
		if idx+i < n {
			b = data[n-1-idx-i]
		}
		v = v<<8 | uint64(b)
	}
	return v
}

type mf struct {
	data []byte
	bit  int
}

func (r *mf) window() uint64 { return load8BE(r.data, r.bit>>3) << (r.bit & 7) }

func (r *mf) peek(k uint32) uint32 {
	if k == 0 {
		return 0
	}
	return uint32(r.window() >> (64 - k))
}
func (r *mf) consume(k uint32) { r.bit += int(k) }
func (r *mf) read(k uint32) uint32 {
	v := r.peek(k)
	r.consume(k)
	return v
}

// leadingZeros is the number of zero bits before the next one (at most 31); ok is false if the
// next 32 bits are all zero.
func (r *mf) leadingZeros() (uint32, bool) {
	w := r.peek(32)
	if w == 0 {
		return 0, false
	}
	return uint32(lz32(w)), true
}
func (r *mf) bytePos() int  { return (r.bit + 7) / 8 }
func (r *mf) overrun() bool { return r.bit > len(r.data)*8 }

type mb struct {
	data []byte
	bit  int
}

func (r *mb) window() uint64 { return load8FromEnd(r.data, r.bit>>3) << (r.bit & 7) }
func (r *mb) peek(k uint32) uint32 {
	if k == 0 {
		return 0
	}
	return uint32(r.window() >> (64 - k))
}
func (r *mb) consume(k uint32) { r.bit += int(k) }
func (r *mb) read(k uint32) uint32 {
	v := r.peek(k)
	r.consume(k)
	return v
}
func (r *mb) leadingZeros() (uint32, bool) {
	w := r.peek(32)
	if w == 0 {
		return 0, false
	}
	return uint32(lz32(w)), true
}
func (r *mb) bytesUsed() int { return (r.bit + 7) / 8 }
func (r *mb) overrun() bool  { return r.bit > len(r.data)*8 }

// lf: LSB-first forward reader with a 64-bit buffer.
type lf struct {
	data []byte
	pos  int // bytes loaded so far (may exceed len(data): zero fill)
	buf  uint64
	cnt  uint32
}

func newLf(data []byte) *lf {
	r := &lf{data: data}
	r.refill()
	return r
}

func (r *lf) refill() {
	if r.pos >= 0 && r.pos+8 <= len(r.data) {
		r.buf |= binary.LittleEndian.Uint64(r.data[r.pos:]) << r.cnt
		take := (63 - r.cnt) >> 3
		r.pos += int(take)
		r.cnt += take * 8
		return
	}
	for r.cnt <= 56 {
		var b byte
		if r.pos < len(r.data) {
			b = r.data[r.pos]
		}
		r.buf |= uint64(b) << r.cnt
		r.cnt += 8
		r.pos++
	}
}
func (r *lf) bits() uint64 { return r.buf }
func (r *lf) consume(k uint32) {
	r.buf >>= k
	if k > r.cnt {
		r.cnt = 0
	} else {
		r.cnt -= k
	}
}
func (r *lf) read(k uint32) uint32 {
	r.refill()
	v := uint32(r.buf & (1<<k - 1))
	r.consume(k)
	return v
}
func (r *lf) bitsUsed() int { return r.pos*8 - int(r.cnt) }
func (r *lf) bytePos() int  { return (r.bitsUsed() + 7) / 8 }

// lb: LSB-first backward reader with a 64-bit buffer.
type lb struct {
	data []byte
	pos  int
	buf  uint64
	cnt  uint32
}

func newLb(data []byte) *lb {
	r := &lb{data: data}
	r.refill()
	return r
}

func (r *lb) refill() {
	n := len(r.data)
	if n >= r.pos+8 {
		a := n - r.pos - 8
		r.buf |= binary.BigEndian.Uint64(r.data[a:]) << r.cnt
		take := (63 - r.cnt) >> 3
		r.pos += int(take)
		r.cnt += take * 8
		return
	}
	for r.cnt <= 56 {
		var b byte
		if r.pos < n {
			b = r.data[n-1-r.pos]
		}
		r.buf |= uint64(b) << r.cnt
		r.cnt += 8
		r.pos++
	}
}
func (r *lb) bits() uint64 { return r.buf }
func (r *lb) consume(k uint32) {
	r.buf >>= k
	if k > r.cnt {
		r.cnt = 0
	} else {
		r.cnt -= k
	}
}
func (r *lb) read(k uint32) uint32 {
	r.refill()
	v := uint32(r.buf & (1<<k - 1))
	r.consume(k)
	return v
}
func (r *lb) bitsUsed() int  { return r.pos*8 - int(r.cnt) }
func (r *lb) bytesUsed() int { return (r.bitsUsed() + 7) / 8 }
