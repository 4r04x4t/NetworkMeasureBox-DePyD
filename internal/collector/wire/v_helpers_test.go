package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. Helpers shared by the v_*_test.go files.

import (
	"strconv"
	"strings"
)

const vUID = "nmb-abcd-efgh-jkmn"
const vNow = int64(1_800_000_000_000)

func vOpt() Options { return Options{Limits: IngestLimits(), NowMs: vNow} }

func vIngest(body string) (map[string]any, string) {
	in, r := ParseIngest([]byte(body), vOpt())
	if r != RefNone {
		return nil, r.Code()
	}
	return ingestOutput(in), ""
}

// ue writes the escapes of a test input: "~u" is a backslash and u, "~xNN" the byte NN, "~FFFD"
// the replacement character, any other "~" a backslash. (The verifier's editor rewrites real
// escapes in a source file, so the tests spell them this way.)
func ue(s string) string {
	var out []byte
	for k := 0; k < len(s); k++ {
		switch {
		case s[k] != '~':
			out = append(out, s[k])
		case strings.HasPrefix(s[k:], "~FFFD"):
			out = append(out, 0xef, 0xbf, 0xbd)
			k += 4
		case k+3 < len(s) && s[k+1] == 'x':
			b, err := strconv.ParseUint(s[k+2:k+4], 16, 8)
			if err != nil {
				panic("ue: no hex byte in " + s)
			}
			out = append(out, byte(b))
			k += 3
		default:
			out = append(out, 0x5c)
		}
	}
	return string(out)
}

func vBody(rest string) string {
	if rest == "" {
		return `{"box_uid": "` + vUID + `"}`
	}
	return `{"box_uid": "` + vUID + `", ` + rest + `}`
}

// decoderBytes is every buffer of a decoder in which text of a body can stand: the scratch
// memory of a row, the body's own texts, the box id, the name read last and the unknown names.
func decoderBytes(b *body) []byte {
	out := append([]byte(nil), b.room[:]...)
	out = append(out, b.hroom[:]...)
	out = append(out, b.uid[:]...)
	out = append(out, b.sc.name[:]...)
	for k := range b.sc.unk {
		for j := range b.sc.unk[k].name {
			out = append(out, b.sc.unk[k].name[j][:]...)
		}
	}
	return out
}

// vRand is a small repeatable generator for the generated cases: the tests need the same cases
// on every run and on every machine, nothing else. It is a 31-bit linear congruential
// generator in plain int arithmetic (the low 31 bits come out the same where int has 32 bits).
type vRand struct{ s int }

const vRandMask = 1<<31 - 1

func newRand(seed int) *vRand {
	r := &vRand{s: seed & vRandMask}
	r.step()
	return r
}

// step moves the generator on and gives its high 15 bits.
func (r *vRand) step() int {
	r.s = (r.s*1103515245 + 12345) & vRandMask
	return r.s >> 16
}

// Intn is a number in 0..n-1.
func (r *vRand) Intn(n int) int {
	return (r.step()<<15 | r.step()) % n
}
