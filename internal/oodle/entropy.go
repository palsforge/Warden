package oodle

// Entropy-coded byte arrays: stored, tANS (1), Huffman 3-stream (2), RLE (3), Huffman 6-stream
// (4) and concatenated / sliced containers (5).

const (
	maxDepth   = 24
	maxArray   = 1 << 18
	workBudget = 16 << 20
)

type work struct{ n int }

func (w *work) charge(n int) error {
	w.n += n
	if w.n > workBudget {
		return corrupt("arrays of one quantum decode to more than 16 MiB in total")
	}
	return nil
}

// readArray decodes one array from the start of src. limit is the largest decoded size the
// caller accepts. It returns the bytes and the number of input bytes used.
func readArray(src []byte, limit int, depth int, w *work) ([]byte, int, error) {
	if depth > maxDepth {
		return nil, 0, corrupt("arrays nested too deeply")
	}
	if len(src) < 1 {
		return nil, 0, errTruncated
	}
	h0 := src[0]
	ty := (h0 >> 4) & 7
	if ty == 0 {
		var size, off int
		if h0 >= 0x80 {
			if len(src) < 2 {
				return nil, 0, errTruncated
			}
			size, off = (int(h0)<<8|int(src[1]))&0x0FFF, 2
		} else {
			if len(src) < 3 {
				return nil, 0, errTruncated
			}
			v := int(h0)<<16 | int(src[1])<<8 | int(src[2])
			if v>>18 != 0 {
				return nil, 0, corrupt("stored array: size field has high bits")
			}
			size, off = v, 3
		}
		if size > limit {
			return nil, 0, corrupt("array larger than its limit")
		}
		if off+size > len(src) {
			return nil, 0, errTruncated
		}
		return src[off : off+size], off + size, nil
	}
	if ty > 5 {
		return nil, 0, corrupt("invalid array type")
	}
	var bodyLen, outLen, hdr int
	if h0 >= 0x80 {
		if len(src) < 3 {
			return nil, 0, errTruncated
		}
		b := int(h0)<<16 | int(src[1])<<8 | int(src[2])
		s := b & 0x3FF
		bodyLen, outLen, hdr = s, s+((b>>10)&0x3FF)+1, 3
	} else {
		if len(src) < 5 {
			return nil, 0, errTruncated
		}
		c := int(src[1])<<24 | int(src[2])<<16 | int(src[3])<<8 | int(src[4])
		s := c & 0x3FFFF
		d := ((int(h0)&0x0F)<<14 | c>>18) + 1
		if s >= d {
			return nil, 0, corrupt("array: source size not below decoded size")
		}
		bodyLen, outLen, hdr = s, d, 5
	}
	if outLen > limit {
		return nil, 0, corrupt("array larger than its limit")
	}
	if hdr+bodyLen > len(src) {
		return nil, 0, errTruncated
	}
	body := src[hdr : hdr+bodyLen]
	if err := w.charge(outLen); err != nil {
		return nil, 0, err
	}
	var data []byte
	var err error
	switch ty {
	case 1:
		data, err = tansDecode(body, outLen)
	case 2:
		data, err = huffDecode(body, outLen, false)
	case 3:
		data, err = rleDecode(body, outLen, depth, w)
	case 4:
		data, err = huffDecode(body, outLen, true)
	default:
		data, err = readConcat(body, outLen, depth, w)
	}
	if err != nil {
		return nil, 0, err
	}
	return data, hdr + bodyLen, nil
}

func readConcat(body []byte, outLen, depth int, w *work) ([]byte, error) {
	if len(body) < 1 {
		return nil, errTruncated
	}
	b := body[0]
	n := int(b & 0x7F)
	if n < 2 || len(body) < 6 {
		return nil, corrupt("concatenated array: count or size too small")
	}
	if b&0x80 == 0 {
		out := make([]byte, 0, outLen)
		pos := 1
		for i := 0; i < n; i++ {
			a, used, err := readArray(body[pos:], outLen-len(out), depth+1, w)
			if err != nil {
				return nil, err
			}
			out = append(out, a...)
			pos += used
		}
		if len(out) != outLen || pos != len(body) {
			return nil, corrupt("concatenated array: size mismatch")
		}
		return out, nil
	}
	outs, used, err := readSliced(body, 1, outLen, depth, w)
	if err != nil {
		return nil, err
	}
	var out []byte
	if len(outs) > 0 {
		out = outs[len(outs)-1]
	}
	if len(out) != outLen || used != len(body) {
		return nil, corrupt("sliced container: size mismatch")
	}
	return out, nil
}

func rleDecode(body []byte, outLen, depth int, wk *work) ([]byte, error) {
	if len(body) == 0 {
		return nil, corrupt("rle: empty body")
	}
	if len(body) == 1 {
		out := make([]byte, outLen)
		for i := range out {
			out[i] = body[0]
		}
		return out, nil
	}
	var w []byte
	if body[0] != 0 {
		arr, n, err := readArray(body, maxArray, depth+1, wk)
		if err != nil {
			return nil, err
		}
		w = make([]byte, 0, len(arr)+len(body)-n)
		w = append(w, arr...)
		w = append(w, body[n:]...)
	} else {
		w = body[1:]
	}
	out := make([]byte, 0, outLen)
	lit, end := 0, len(w)
	var fill byte
	for lit < end {
		cmd := w[end-1]
		var cp, run int
		switch {
		case cmd == 0 || cmd > 0x2F:
			end--
			cp = int(^cmd & 15)
			run = int(cmd >> 4)
		case cmd >= 0x10:
			if end-lit < 2 {
				return nil, corrupt("rle: truncated command")
			}
			t := (int(cmd)<<8 | int(w[end-2])) - 4096
			end -= 2
			cp = t & 63
			run = t >> 6
		case cmd == 1:
			end--
			if lit >= end {
				return nil, corrupt("rle: missing literal for run byte")
			}
			fill = w[lit]
			lit++
			continue
		case cmd >= 9:
			if end-lit < 2 {
				return nil, corrupt("rle: truncated command")
			}
			v := int(cmd)<<8 | int(w[end-2])
			end -= 2
			cp, run = 0, (v-0x8FF)*128
		default:
			if end-lit < 2 {
				return nil, corrupt("rle: truncated command")
			}
			v := int(cmd)<<8 | int(w[end-2])
			end -= 2
			cp, run = (v-511)*64, 0
		}
		if cp > end-lit {
			return nil, corrupt("rle: literal count beyond the data")
		}
		if cp+run > outLen-len(out) {
			return nil, corrupt("rle: output overrun")
		}
		out = append(out, w[lit:lit+cp]...)
		lit += cp
		for i := 0; i < run; i++ {
			out = append(out, fill)
		}
	}
	if len(out) != outLen {
		return nil, corrupt("rle: output size mismatch")
	}
	return out, nil
}

// readSliced decodes a multi-array container starting at src[0] (its count byte) whose region
// runs to the end of src, producing nOut arrays of at most limit bytes in total.
func readSliced(src []byte, nOut, limit, depth int, wk *work) ([][]byte, int, error) {
	if len(src) < 4 {
		return nil, 0, errTruncated
	}
	b := src[0]
	if b&0x80 == 0 {
		return nil, 0, corrupt("sliced container: count byte without bit 7")
	}
	nIn := int(b & 0x3F)
	pos := 1
	if nIn == 0 {
		outs := make([][]byte, 0, nOut)
		left := limit
		for i := 0; i < nOut; i++ {
			a, n, err := readArray(src[pos:], left, depth+1, wk)
			if err != nil {
				return nil, 0, err
			}
			left -= len(a)
			pos += n
			outs = append(outs, a)
		}
		return outs, pos, nil
	}
	sources := make([][]byte, 0, nIn)
	total := 0
	for i := 0; i < nIn; i++ {
		a, n, err := readArray(src[pos:], limit-total, depth+1, wk)
		if err != nil {
			return nil, 0, err
		}
		total += len(a)
		pos += n
		sources = append(sources, a)
	}
	if len(src) < pos+2 {
		return nil, 0, errTruncated
	}
	q := int(src[pos]) | int(src[pos+1])<<8
	pos += 2
	vb := q & 0x3FFF
	combined := q&0x8000 != 0

	var index, exps []byte
	var nExp int
	if combined {
		a, n, err := readArray(src[pos:], total, depth+1, wk)
		if err != nil {
			return nil, 0, err
		}
		pos += n
		index = make([]byte, len(a))
		exps = make([]byte, len(a))
		for i, t := range a {
			index[i], exps[i] = t&15, t>>4
		}
		nExp = len(index)
	} else {
		a, n, err := readArray(src[pos:], total, depth+1, wk)
		if err != nil {
			return nil, 0, err
		}
		pos += n
		if len(a) < nOut {
			return nil, 0, corrupt("sliced container: fewer intervals than output arrays")
		}
		nExp = len(a) - nOut
		e, n2, err := readArray(src[pos:], nExp, depth+1, wk)
		if err != nil {
			return nil, 0, err
		}
		pos += n2
		if len(e) != nExp {
			return nil, 0, corrupt("sliced container: exponent count")
		}
		for _, x := range e {
			if x > 16 {
				return nil, 0, corrupt("sliced container: exponent above 16")
			}
		}
		index, exps = a, e
	}
	if vb > len(src)-pos {
		return nil, 0, errTruncated
	}
	streams := src[pos : pos+vb]
	pos += vb
	if len(index) == 0 || index[len(index)-1] != 0 {
		return nil, 0, corrupt("sliced container: last index is not zero")
	}
	fwd := &mf{data: streams}
	bwd := &mb{data: streams}
	length := func(i int) int {
		e := uint32(exps[i])
		var r uint32
		if i%2 == 0 {
			r = fwd.read(e)
		} else {
			r = bwd.read(e)
		}
		return 1<<e + int(r)
	}
	cursors := make([]int, nIn)
	ci, cl := 0, 0
	outs := make([][]byte, 0, nOut)
	for i := 0; i < nOut; i++ {
		var o []byte
		for {
			if ci >= len(index) {
				return nil, 0, corrupt("sliced container: index list ended")
			}
			s := int(index[ci])
			ci++
			if s == 0 {
				break
			}
			if s > nIn {
				return nil, 0, corrupt("sliced container: source index out of range")
			}
			if cl >= nExp {
				return nil, 0, corrupt("sliced container: length list ended")
			}
			ln := length(cl)
			cl++
			c := cursors[s-1]
			sa := sources[s-1]
			if ln > len(sa)-c {
				return nil, 0, corrupt("sliced container: interval beyond its source")
			}
			o = append(o, sa[c:c+ln]...)
			cursors[s-1] = c + ln
		}
		if combined {
			if cl < nExp {
				length(cl)
			}
			cl++
		}
		outs = append(outs, o)
	}
	if ci != len(index) || cl != nExp {
		return nil, 0, corrupt("sliced container: unused intervals")
	}
	if fwd.overrun() || bwd.overrun() {
		return nil, 0, corrupt("sliced container: interval length streams overrun")
	}
	for i, c := range cursors {
		if c != len(sources[i]) {
			return nil, 0, corrupt("sliced container: source array not fully used")
		}
	}
	return outs, pos, nil
}
