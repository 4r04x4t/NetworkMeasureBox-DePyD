//go:build !router

package qr

import (
	"errors"
)

// A small QR reader for the tests (T-QR-1, T-QR-3): it shares no code with the encoder. It
// reads a clean symbol (no damage, so no Reed-Solomon step): format bits, function patterns,
// the zigzag order, the mask, the block interleaving of error correction M, and byte mode.

// blocksM is ISO/IEC 18004 table 9, level M, versions 1-25: EC codewords per block, then
// (count, data codewords) of group 1 and group 2.
var blocksM = [26][5]int{{},
	{10, 1, 16, 0, 0}, {16, 1, 28, 0, 0}, {26, 1, 44, 0, 0}, {18, 2, 32, 0, 0}, {24, 2, 43, 0, 0},
	{16, 4, 27, 0, 0}, {18, 4, 31, 0, 0}, {22, 2, 38, 2, 39}, {22, 3, 36, 2, 37}, {26, 4, 43, 1, 44},
	{30, 1, 50, 4, 51}, {22, 6, 36, 2, 37}, {22, 8, 37, 1, 38}, {24, 4, 40, 5, 41}, {24, 5, 41, 5, 42},
	{28, 7, 45, 3, 46}, {28, 10, 46, 1, 47}, {26, 9, 43, 4, 44}, {26, 3, 44, 11, 45}, {26, 3, 41, 13, 42},
	{26, 17, 42, 0, 0}, {28, 17, 46, 0, 0}, {28, 4, 47, 14, 48}, {28, 6, 45, 14, 46}, {28, 8, 47, 13, 48},
}

type symbol struct {
	m    Bitmap
	n, v int
	fn   [][]bool
}

func (s *symbol) dark(x, y int) bool { return s.m[y+Quiet][x+Quiet] }

// decodeForTest gives the byte-mode payload, the version and the format's level bits (0 = M).
func decodeForTest(m Bitmap) ([]byte, int, int, error) {
	n := len(m) - 2*Quiet
	if n < 21 || (n-17)%4 != 0 || quietDirty(m) {
		return nil, 0, 0, errors.New("size or quiet zone")
	}
	s := &symbol{m: m, n: n, v: (n - 17) / 4}
	if s.v > 25 {
		return nil, 0, 0, errors.New("version over the test table")
	}
	level, mask, err := s.format()
	if err != nil || level != 0 {
		return nil, s.v, level, errors.New("format or level")
	}
	s.functions()
	bits := s.zigzag(mask)
	data, err := s.deinterleave(bits)
	if err != nil {
		return nil, s.v, level, err
	}
	out, err := segments(data, s.v)
	return out, s.v, level, err
}

func quietDirty(m Bitmap) bool {
	for y, row := range m {
		for x, d := range row {
			if d && (x < Quiet || y < Quiet || x >= len(m)-Quiet || y >= len(m)-Quiet) {
				return true
			}
		}
	}
	return false
}

func (s *symbol) format() (level, mask int, err error) {
	var bits int
	for i := 0; i <= 5; i++ {
		bits |= b2i(s.dark(8, i)) << i
	}
	bits |= b2i(s.dark(8, 7))<<6 | b2i(s.dark(8, 8))<<7 | b2i(s.dark(7, 8))<<8
	for i := 9; i < 15; i++ {
		bits |= b2i(s.dark(14-i, 8)) << i
	}
	bits ^= 0x5412
	data := bits >> 10
	if formatBCH(data) != bits&0x3ff {
		return 0, 0, errors.New("format check bits")
	}
	return data >> 3, data & 7, nil
}

func formatBCH(data int) int {
	r := data
	for range 10 {
		r = r<<1 ^ (r>>9)*0x537
	}
	return r & 0x3ff
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *symbol) functions() {
	n := s.n
	s.fn = make([][]bool, n)
	for y := range s.fn {
		s.fn[y] = make([]bool, n)
		for x := range n {
			s.fn[y][x] = x == 6 || y == 6 || (x < 9 && y < 9) || (x >= n-8 && y < 9) || (x < 9 && y >= n-8)
		}
	}
	pos := alignPositions(s.v, n)
	for _, cy := range pos {
		for _, cx := range pos {
			if !s.finderCorner(cx, cy) {
				s.mark(cx-2, cy-2, 5, 5)
			}
		}
	}
	if s.v >= 7 {
		s.mark(n-11, 0, 3, 6)
		s.mark(0, n-11, 6, 3)
	}
}

// finderCorner: an alignment centre that falls on a finder pattern is not drawn.
func (s *symbol) finderCorner(cx, cy int) bool {
	n := s.n
	return (cx == 6 && cy == 6) || (cx == 6 && cy == n-7) || (cx == n-7 && cy == 6)
}

// mark sets a w x h rectangle of function modules.
func (s *symbol) mark(x0, y0, w, h int) {
	for y := y0; y < y0+h; y++ {
		for x := x0; x < x0+w; x++ {
			s.fn[y][x] = true
		}
	}
}

func alignPositions(v, n int) []int {
	if v == 1 {
		return nil
	}
	k := v/7 + 2
	step := (v*4 + k*2 + 1) / (k*2 - 2) * 2
	if v == 32 {
		step = 26
	}
	out := make([]int, k)
	out[0] = 6
	for i, p := k-1, n-7; i >= 1; i, p = i-1, p-step {
		out[i] = p
	}
	return out
}

func maskBit(mask, y, x int) bool {
	switch mask {
	case 0:
		return (y+x)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (y+x)%3 == 0
	case 4:
		return (y/2+x/3)%2 == 0
	case 5:
		return y*x%2+y*x%3 == 0
	case 6:
		return (y*x%2+y*x%3)%2 == 0
	}
	return ((y+x)%2+y*x%3)%2 == 0
}

func (s *symbol) zigzag(mask int) []bool {
	var bits []bool
	for right := s.n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := range s.n {
			bits = s.pair(bits, right, vert, mask)
		}
	}
	return bits
}

// pair reads the two modules of one row of a column pair.
func (s *symbol) pair(bits []bool, right, vert, mask int) []bool {
	y := vert
	if (right+1)&2 == 0 {
		y = s.n - 1 - vert
	}
	for x := right; x >= right-1; x-- {
		if !s.fn[y][x] {
			bits = append(bits, s.dark(x, y) != maskBit(mask, y, x))
		}
	}
	return bits
}

func (s *symbol) deinterleave(bits []bool) ([]byte, error) {
	t := blocksM[s.v]
	ec, c1, d1, c2, d2 := t[0], t[1], t[2], t[3], t[4]
	total := c1*(d1+ec) + c2*(d2+ec)
	if len(bits)/8 != total {
		return nil, errors.New("codeword count does not match the table")
	}
	cw := make([]byte, total)
	for i, b := range bits[:total*8] {
		if b {
			cw[i/8] |= 0x80 >> (i % 8)
		}
	}
	blocks := make([][]byte, c1+c2)
	idx := 0
	for i := range max(d1, d2) {
		for b := range blocks {
			if size := d1 + b2i(b >= c1); i < size {
				blocks[b] = append(blocks[b], cw[idx])
				idx++
			}
		}
	}
	var data []byte
	for _, b := range blocks {
		data = append(data, b...)
	}
	return data, nil
}

const alnum = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:"

// segments reads the numeric, alphanumeric and byte segments up to the terminator (an encoder
// may split a text into segments of the cheapest modes).
func segments(data []byte, v int) ([]byte, error) {
	r := bitReader{b: data}
	var out []byte
	for !r.bad {
		if r.left() < 4 {
			return out, nil // the terminator may be cut short at the end
		}
		mode := r.read(4)
		switch mode {
		case 0:
			return out, nil
		case 1:
			out = r.numeric(out, r.read(countWidth(v, 10, 12, 14)))
		case 2:
			out = r.alnum(out, r.read(countWidth(v, 9, 11, 13)))
		case 4:
			out = r.bytes(out, r.read(countWidth(v, 8, 16, 16)))
		default:
			return nil, errors.New("mode not read by the test")
		}
	}
	return nil, errors.New("segment runs past the data")
}

func countWidth(v, a, b, c int) int {
	switch {
	case v < 10:
		return a
	case v < 27:
		return b
	}
	return c
}

func (r *bitReader) numeric(out []byte, n int) []byte {
	for ; n >= 3; n -= 3 {
		out = append(out, []byte(pad(r.read(10), 3))...)
	}
	switch n {
	case 2:
		out = append(out, []byte(pad(r.read(7), 2))...)
	case 1:
		out = append(out, []byte(pad(r.read(4), 1))...)
	}
	return out
}

func pad(v, width int) string {
	s := ""
	for range width {
		s = string(rune('0'+v%10)) + s
		v /= 10
	}
	return s
}

func (r *bitReader) alnum(out []byte, n int) []byte {
	for ; n >= 2; n -= 2 {
		v := r.read(11) % (45 * 45)
		out = append(out, alnum[v/45], alnum[v%45])
	}
	if n == 1 {
		out = append(out, alnum[r.read(6)%45])
	}
	return out
}

type bitReader struct {
	b   []byte
	pos int
	bad bool
}

func (r *bitReader) bytes(out []byte, n int) []byte {
	for range n {
		var b byte
		for range 8 {
			b = b<<1 | r.bit()
		}
		out = append(out, b)
	}
	return out
}

func (r *bitReader) bit() byte {
	if r.pos >= len(r.b)*8 {
		r.bad = true
		return 0
	}
	v := r.b[r.pos/8] >> (7 - r.pos%8) & 1
	r.pos++
	return v
}

func (r *bitReader) left() int { return len(r.b)*8 - r.pos }

func (r *bitReader) read(n int) int {
	v := 0
	for range n {
		if r.pos >= len(r.b)*8 {
			r.bad = true
			return 0
		}
		v = v<<1 | int(r.b[r.pos/8]>>(7-r.pos%8)&1)
		r.pos++
	}
	return v
}
