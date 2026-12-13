package oodle

import (
	mbits "math/bits"
	"sort"
)

const (
	huffMaxLen    = 11
	huffTableSize = 1 << huffMaxLen
)

func lz32(v uint32) int { return mbits.LeadingZeros32(v) }

func zigzag(v uint32) int32 { return int32(v>>1) ^ -int32(v&1) }

// readUnary counts zero bits before a one bit.
func readUnary(r *mf) (uint32, error) {
	var total uint32
	for {
		if z, ok := r.leadingZeros(); ok {
			r.consume(z + 1)
			total += z
			if total >= 4096 {
				return 0, corrupt("unary count too large")
			}
			return total, nil
		}
		r.consume(32)
		total += 32
		if total >= 4096 {
			return 0, corrupt("unary count too large")
		}
	}
}

// readTruncatedBinary reads a truncated binary code for an alphabet of x >= 2 values.
func readTruncatedBinary(r *mf, x uint32) uint32 {
	y := uint32(32 - lz32(x-1))
	u := uint32(1)<<y - x
	v := r.peek(y)
	if v>>1 >= u {
		r.consume(y)
		return v - u
	}
	r.consume(y - 1)
	return v >> 1
}

// readSymbolRanges returns the coded symbols in ascending order (exactly ns of them).
func readSymbolRanges(r *mf, ns int, extras []uint32) ([]byte, error) {
	syms := make([]byte, 0, ns)
	sym, used, j := 0, 0, 0
	x := len(extras)
	if x%2 == 1 {
		v := extras[0]
		j = 1
		if v >= 8 {
			return nil, corrupt("symbol range: initial gap exponent")
		}
		sym = int(r.read(v+1)) + 1<<(v+1) - 1
	}
	for i := 0; i < x/2; i++ {
		v1 := extras[j]
		j++
		if v1 >= 9 {
			return nil, corrupt("symbol range: count exponent")
		}
		count := int(r.read(v1)) + 1<<v1
		v2 := extras[j]
		j++
		if v2 >= 8 {
			return nil, corrupt("symbol range: gap exponent")
		}
		gap := int(r.read(v2+1)) + 1<<(v2+1) - 1
		if sym+count > 256 {
			return nil, corrupt("symbol range beyond 255")
		}
		for s := sym; s < sym+count; s++ {
			syms = append(syms, byte(s))
		}
		used += count
		sym += count + gap
	}
	if sym >= 256 || used >= ns || sym+(ns-used) > 256 {
		return nil, corrupt("symbol range: inconsistent")
	}
	for s := sym; s < sym+(ns-used); s++ {
		syms = append(syms, byte(s))
	}
	return syms, nil
}

type lengthLists [huffMaxLen + 1][]byte

func lzOrErr(r *mf) (uint32, error) {
	z, ok := r.leadingZeros()
	if !ok {
		return 0, corrupt("too many leading zero bits")
	}
	return z, nil
}

func readGD(r *mf) (uint32, error) {
	if r.peek(8) == 0 {
		return 0, corrupt("doubled-gamma code starts with eight zero bits")
	}
	z, err := lzOrErr(r)
	if err != nil {
		return 0, err
	}
	r.consume(z + 1)
	rest := r.read(z + 1)
	return 1<<(z+1) + rest - 1, nil
}

func readNew(r *mf, lists *lengthLists) error {
	k := r.read(2)
	ns := int(r.read(8)) + 1
	xcount := 0
	if ns != 256 {
		x := 2 * min(257-ns, ns)
		xcount = int(readTruncatedBinary(r, uint32(x)))
	}
	u := make([]uint32, 0, ns+xcount)
	for i := 0; i < ns+xcount; i++ {
		v, err := readUnary(r)
		if err != nil {
			return err
		}
		if v >= 256 {
			return corrupt("huffman: unary count >= 256")
		}
		u = append(u, v)
	}
	codes, extras := append([]uint32(nil), u[:ns]...), u[ns:]
	if k > 0 {
		for i := range codes {
			f := r.read(k)
			codes[i] = codes[i]<<k | f
		}
	}
	lens := make([]int, 0, ns)
	run := int32(30)
	for _, c := range codes {
		d := zigzag(c)
		l := d + run>>2 + 1
		if l < 1 || l > huffMaxLen {
			return corrupt("huffman: code length out of range")
		}
		lens = append(lens, int(l))
		run += d
	}
	syms, err := readSymbolRanges(r, ns, extras)
	if err != nil {
		return err
	}
	for i, s := range syms {
		lists[lens[i]] = append(lists[lens[i]], s)
	}
	return nil
}

func readOldSparse(r *mf, lists *lengthLists) error {
	ns := int(r.read(8))
	if ns == 0 {
		return corrupt("huffman: empty sparse description")
	}
	if ns == 1 {
		return corrupt("huffman: single-symbol description is not supported")
	}
	cb := r.read(3)
	if cb > 4 {
		return corrupt("huffman: sparse length width")
	}
	for i := 0; i < ns; i++ {
		s := byte(r.read(8))
		l := int(r.read(cb)) + 1
		if l > huffMaxLen {
			return corrupt("huffman: sparse code length")
		}
		lists[l] = append(lists[l], s)
	}
	return nil
}

func readOldDense(r *mf, lists *lengthLists) error {
	k := r.read(2)
	zmax := uint32(20) >> k
	skip := r.read(1) == 1
	sym, coded := 0, 0
	mean4 := int32(32)
	for sym < 256 {
		if skip {
			skip = false
		} else {
			g, err := readGD(r)
			if err != nil {
				return err
			}
			sym += int(g)
			if sym >= 256 {
				break
			}
		}
		n, err := readGD(r)
		if err != nil {
			return err
		}
		if sym+int(n) > 256 {
			return corrupt("huffman: dense group beyond 255")
		}
		coded += int(n)
		for i := 0; i < int(n); i++ {
			z, err := lzOrErr(r)
			if err != nil {
				return err
			}
			if z > zmax {
				return corrupt("huffman: dense code too long")
			}
			r.consume(z + 1)
			f := r.read(k)
			v := z<<k | f
			l := zigzag(v) + (mean4+2)>>2
			if l < 1 || l > huffMaxLen {
				return corrupt("huffman: dense code length out of range")
			}
			mean4 = l + (3*mean4+2)>>2
			lists[l] = append(lists[l], byte(sym))
			sym++
		}
	}
	if sym != 256 || coded < 2 {
		return corrupt("huffman: dense description inconsistent")
	}
	return nil
}

// buildHuffTable makes the decoding table: entry idx holds symbol | len<<8.
func buildHuffTable(lists *lengthLists) ([]uint16, error) {
	entries := make([]uint16, huffTableSize)
	slot := 0
	for l := 1; l <= huffMaxLen; l++ {
		width := 1 << (huffMaxLen - l)
		for _, s := range lists[l] {
			if slot+width > huffTableSize {
				return nil, corrupt("huffman: code space overfull")
			}
			e := uint16(s) | uint16(l)<<8
			for sl := slot; sl < slot+width; sl++ {
				idx := mbits.Reverse32(uint32(sl)) >> (32 - huffMaxLen)
				entries[idx] = e
			}
			slot += width
		}
	}
	if slot != huffTableSize {
		return nil, corrupt("huffman: code space not full")
	}
	return entries, nil
}

func readHuffDescription(r *mf) ([]uint16, error) {
	var lists lengthLists
	var err error
	if r.read(1) == 1 {
		if r.read(1) != 0 {
			return nil, corrupt("huffman: invalid description selector")
		}
		err = readNew(r, &lists)
	} else if r.read(1) == 1 {
		err = readOldDense(r, &lists)
	} else {
		err = readOldSparse(r, &lists)
	}
	if err != nil {
		return nil, err
	}
	if r.overrun() {
		return nil, corrupt("huffman: description runs past the array")
	}
	return buildHuffTable(&lists)
}

func decF(r *lf, t []uint16) byte {
	r.refill()
	e := t[r.bits()&(huffTableSize-1)]
	r.consume(uint32(e >> 8))
	return byte(e)
}

func decB(r *lb, t []uint16) byte {
	r.refill()
	e := t[r.bits()&(huffTableSize-1)]
	r.consume(uint32(e >> 8))
	return byte(e)
}

func decodeThree(region []byte, out []byte, t []uint16) error {
	if len(region) < 2 {
		return corrupt("huffman: payload too short")
	}
	m := int(region[0]) | int(region[1])<<8
	if 2+m > len(region) {
		return corrupt("huffman: stream A length")
	}
	aBytes, bc := region[2:2+m], region[2+m:]
	a, b, c := newLf(aBytes), newLf(bc), newLb(bc)
	i := 0
	for ; i+3 <= len(out); i += 3 {
		out[i] = decF(a, t)
		out[i+1] = decB(c, t)
		out[i+2] = decF(b, t)
	}
	if rem := len(out) - i; rem > 0 {
		out[i] = decF(a, t)
		if rem > 1 {
			out[i+1] = decB(c, t)
		}
	}
	if a.bytePos() != m || b.bytePos()+c.bytesUsed() != len(bc) {
		return corrupt("huffman: bit streams not exactly consumed")
	}
	return nil
}

func huffDecode(body []byte, outLen int, six bool) ([]byte, error) {
	r := &mf{data: body}
	table, err := readHuffDescription(r)
	if err != nil {
		return nil, err
	}
	p := min(r.bytePos(), len(body))
	rest := body[p:]
	out := make([]byte, outLen)
	if !six {
		return out, decodeThree(rest, out, table)
	}
	if len(rest) < 3 {
		return nil, corrupt("huffman: payload too short")
	}
	m := int(rest[0]) | int(rest[1])<<8 | int(rest[2])<<16
	rest = rest[3:]
	if m > len(rest) {
		return nil, corrupt("huffman: six-stream split")
	}
	half := (outLen + 1) / 2
	if err := decodeThree(rest[:m], out[:half], table); err != nil {
		return nil, err
	}
	return out, decodeThree(rest[m:], out[half:], table)
}

// tANS (array type 1).

type tansEntry struct {
	symbol byte
	nbits  uint8
	base   uint16
}

type symWeight struct {
	sym byte
	w   uint32
}

func tansWeights(r *mf) (uint32, []symWeight, error) {
	if r.read(1) != 0 {
		return 0, nil, corrupt("tans: reserved bit set")
	}
	tb := r.read(2) + 8
	tableSize := uint32(1) << tb
	var out []symWeight
	if r.read(1) == 1 {
		q := r.read(3)
		ns := int(r.read(8)) + 1
		if ns < 2 {
			return 0, nil, corrupt("tans: fewer than two symbols")
		}
		xcount := 0
		if ns != 256 {
			xcount = int(readTruncatedBinary(r, uint32(2*min(257-ns, ns))))
		}
		u := make([]uint32, 0, ns+xcount)
		for i := 0; i < ns+xcount; i++ {
			v, err := readUnary(r)
			if err != nil {
				return 0, nil, err
			}
			u = append(u, v)
		}
		codes, extras := u[:ns], u[ns:]
		syms, err := readSymbolRanges(r, ns, extras)
		if err != nil {
			return 0, nil, err
		}
		mean := int64(6)
		var total uint64
		for i, s := range syms {
			wBits := codes[i] + q
			if wBits > 15 {
				return 0, nil, corrupt("tans: weight width")
			}
			v := int64(r.read(wBits)) + 1<<wBits - 1<<q
			a4 := mean >> 2
			limit := 2 * a4
			if v <= limit {
				v = a4 + int64(zigzag(uint32(v)))
			}
			if limit > v {
				limit = v
			}
			w := v + 1
			if w < 1 {
				return 0, nil, corrupt("tans: weight below one")
			}
			mean += limit - a4
			total += uint64(w)
			if total > uint64(tableSize) {
				return 0, nil, corrupt("tans: weights exceed table size")
			}
			out = append(out, symWeight{s, uint32(w)})
		}
		if total != uint64(tableSize) {
			return 0, nil, corrupt("tans: weights do not fill the table")
		}
	} else {
		count := int(r.read(3)) + 1
		bps := uint32(32 - lz32(tb))
		mdb := r.read(bps)
		if mdb < 1 || mdb > tb {
			return 0, nil, corrupt("tans: sparse weight width")
		}
		var seen [256]bool
		var weight, total uint32
		for i := 0; i < count; i++ {
			s := r.read(8)
			if seen[s] {
				return 0, nil, corrupt("tans: repeated symbol")
			}
			seen[s] = true
			weight += r.read(mdb)
			if weight == 0 {
				return 0, nil, corrupt("tans: zero weight")
			}
			total += weight
			if total >= tableSize {
				return 0, nil, corrupt("tans: weights exceed table size")
			}
			out = append(out, symWeight{byte(s), weight})
		}
		s := r.read(8)
		if seen[s] {
			return 0, nil, corrupt("tans: repeated symbol")
		}
		last := tableSize - total
		if last < weight || last <= 1 {
			return 0, nil, corrupt("tans: last weight")
		}
		out = append(out, symWeight{byte(s), last})
		sort.SliceStable(out, func(i, j int) bool { return out[i].sym < out[j].sym })
	}
	if r.overrun() {
		return 0, nil, corrupt("tans: table runs past the array")
	}
	return tb, out, nil
}

func tansTable(tb uint32, weights []symWeight) ([]tansEntry, error) {
	size := 1 << tb
	mask := size - 1
	var singles []byte
	for _, e := range weights {
		if e.w == 1 {
			singles = append(singles, e.sym)
		}
	}
	sStates := size - len(singles)
	table := make([]tansEntry, size)
	for i, s := range singles {
		table[sStates+i] = tansEntry{symbol: s, nbits: uint8(tb)}
	}
	a, rem := sStates/4, sStates%4
	var start, end [4]int
	acc := 0
	for j := 0; j < 4; j++ {
		start[j] = acc
		acc += a
		if j < rem {
			acc++
		}
		end[j] = acc
	}
	cursor := start
	p := 0
	for _, e := range weights {
		if e.w <= 1 {
			continue
		}
		w := int(e.w)
		k := 0
		for j := 0; j < 4; j++ {
			off := (j + 4 - p%4) % 4
			cj := 0
			if w > off {
				cj = (w - off + 3) / 4
			}
			for c := 0; c < cj; c++ {
				if cursor[j] >= end[j] {
					return nil, corrupt("tans: region overflow")
				}
				wv := w + k
				nbits := int(tb) - (mbits.Len(uint(wv)) - 1)
				table[cursor[j]] = tansEntry{symbol: e.sym, nbits: uint8(nbits), base: uint16((wv << nbits) & mask)}
				cursor[j]++
				k++
			}
		}
		p += w
	}
	return table, nil
}

func tansDecode(body []byte, outLen int) ([]byte, error) {
	if outLen < 5 || len(body) < 8 {
		return nil, corrupt("tans: array too small")
	}
	r := &mf{data: body}
	tb, weights, err := tansWeights(r)
	if err != nil {
		return nil, err
	}
	t, err := tansTable(tb, weights)
	if err != nil {
		return nil, err
	}
	p := r.bytePos()
	if p >= len(body) {
		return nil, corrupt("tans: no payload")
	}
	payload := body[p:]
	f, b := newLf(payload), newLb(payload)
	var st [5]int
	st[0] = int(f.read(tb))
	st[1] = int(b.read(tb))
	st[2] = int(f.read(tb))
	st[3] = int(b.read(tb))
	st[4] = int(f.read(tb))
	out := make([]byte, outLen)
	main := outLen - 5
	for i := 0; i < main; {
		fromF := (i/5)%2 == 0
		end := min(i-i%5+5, main)
		for ; i < end; i++ {
			j := i % 5
			if st[j] >= len(t) {
				return nil, corrupt("tans: state out of range")
			}
			e := t[st[j]]
			out[i] = e.symbol
			var bits int
			if fromF {
				f.refill()
				bits = int(f.bits() & (1<<e.nbits - 1))
				f.consume(uint32(e.nbits))
			} else {
				b.refill()
				bits = int(b.bits() & (1<<e.nbits - 1))
				b.consume(uint32(e.nbits))
			}
			st[j] = int(e.base) + bits
		}
	}
	for k, s := range st {
		if s > 255 {
			return nil, corrupt("tans: final state is not a byte")
		}
		out[main+k] = byte(s)
	}
	if p+f.bytePos() != len(body)-b.bytesUsed() {
		return nil, corrupt("tans: bit streams not exactly consumed")
	}
	return out, nil
}
