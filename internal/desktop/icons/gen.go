//go:build ignore

// gen draws Warden's icons (the shield-and-tick from the panel's header) and writes them as .ico
// files: the app icon (embedded in warden.exe through cmd/warden/winres) and one tray icon per
// server state. Standard library only. Run from this folder: go run gen.go
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
)

type pt struct{ x, y float64 }

// The panel's logo, in its 28x28 viewBox: M14 2 L25 7 V14 C25 20 20 24.5 14 26 C8 24.5 3 20 3 14 V7 Z
func shield() []pt {
	p := []pt{{14, 2}, {25, 7}, {25, 14}}
	p = append(p, cubic(pt{25, 14}, pt{25, 20}, pt{20, 24.5}, pt{14, 26})...)
	p = append(p, cubic(pt{14, 26}, pt{8, 24.5}, pt{3, 20}, pt{3, 14})...)
	return append(p, pt{3, 7})
}

func cubic(a, b, c, d pt) []pt {
	var out []pt
	for i := 1; i <= 24; i++ {
		t := float64(i) / 24
		u := 1 - t
		out = append(out, pt{
			u*u*u*a.x + 3*u*u*t*b.x + 3*u*t*t*c.x + t*t*t*d.x,
			u*u*u*a.y + 3*u*u*t*b.y + 3*u*t*t*c.y + t*t*t*d.y,
		})
	}
	return out
}

func inside(poly []pt, q pt) bool {
	in := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a.y > q.y) != (b.y > q.y) && q.x < (b.x-a.x)*(q.y-a.y)/(b.y-a.y)+a.x {
			in = !in
		}
	}
	return in
}

func segDist(q, a, b pt) float64 {
	dx, dy := b.x-a.x, b.y-a.y
	t := ((q.x-a.x)*dx + (q.y-a.y)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(q.x-(a.x+t*dx), q.y-(a.y+t*dy))
}

func lineDist(q pt, lines [][]pt) float64 {
	d := math.Inf(1)
	for _, l := range lines {
		for i := 1; i < len(l); i++ {
			d = math.Min(d, segDist(q, l[i-1], l[i]))
		}
	}
	return d
}

type style struct {
	fill, edge, mark color.NRGBA
	lines            [][]pt
}

var (
	tick  = [][]pt{{{9, 14}, {13, 18}, {19, 10}}}
	cross = [][]pt{{{10, 10}, {18, 18}}, {{18, 10}, {10, 18}}}
	dots  = [][]pt{{{9.5, 15}, {9.6, 15}}, {{14, 15}, {14.1, 15}}, {{18.5, 15}, {18.6, 15}}}
	white = color.NRGBA{255, 255, 255, 255}
)

func draw(n int, s style) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	poly := shield()
	ring := append(append([]pt{}, poly...), poly[0])
	const ss = 4
	zoom := 28.0 / 25.5 // the shield spans 24 of the 28 units: fill the icon
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					q := pt{(float64(x) + (float64(sx)+0.5)/ss) / float64(n) * 28, (float64(y) + (float64(sy)+0.5)/ss) / float64(n) * 28}
					q = pt{14 + (q.x-14)/zoom, 14 + (q.y-14)/zoom}
					var c color.NRGBA
					switch {
					case s.lines != nil && lineDist(q, s.lines) < 1.45:
						c = s.mark
					case inside(poly, q) && lineDist(q, [][]pt{ring}) < 1.1:
						c = s.edge
					case inside(poly, q):
						c = s.fill
					default:
						continue
					}
					fa := float64(c.A) / 255
					r, g, b, a = r+float64(c.R)*fa, g+float64(c.G)*fa, b+float64(c.B)*fa, a+fa
				}
			}
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a / (ss * ss) * 255)})
			}
		}
	}
	return img
}

// ico writes a Windows icon: 32-bit DIB entries for the small sizes, PNG for 256.
func ico(path string, sizes []int, s style) {
	var imgs [][]byte
	for _, n := range sizes {
		img := draw(n, s)
		var buf bytes.Buffer
		if n >= 256 {
			png.Encode(&buf, img)
		} else {
			binary.Write(&buf, binary.LittleEndian, struct {
				Size                  uint32
				W, H                  int32
				Planes, Bits          uint16
				Compression, ImgSize  uint32
				XPPM, YPPM            int32
				ClrUsed, ClrImportant uint32
			}{40, int32(n), int32(2 * n), 1, 32, 0, 0, 0, 0, 0, 0})
			for y := n - 1; y >= 0; y-- { // bottom-up, BGRA
				for x := 0; x < n; x++ {
					c := img.NRGBAAt(x, y)
					buf.Write([]byte{c.B, c.G, c.R, c.A})
				}
			}
			mask := ((n + 31) / 32) * 4 // the AND mask, unused with alpha but required
			buf.Write(make([]byte, mask*n))
		}
		imgs = append(imgs, buf.Bytes())
	}
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	off := 6 + 16*len(sizes)
	for i, n := range sizes {
		d := uint8(n)
		if n >= 256 {
			d = 0
		}
		out.Write([]byte{d, d, 0, 0})
		binary.Write(&out, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&out, binary.LittleEndian, [2]uint32{uint32(len(imgs[i])), uint32(off)})
		off += len(imgs[i])
	}
	for _, b := range imgs {
		out.Write(b)
	}
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
}

func main() {
	green := style{fill: color.NRGBA{0x3F, 0xB9, 0x84, 255}, edge: color.NRGBA{0x1B, 0x5E, 0x43, 255}, mark: white, lines: tick}
	ico("../../../cmd/warden/winres/warden.ico", []int{16, 20, 24, 32, 40, 48, 64, 256}, green)
	tray := []int{16, 20, 24, 32, 40, 48}
	ico("tray-up.ico", tray, green)
	ico("tray-down.ico", tray, style{fill: color.NRGBA{0xD6, 0x4B, 0x45, 255}, edge: color.NRGBA{0x6E, 0x1F, 0x1B, 255}, mark: white, lines: cross})
	ico("tray-busy.ico", tray, style{fill: color.NRGBA{0xE3, 0xA0, 0x2E, 255}, edge: color.NRGBA{0x7A, 0x52, 0x0E, 255}, mark: white, lines: dots})
	ico("tray-unknown.ico", tray, style{fill: color.NRGBA{0x8A, 0x94, 0x9A, 255}, edge: color.NRGBA{0x45, 0x4C, 0x50, 255}})
}
