package oodle

// LZ sub-chunks: the parts shared by Kraken and Mermaid, then each codec.

type place struct{ base, start, end int }

func (p place) subLen() int { return p.end - p.start }

type win struct{ base, limit int }

func copyMatch(out []byte, p, dist, n int, pl place, limit int) error {
	if p < pl.base || dist <= 0 || dist > p-pl.base {
		return corrupt("match reaches before the window")
	}
	if n > limit-p {
		return corrupt("match runs past the end of its sub-chunk")
	}
	if dist < 8 && n > dist {
		return corrupt("overlapping match with distance below 8")
	}
	if dist >= n {
		copy(out[p:p+n], out[p-dist:p-dist+n])
		return nil
	}
	for done := 0; done < n; {
		k := min(dist, n-done)
		copy(out[p+done:p+done+k], out[p-dist+done:p-dist+done+k])
		done += k
	}
	return nil
}

func copyRaw(out []byte, p int, lit []byte, cur *int, n, limit int) error {
	if n < 0 || n > limit-p || n > len(lit)-*cur {
		return corrupt("literal run beyond its array or sub-chunk")
	}
	copy(out[p:p+n], lit[*cur:*cur+n])
	*cur += n
	return nil
}

func copyDelta(out []byte, p int, lit []byte, cur *int, n, dist int, w win) error {
	if n == 0 {
		return nil
	}
	if n < 0 || n > w.limit-p || n > len(lit)-*cur {
		return corrupt("literal run beyond its array or sub-chunk")
	}
	if dist < 8 && n > dist {
		return corrupt("delta literal run longer than a last distance below 8")
	}
	if dist <= 0 || p < w.base || dist > p-w.base {
		return corrupt("delta literal reaches before the window")
	}
	src := lit[*cur : *cur+n]
	for i, s := range src {
		out[p+i] = s + out[p+i-dist]
	}
	*cur += n
	return nil
}

// rawPrefix: at window position 0 a sub-chunk starts with eight raw bytes.
func rawPrefix(body, out []byte, pl place) (int, error) {
	if pl.start != pl.base {
		return 0, nil
	}
	if pl.subLen() < 8 {
		return 0, corrupt("sub-chunk too short for its eight raw bytes")
	}
	if len(body) < 8 {
		return 0, errTruncated
	}
	copy(out[pl.start:pl.start+8], body[:8])
	return 8, nil
}

type sideStreams struct {
	offsets []int
	lens    []uint32
}

func readSideStreams(src, oc, ox []byte, scale uint32, lc []byte) (*sideStreams, error) {
	if len(src) == 0 {
		return nil, errTruncated
	}
	fwd, bwd := &mf{data: src}, &mb{data: src}
	z, ok := bwd.leadingZeros()
	if !ok {
		return nil, corrupt("long-length count")
	}
	if z > 10 {
		return nil, corrupt("too many long lengths")
	}
	bwd.consume(z)
	nLong := int(bwd.read(z+1)) - 1
	if nLong > 512 {
		return nil, corrupt("too many long lengths")
	}
	offsets := make([]int, 0, len(oc))
	for i, c := range oc {
		rd := func(k uint32) uint64 {
			if i%2 == 0 {
				return uint64(fwd.read(k))
			}
			return uint64(bwd.read(k))
		}
		var dist uint64
		if scale == 0 {
			if c < 0xF0 {
				n := uint32(c>>4) + 4
				m := uint64(1)<<n + rd(n)
				dist = m<<4 + uint64(c&15) - 248
			} else {
				n := uint32(c-0xF0) + 4
				m := uint64(1)<<n + rd(n)
				low := rd(12)
				dist = 8_322_816 + m<<12 + low
			}
		} else {
			nb := uint32(c >> 3)
			if nb > 26 {
				return nil, corrupt("scaled offset: too many bits")
			}
			o := uint64(8+c&7)<<nb | rd(nb)
			od := o - 8
			d := od
			if scale != 1 {
				if i >= len(ox) {
					return nil, corrupt("offset extras")
				}
				d = od*uint64(scale) + uint64(ox[i])
			}
			if d == 0 {
				return nil, corrupt("scaled offset: zero distance")
			}
			dist = d
		}
		if dist > 1<<40 {
			return nil, corrupt("offset too large")
		}
		offsets = append(offsets, int(dist))
	}
	longs := make([]uint32, 0, max(nLong, 0))
	for i := 0; i < nLong; i++ {
		var z uint32
		var ok bool
		if i%2 == 0 {
			z, ok = fwd.leadingZeros()
		} else {
			z, ok = bwd.leadingZeros()
		}
		if !ok {
			return nil, corrupt("long length code")
		}
		if z > 12 {
			return nil, corrupt("long length code too long")
		}
		var v uint32
		if i%2 == 0 {
			fwd.consume(z)
			v = fwd.read(z + 7)
		} else {
			bwd.consume(z)
			v = bwd.read(z + 7)
		}
		longs = append(longs, v-64)
	}
	if fwd.overrun() || bwd.overrun() || fwd.bytePos()+bwd.bytesUsed() != len(src) {
		return nil, corrupt("offset/length bit streams not exactly consumed")
	}
	lens := make([]uint32, 0, len(lc))
	li := 0
	for _, b := range lc {
		v := uint32(b)
		if b == 255 {
			if li >= len(longs) {
				return nil, corrupt("long lengths exhausted")
			}
			v = longs[li] + 255
			li++
		}
		lens = append(lens, v+3)
	}
	if li != len(longs) {
		return nil, corrupt("unused long lengths")
	}
	return &sideStreams{offsets, lens}, nil
}

func krakenDecode(body []byte, mode uint32, out []byte, pl place, wk *work) error {
	if mode > 1 {
		return corrupt("kraken: invalid mode")
	}
	subLen := pl.subLen()
	pos, err := rawPrefix(body, out, pl)
	if err != nil {
		return err
	}
	p := pl.start + pos
	if pos >= len(body) {
		return errTruncated
	}
	if body[pos]&0x80 != 0 {
		return corrupt("kraken: literal array with bit 7 set")
	}
	lit, n, err := readArray(body[pos:], subLen, 0, wk)
	if err != nil {
		return err
	}
	pos += n
	cmd, n, err := readArray(body[pos:], subLen, 0, wk)
	if err != nil {
		return err
	}
	pos += n
	if len(body)-pos < 3 {
		return errTruncated
	}
	var scale uint32
	if x := body[pos]; x&0x80 != 0 {
		pos++
		scale = uint32(x) - 127
	}
	oc, n, err := readArray(body[pos:], len(cmd), 0, wk)
	if err != nil {
		return err
	}
	pos += n
	var ox []byte
	if scale >= 2 {
		a, n, err := readArray(body[pos:], len(oc), 0, wk)
		if err != nil {
			return err
		}
		pos += n
		if len(a) != len(oc) {
			return corrupt("kraken: offset extras length")
		}
		ox = a
	}
	lc, n, err := readArray(body[pos:], subLen>>2, 0, wk)
	if err != nil {
		return err
	}
	pos += n
	side, err := readSideStreams(body[pos:], oc, ox, scale, lc)
	if err != nil {
		return err
	}
	delta := mode == 0
	end := pl.end
	w := win{pl.base, end}
	recent := [3]int{8, 8, 8}
	lo := 8
	litCur, offCur, lenCur := 0, 0, 0
	for _, f := range cmd {
		litN := int(f & 3)
		mlen := int(f>>2) & 15
		oidx := int(f >> 6)
		if litN == 3 {
			if lenCur >= len(side.lens) {
				return corrupt("kraken: lengths exhausted")
			}
			litN = int(side.lens[lenCur])
			lenCur++
		}
		if delta {
			err = copyDelta(out, p, lit, &litCur, litN, lo, w)
		} else {
			err = copyRaw(out, p, lit, &litCur, litN, end)
		}
		if err != nil {
			return err
		}
		p += litN
		var dist int
		if oidx == 3 {
			if offCur >= len(side.offsets) {
				return corrupt("kraken: offsets exhausted")
			}
			dist = side.offsets[offCur]
			offCur++
			recent = [3]int{dist, recent[0], recent[1]}
		} else {
			dist = recent[oidx]
			switch oidx {
			case 1:
				recent[0], recent[1] = recent[1], recent[0]
			case 2:
				recent = [3]int{recent[2], recent[0], recent[1]}
			}
		}
		lo = dist
		if mlen == 15 {
			if lenCur >= len(side.lens) {
				return corrupt("kraken: lengths exhausted")
			}
			mlen = 14 + int(side.lens[lenCur])
			lenCur++
		} else {
			mlen += 2
		}
		if err := copyMatch(out, p, dist, mlen, pl, end); err != nil {
			return err
		}
		p += mlen
	}
	rest := end - p
	if delta {
		err = copyDelta(out, p, lit, &litCur, rest, lo, w)
	} else {
		err = copyRaw(out, p, lit, &litCur, rest, end)
	}
	if err != nil {
		return err
	}
	if litCur != len(lit) || offCur != len(side.offsets) || lenCur != len(side.lens) {
		return corrupt("kraken: unused literals, offsets or lengths")
	}
	return nil
}

const piece = 65536

type cursor struct {
	data []byte
	pos  int
}

func (c *cursor) u16() (int, error) {
	if c.pos+2 > len(c.data) {
		return 0, errTruncated
	}
	v := int(c.data[c.pos]) | int(c.data[c.pos+1])<<8
	c.pos += 2
	return v, nil
}

func (c *cursor) u24() (int, error) {
	if c.pos+3 > len(c.data) {
		return 0, errTruncated
	}
	v := int(c.data[c.pos]) | int(c.data[c.pos+1])<<8 | int(c.data[c.pos+2])<<16
	c.pos += 3
	return v, nil
}

func (c *cursor) u8() (int, error) {
	if c.pos >= len(c.data) {
		return 0, errTruncated
	}
	v := int(c.data[c.pos])
	c.pos++
	return v, nil
}

func mermaidDecode(body []byte, mode uint32, out []byte, pl place, wk *work) error {
	if mode > 1 {
		return corrupt("mermaid: invalid mode")
	}
	delta := mode == 0
	subLen := pl.subLen()
	prefix, err := rawPrefix(body, out, pl)
	if err != nil {
		return err
	}
	pos := prefix
	lit, n, err := readArray(body[pos:], subLen, 0, wk)
	if err != nil {
		return err
	}
	pos += n
	cmd, n, err := readArray(body[pos:], subLen, 0, wk)
	if err != nil {
		return err
	}
	pos += n
	cur := &cursor{body, pos}
	split := len(cmd)
	if subLen > piece {
		if split, err = cur.u16(); err != nil {
			return err
		}
		if split > len(cmd) {
			return corrupt("mermaid: command split beyond the command array")
		}
	}
	n16, err := cur.u16()
	if err != nil {
		return err
	}
	var near []int
	if n16 == 0xFFFF {
		hi, n, err := readArray(body[cur.pos:], subLen>>1, 0, wk)
		if err != nil {
			return err
		}
		cur.pos += n
		lo, n, err := readArray(body[cur.pos:], subLen>>1, 0, wk)
		if err != nil {
			return err
		}
		cur.pos += n
		if len(hi) != len(lo) {
			return corrupt("mermaid: near offset arrays differ in length")
		}
		near = make([]int, len(hi))
		for i := range hi {
			near[i] = int(lo[i]) | int(hi[i])<<8
		}
	} else {
		if cur.pos+2*n16 > len(body) {
			return errTruncated
		}
		near = make([]int, n16)
		for i := range near {
			near[i] = int(body[cur.pos+2*i]) | int(body[cur.pos+2*i+1])<<8
		}
		cur.pos += 2 * n16
	}
	t, err := cur.u24()
	if err != nil {
		return err
	}
	n1, n2 := t>>12, t&0xFFF
	if n1 == 4095 {
		if n1, err = cur.u16(); err != nil {
			return err
		}
	}
	if n2 == 4095 {
		if n2, err = cur.u16(); err != nil {
			return err
		}
	}
	if subLen <= piece && n2 != 0 {
		return corrupt("mermaid: second far-offset list in a single-piece sub-chunk")
	}
	windowPos := pl.start - pl.base
	var far [2][]int
	for pc, count := range [2]int{n1, n2} {
		bound := windowPos + pc*piece
		if count > len(body)-cur.pos {
			return errTruncated
		}
		v := make([]int, 0, count)
		for i := 0; i < count; i++ {
			x, err := cur.u24()
			if err != nil {
				return err
			}
			if bound >= 0xC0_0000-1 && x >= 0xC0_0000 {
				hb, err := cur.u8()
				if err != nil {
					return err
				}
				x += hb << 22
			}
			if x > bound {
				return corrupt("mermaid: far offset beyond the window")
			}
			v = append(v, x)
		}
		far[pc] = v
	}
	lenbytes := body[cur.pos:]

	p := pl.start + prefix
	recent := 8
	litCur, nearCur, lenCur := 0, 0, 0
	pieces := 1
	if subLen > piece {
		pieces = 2
	}
	for pc := 0; pc < pieces; pc++ {
		fars := far[pc]
		pieceBase := pl.start + pc*piece
		pieceEnd := pl.end
		cmds := cmd[split:]
		if pc == 0 {
			pieceEnd = pl.start + min(subLen, piece)
			cmds = cmd[:split]
		}
		w := win{pl.base, pieceEnd}
		farCur := 0
		lits := func(n int) error {
			if delta {
				return copyDelta(out, p, lit, &litCur, n, recent, w)
			}
			return copyRaw(out, p, lit, &litCur, n, pieceEnd)
		}
		for _, cb := range cmds {
			c := int(cb)
			switch {
			case c >= 24:
				n := c & 7
				if err := lits(n); err != nil {
					return err
				}
				p += n
				if c < 128 {
					if nearCur >= len(near) {
						return corrupt("mermaid: near offsets exhausted")
					}
					recent = near[nearCur]
					nearCur++
				}
				mlen := (c >> 3) & 15
				if err := copyMatch(out, p, recent, mlen, pl, pieceEnd); err != nil {
					return err
				}
				p += mlen
			case c >= 3:
				if farCur >= len(fars) {
					return corrupt("mermaid: far offsets exhausted")
				}
				v := fars[farCur]
				farCur++
				mlen := c + 5
				if recent, err = farDist(pieceBase, v, p, pl); err != nil {
					return err
				}
				if err := copyMatch(out, p, recent, mlen, pl, pieceEnd); err != nil {
					return err
				}
				p += mlen
			default:
				l, err := readLen(lenbytes, &lenCur)
				if err != nil {
					return err
				}
				switch c {
				case 0:
					n := l + 64
					if err := lits(n); err != nil {
						return err
					}
					p += n
				case 1:
					if nearCur >= len(near) {
						return corrupt("mermaid: near offsets exhausted")
					}
					recent = near[nearCur]
					nearCur++
					mlen := l + 91
					if err := copyMatch(out, p, recent, mlen, pl, pieceEnd); err != nil {
						return err
					}
					p += mlen
				default:
					if farCur >= len(fars) {
						return corrupt("mermaid: far offsets exhausted")
					}
					v := fars[farCur]
					farCur++
					mlen := l + 29
					if recent, err = farDist(pieceBase, v, p, pl); err != nil {
						return err
					}
					if err := copyMatch(out, p, recent, mlen, pl, pieceEnd); err != nil {
						return err
					}
					p += mlen
				}
			}
		}
		rest := pieceEnd - p
		if err := lits(rest); err != nil {
			return err
		}
		p += rest
		if farCur != len(fars) {
			return corrupt("mermaid: unused far offsets")
		}
	}
	if litCur != len(lit) || nearCur != len(near) || lenCur != len(lenbytes) {
		return corrupt("mermaid: unused literals, near offsets or length bytes")
	}
	return nil
}

func farDist(pieceBase, v, p int, pl place) (int, error) {
	src := pieceBase - v
	if src < 0 {
		return 0, corrupt("mermaid: far offset")
	}
	if src < pl.base || src >= p {
		return 0, corrupt("mermaid: far match source outside the window")
	}
	return p - src, nil
}

func readLen(b []byte, cur *int) (int, error) {
	if *cur >= len(b) {
		return 0, corrupt("mermaid: length bytes exhausted")
	}
	v := b[*cur]
	if v <= 251 {
		*cur++
		return int(v), nil
	}
	if *cur+3 > len(b) {
		return 0, corrupt("mermaid: length bytes exhausted")
	}
	e := int(b[*cur+1]) | int(b[*cur+2])<<8
	*cur += 3
	return int(v) + 4*e, nil
}
