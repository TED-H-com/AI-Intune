// Package qr draws a QR code for a short text, such as an authenticator's
// otpauth:// URI, so a phone can scan it instead of the user typing a secret.
//
// It encodes bytes only, at error correction level M, in the smallest version
// from 1 to 40 that holds the text, and picks the mask with the lowest penalty
// as ISO/IEC 18004 describes.
package qr

import (
	"errors"
	"fmt"
	"strings"
)

// ErrTooLong means the text does not fit in a version 40 code at level M.
var ErrTooLong = errors.New("qr: text is too long for a QR code")

// Code is a square grid of modules; true is dark.
type Code struct {
	Size    int
	Version int
	Mask    int
	modules []bool
}

// Dark reports whether the module at column x and row y is dark.
func (c *Code) Dark(x, y int) bool { return c.modules[y*c.Size+x] }

type blockGroup struct{ count, total, data int }

// Encode returns the QR code for text.
func Encode(text string) (*Code, error) {
	return encode([]byte(text), -1)
}

func encode(data []byte, forceMask int) (*Code, error) {
	version := 0
	for v := 1; v <= 40; v++ {
		if 4+countBits(v)+8*len(data) <= 8*dataCodewords(v) {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, ErrTooLong
	}
	codewords := interleave(version, dataStream(version, data))
	b := newBuilder(version)
	b.placeData(codewords)
	best, bestPenalty := 0, -1
	for mask := 0; mask < 8; mask++ {
		if forceMask >= 0 && mask != forceMask {
			continue
		}
		m := b.masked(mask)
		if p := penalty(m, b.size); bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = mask, p
		}
	}
	return &Code{Size: b.size, Version: version, Mask: best, modules: b.masked(best)}, nil
}

func countBits(version int) int {
	if version < 10 {
		return 8
	}
	return 16
}

func dataCodewords(version int) int {
	n := 0
	for _, g := range mBlocks[version-1] {
		n += g.count * g.data
	}
	return n
}

// dataStream is the byte-mode segment, terminator and padding, as codewords.
func dataStream(version int, data []byte) []byte {
	var bits bitBuffer
	bits.put(0b0100, 4)
	bits.put(len(data), countBits(version))
	for _, c := range data {
		bits.put(int(c), 8)
	}
	capacity := 8 * dataCodewords(version)
	for i := 0; i < 4 && bits.n < capacity; i++ {
		bits.put(0, 1)
	}
	for bits.n%8 != 0 {
		bits.put(0, 1)
	}
	for pad := 0; bits.n < capacity; pad++ {
		bits.put([]int{0xEC, 0x11}[pad%2], 8)
	}
	return bits.bytes
}

type bitBuffer struct {
	bytes []byte
	n     int
}

func (b *bitBuffer) put(v, width int) {
	for i := width - 1; i >= 0; i-- {
		if b.n%8 == 0 {
			b.bytes = append(b.bytes, 0)
		}
		if v>>uint(i)&1 == 1 {
			b.bytes[b.n/8] |= 0x80 >> uint(b.n%8)
		}
		b.n++
	}
}

// interleave splits the data into blocks, adds Reed-Solomon error correction
// to each and interleaves data and correction codewords.
func interleave(version int, data []byte) []byte {
	var blocks, ecc [][]byte
	for _, g := range mBlocks[version-1] {
		for i := 0; i < g.count; i++ {
			block := data[:g.data]
			data = data[g.data:]
			blocks = append(blocks, block)
			ecc = append(ecc, reedSolomon(block, g.total-g.data))
		}
	}
	var out []byte
	for _, set := range [][][]byte{blocks, ecc} {
		for i := 0; ; i++ {
			wrote := false
			for _, b := range set {
				if i < len(b) {
					out = append(out, b[i])
					wrote = true
				}
			}
			if !wrote {
				break
			}
		}
	}
	return out
}

var gfExp, gfLog = func() (exp [512]byte, log [256]byte) {
	x := 1
	for i := 0; i < 255; i++ {
		exp[i] = byte(x)
		log[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		exp[i] = exp[i-255]
	}
	return
}()

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// reedSolomon returns n error correction codewords for data.
func reedSolomon(data []byte, n int) []byte {
	gen := []byte{1}
	for i := 0; i < n; i++ {
		next := make([]byte, len(gen)+1)
		for j, g := range gen {
			next[j] ^= g
			next[j+1] ^= gfMul(g, gfExp[i])
		}
		gen = next
	}
	rem := make([]byte, n)
	for _, d := range data {
		factor := d ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for j := 0; j < n; j++ {
			rem[j] ^= gfMul(gen[j+1], factor)
		}
	}
	return rem
}

type builder struct {
	version  int
	size     int
	modules  []bool
	function []bool
}

func newBuilder(version int) *builder {
	size := 17 + 4*version
	b := &builder{version: version, size: size, modules: make([]bool, size*size), function: make([]bool, size*size)}
	for _, p := range [][2]int{{0, 0}, {size - 7, 0}, {0, size - 7}} {
		b.finder(p[0], p[1])
	}
	for i := 8; i < size-8; i++ {
		b.set(i, 6, i%2 == 0)
		b.set(6, i, i%2 == 0)
	}
	pos := alignment[version-1]
	last := len(pos) - 1
	for i, y := range pos {
		for j, x := range pos {
			// The three corners hold finder patterns.
			if i == 0 && j == 0 || i == 0 && j == last || i == last && j == 0 {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					ring := max(abs(dx), abs(dy))
					b.set(x+dx, y+dy, ring != 1)
				}
			}
		}
	}
	b.set(8, size-8, true)
	// Reserve the format areas; masked writes them for each mask.
	for i := 0; i < 9; i++ {
		b.reserve(8, i)
		b.reserve(i, 8)
	}
	for i := 0; i < 8; i++ {
		b.reserve(size-1-i, 8)
		b.reserve(8, size-1-i)
	}
	if version >= 7 {
		info := version<<12 | bch(version, 0x1F25, 12)
		for i := 0; i < 18; i++ {
			dark := info>>uint(i)&1 == 1
			b.set(size-11+i%3, i/3, dark)
			b.set(i/3, size-11+i%3, dark)
		}
	}
	return b
}

func (b *builder) finder(x0, y0 int) {
	for dy := -1; dy <= 7; dy++ {
		for dx := -1; dx <= 7; dx++ {
			x, y := x0+dx, y0+dy
			if x < 0 || y < 0 || x >= b.size || y >= b.size {
				continue
			}
			ring := max(abs(dx-3), abs(dy-3))
			b.set(x, y, ring != 2 && ring != 4)
		}
	}
}

func (b *builder) set(x, y int, dark bool) {
	b.modules[y*b.size+x] = dark
	b.function[y*b.size+x] = true
}

func (b *builder) reserve(x, y int) { b.function[y*b.size+x] = true }

// placeData writes the codewords in the zigzag order, two columns at a time
// from the right, skipping the vertical timing column.
func (b *builder) placeData(codewords []byte) {
	bit := 0
	total := 8 * len(codewords)
	upward := true
	for right := b.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for i := 0; i < b.size; i++ {
			y := i
			if upward {
				y = b.size - 1 - i
			}
			for dx := 0; dx < 2; dx++ {
				x := right - dx
				if b.function[y*b.size+x] {
					continue
				}
				if bit < total {
					b.modules[y*b.size+x] = codewords[bit/8]>>uint(7-bit%8)&1 == 1
				}
				bit++
			}
		}
		upward = !upward
	}
}

// masked returns the modules with mask applied to the data and the format
// information for level M and that mask written in.
func (b *builder) masked(mask int) []bool {
	m := append([]bool(nil), b.modules...)
	for y := 0; y < b.size; y++ {
		for x := 0; x < b.size; x++ {
			if !b.function[y*b.size+x] && maskBit(mask, x, y) {
				m[y*b.size+x] = !m[y*b.size+x]
			}
		}
	}
	// Level M is 00, so the five data bits are just the mask number.
	format := (mask<<10 | bch(mask, 0x537, 10)) ^ 0x5412
	at := func(x, y, i int) { m[y*b.size+x] = format>>uint(i)&1 == 1 }
	for i := 0; i < 6; i++ {
		at(8, i, i)
	}
	at(8, 7, 6)
	at(8, 8, 7)
	at(7, 8, 8)
	for i := 9; i < 15; i++ {
		at(14-i, 8, i)
	}
	for i := 0; i < 8; i++ {
		at(b.size-1-i, 8, i)
	}
	for i := 8; i < 15; i++ {
		at(8, b.size-15+i, i)
	}
	m[(b.size-8)*b.size+8] = true
	return m
}

func maskBit(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (y/2+x/3)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	default:
		return ((x+y)%2+x*y%3)%2 == 0
	}
}

// bch returns the remainder of value<<width divided by poly.
func bch(value, poly, width int) int {
	r := value << uint(width)
	top := bitLen(poly)
	for bitLen(r) >= top {
		r ^= poly << uint(bitLen(r)-top)
	}
	return r
}

func bitLen(v int) int {
	n := 0
	for ; v != 0; v >>= 1 {
		n++
	}
	return n
}

// penalty scores a masked grid by the four rules of ISO/IEC 18004 7.8.3.
func penalty(m []bool, size int) int {
	at := func(x, y int) bool { return m[y*size+x] }
	score := 0
	for _, horizontal := range []bool{true, false} {
		for a := 0; a < size; a++ {
			run := 0
			var last bool
			line := make([]bool, size)
			for b := 0; b < size; b++ {
				v := at(b, a)
				if !horizontal {
					v = at(a, b)
				}
				line[b] = v
				if b > 0 && v == last {
					run++
				} else {
					if run >= 5 {
						score += run - 2
					}
					run = 1
				}
				last = v
			}
			if run >= 5 {
				score += run - 2
			}
			score += 40 * finderLike(line)
		}
	}
	for y := 0; y < size-1; y++ {
		for x := 0; x < size-1; x++ {
			v := at(x, y)
			if v == at(x+1, y) && v == at(x, y+1) && v == at(x+1, y+1) {
				score += 3
			}
		}
	}
	dark := 0
	for _, v := range m {
		if v {
			dark++
		}
	}
	k := abs(dark*20-len(m)*10) / len(m)
	return score + 10*k
}

// finderLike counts 1:1:3:1:1 dark patterns with four light modules on
// either side, treating the area outside the grid as light.
func finderLike(line []bool) int {
	n := 0
	get := func(i int) bool { return i >= 0 && i < len(line) && line[i] }
	pattern := []bool{true, false, true, true, true, false, true}
	for i := -4; i < len(line); i++ {
		match := true
		for j, want := range pattern {
			if get(i+j) != want {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		before, after := true, true
		for j := 1; j <= 4; j++ {
			if get(i - j) {
				before = false
			}
			if get(i + 6 + j) {
				after = false
			}
		}
		if before || after {
			n++
		}
	}
	return n
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// SVG draws the code as an inline SVG with a four-module quiet zone. Each
// module is pixels wide; the label names the code for screen readers.
func (c *Code) SVG(pixels int, label string) string {
	n := c.Size + 8
	var d strings.Builder
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; {
			if !c.Dark(x, y) {
				x++
				continue
			}
			start := x
			for x < c.Size && c.Dark(x, y) {
				x++
			}
			fmt.Fprintf(&d, "M%d %dh%dv1h-%dz", start+4, y+4, x-start, x-start)
		}
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" role="img" aria-label="%s" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="%s"/></svg>`,
		n, n, n*pixels, n*pixels, escapeAttr(label), n, n, d.String())
}

func escapeAttr(s string) string {
	return strings.NewReplacer(`&`, "&amp;", `<`, "&lt;", `>`, "&gt;", `"`, "&quot;", `'`, "&#39;").Replace(s)
}
