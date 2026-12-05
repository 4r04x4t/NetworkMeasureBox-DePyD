package donate

import (
	"encoding/hex"
	"math/big"
	"math/bits"
	"strings"
	"testing"
)

// The checks of Python's tests/test_donate.py, ported: a mistyped character in an address
// fails here instead of sending money elsewhere.

func byKey(t *testing.T, key string) string {
	t.Helper()
	for _, a := range Addresses() {
		if a.Key == key {
			return a.Address
		}
	}
	t.Fatalf("no address %s", key)
	return ""
}

const bech32Chars = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

// bech32Kind: the checksum kind (BIP-173 bech32 or BIP-350 bech32m, "" for neither), the
// witness version and the program length in bytes.
func bech32Kind(addr string) (string, int, int) {
	i := strings.LastIndexByte(addr, '1')
	hrp, data := addr[:i], addr[i+1:]
	gen := [5]uint32{0x3B6A57B2, 0x26508E6D, 0x1EA119FA, 0x3D4233DD, 0x2A1462B3}
	var vals []uint32
	for _, c := range hrp {
		vals = append(vals, uint32(c)>>5) // #nosec G115 -- small test values; a Linux uid fits uint32
	}
	vals = append(vals, 0)
	for _, c := range hrp {
		vals = append(vals, uint32(c)&31) // #nosec G115 -- small test values; a Linux uid fits uint32
	}
	var values []int
	for _, c := range data {
		v := strings.IndexRune(bech32Chars, c)
		if v < 0 {
			return "", -1, -1
		}
		values = append(values, v)
		vals = append(vals, uint32(v)) // #nosec G115 -- small test values; a Linux uid fits uint32
	}
	chk := uint32(1)
	for _, v := range vals {
		top := chk >> 25
		chk = (chk&0x1FFFFFF)<<5 ^ v
		for j := range 5 {
			if (top>>j)&1 == 1 {
				chk ^= gen[j]
			}
		}
	}
	kind := map[uint32]string{1: "bech32", 0x2BC830A3: "bech32m"}[chk]
	return kind, values[0], (len(values) - 7) * 5 / 8
}

// keccakRC are Keccak-f[1600]'s round constants.
var keccakRC = [24]uint64{0x1, 0x8082, 0x800000000000808A, 0x8000000080008000, 0x808B, 0x80000001, 0x8000000080008081,
	0x8000000000008009, 0x8A, 0x88, 0x80008009, 0x8000000A, 0x8000808B, 0x800000000000008B,
	0x8000000000008089, 0x8000000000008003, 0x8000000000008002, 0x8000000000000080, 0x800A,
	0x800000008000000A, 0x8000000080008081, 0x8000000000008080, 0x80000001, 0x8000000080008008}

// keccakRot are the rho step's rotations, by lane.
var keccakRot = [5][5]int{{0, 36, 3, 41, 18}, {1, 44, 10, 45, 2}, {62, 6, 43, 15, 61}, {28, 55, 25, 21, 56}, {27, 20, 39, 8, 14}}

// keccakRound is one round of Keccak-f[1600] (theta, rho and pi, chi, iota with c).
func keccakRound(s *[5][5]uint64, c uint64) {
	var col, d [5]uint64
	for x := range 5 {
		col[x] = s[x][0] ^ s[x][1] ^ s[x][2] ^ s[x][3] ^ s[x][4]
	}
	for x := range 5 {
		d[x] = col[(x+4)%5] ^ bits.RotateLeft64(col[(x+1)%5], 1)
	}
	var b [5][5]uint64
	for x := range 5 {
		for y := range 5 {
			b[y][(2*x+3*y)%5] = bits.RotateLeft64(s[x][y]^d[x], keccakRot[x][y])
		}
	}
	for x := range 5 {
		for y := range 5 {
			s[x][y] = b[x][y] ^ (^b[(x+1)%5][y] & b[(x+2)%5][y])
		}
	}
	s[0][0] ^= c
}

func keccak256(msg []byte) []byte {
	const rate = 136
	data := append(append([]byte(nil), msg...), 0x01)
	for len(data)%rate != 0 {
		data = append(data, 0)
	}
	data[len(data)-1] |= 0x80
	var s [5][5]uint64
	le := func(b []byte) (v uint64) {
		for i := 7; i >= 0; i-- {
			v = v<<8 | uint64(b[i])
		}
		return v
	}
	for off := 0; off < len(data); off += rate {
		for i := range 17 {
			s[i%5][i/5] ^= le(data[off+8*i:])
		}
		for _, c := range keccakRC {
			keccakRound(&s, c)
		}
	}
	out := make([]byte, 0, 32)
	for i := range 4 {
		v := s[i%5][i/5]
		for range 8 {
			out = append(out, byte(v))
			v >>= 8
		}
	}
	return out
}

func TestKeccakReference(t *testing.T) {
	if got := hex.EncodeToString(keccak256(nil)); got != "c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470" {
		t.Fatalf("keccak256(\"\") = %s", got)
	}
}

func TestBitcoinNativeSegwit(t *testing.T) {
	if k, v, n := bech32Kind(byKey(t, "btc_segwit")); k != "bech32" || v != 0 || n != 20 {
		t.Fatalf("got %s v%d %d bytes", k, v, n)
	}
}

func TestBitcoinTaproot(t *testing.T) {
	if k, v, n := bech32Kind(byKey(t, "btc_taproot")); k != "bech32m" || v != 1 || n != 32 {
		t.Fatalf("got %s v%d %d bytes", k, v, n)
	}
}

func TestSolanaIsA32ByteKey(t *testing.T) {
	const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	s := byKey(t, "sol")
	n := new(big.Int)
	for _, c := range s {
		i := strings.IndexRune(alphabet, c)
		if i < 0 {
			t.Fatalf("%q is not base58", c)
		}
		n.Mul(n, big.NewInt(58)).Add(n, big.NewInt(int64(i)))
	}
	if size := (n.BitLen()+7)/8 + len(s) - len(strings.TrimLeft(s, "1")); size != 32 {
		t.Fatalf("%d bytes, want 32", size)
	}
}

func eip55(hexpart string) string {
	digest := hex.EncodeToString(keccak256([]byte(strings.ToLower(hexpart))))
	var b strings.Builder
	for i, c := range strings.ToLower(hexpart) {
		if c >= 'a' && c <= 'f' && digest[i] >= '8' {
			c -= 'a' - 'A'
		}
		b.WriteRune(c)
	}
	return b.String()
}

func TestEVMEIP55Checksum(t *testing.T) {
	a := byKey(t, "evm")
	if !strings.HasPrefix(a, "0x") || len(a) != 42 || eip55(a[2:]) != a[2:] {
		t.Fatalf("%s: EIP-55 checksum wrong, want 0x%s", a, eip55(a[2:]))
	}
}

// The checks find a typo: one changed character fails each of them.
func TestChecksFindATypo(t *testing.T) {
	if k, _, _ := bech32Kind(strings.Replace(byKey(t, "btc_segwit"), "q6", "q7", 1)); k != "" {
		t.Error("bech32 typo not found")
	}
	if k, _, _ := bech32Kind(strings.Replace(byKey(t, "btc_taproot"), "fwm", "fwn", 1)); k != "" {
		t.Error("bech32m typo not found")
	}
	a := byKey(t, "evm")[2:]
	if bad := strings.Replace(a, "B12", "b12", 1); eip55(bad) == bad {
		t.Error("EIP-55 typo not found")
	}
}

func TestListAndText(t *testing.T) {
	l := Addresses()
	if len(l) != 4 {
		t.Fatalf("%d addresses", len(l))
	}
	l[0].Address = "x"
	if Addresses()[0].Address == "x" {
		t.Fatal("Addresses hands out the list itself")
	}
	if got := PlainText("  "); !strings.HasPrefix(got, "  Solana: An7eo") || strings.Count(got, "\n") != 3 {
		t.Fatalf("PlainText = %q", got)
	}
}
