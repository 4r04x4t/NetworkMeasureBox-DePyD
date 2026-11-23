package echo

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// vectorFile is spec/vectors/probe/echo-parse.json: F-05's golden of the ICMP echo reply
// parser (brief F-05 3.7; Python's parse_echo_reply run on the same bytes).
type vectorFile struct {
	Area, Op string
	Vectors  []struct {
		ID    string
		Input struct {
			Family uint8
			Hex    string
		}
		Expect struct {
			Error  string
			Output *vectorReply
		}
		Provenance struct{ Python string }
	}
}

// vectorReply is the expected reply of a vector.
type vectorReply struct {
	ID, Seq      uint16
	Nonce        string
	Gen, Counter uint32
}

// checkVector parses one vector's bytes and compares with its error code or reply.
func checkVector(t *testing.T, id, hexBytes string, fam uint8, wantErr string, o *vectorReply) {
	t.Helper()
	b, err := hex.DecodeString(hexBytes)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	got, err := Parse(b, Family(fam))
	if o == nil {
		if errCodes[err] != wantErr {
			t.Errorf("%s: error %v, want %s", id, err, wantErr)
		}
		return
	}
	want := Reply{ID: o.ID, Seq: o.Seq, Token: Token{Gen: o.Gen, Counter: o.Counter}}
	if _, err := fmt.Sscanf(o.Nonce, "%x", &want.Token.Nonce); err != nil {
		t.Fatalf("%s: nonce %q", id, o.Nonce)
	}
	if err != nil || got != want {
		t.Errorf("%s: %+v, %v; want %+v", id, got, err, want)
	}
}

var errCodes = map[error]string{ErrShort: "short", ErrNotReply: "not_reply", ErrBadCode: "bad_code"}

// T-M01-28 (parser part), KF-0222: the golden of F-05 (the "ICMP echo reply" row): every case
// gives the expected native result; the cases where Python is wrong or not comparable say so.
func TestGoldenEchoReply(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "vectors", "probe", "echo-parse.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vf vectorFile
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "probe" || vf.Op != "echo_parse" || len(vf.Vectors) < 10 {
		t.Fatalf("vector file: %v", err)
	}
	verdicts := map[string]int{}
	for _, v := range vf.Vectors {
		verdicts[v.Provenance.Python]++
		checkVector(t, v.ID, v.Input.Hex, v.Input.Family, v.Expect.Error, v.Expect.Output)
	}
	if verdicts["same"] == 0 || verdicts["python_wrong"] == 0 || verdicts["not_comparable"] == 0 {
		t.Errorf("verdicts %v: the golden must hold same, python_wrong and not_comparable cases", verdicts)
	}
}

// T-M01-02 (format part): a built request has the layout of brief 3.4.2, identifier and checksum
// 0 for the kernel, and the reply the kernel makes of it (type 0, same bytes) parses back to the
// same sequence and token.
func TestBuildLayoutAndRoundTrip(t *testing.T) {
	tok := Token{Nonce: 0x0102030405060708, Gen: 3, Counter: 0xfffffffe}
	for _, fam := range []Family{V4, V6} {
		b, err := Build(make([]byte, MsgLen+10), fam, 0xbeef, tok, 1762862400123456789)
		if err != nil || len(b) != MsgLen {
			t.Fatalf("build %d: %d bytes, %v", fam, len(b), err)
		}
		req, _ := requestType(fam)
		if b[0] != req || b[1] != 0 || binary.BigEndian.Uint32(b[2:]) != 0 || binary.BigEndian.Uint16(b[6:]) != 0xbeef {
			t.Fatalf("header %x", b[:HeaderLen])
		}
		if binary.BigEndian.Uint64(b[HeaderLen+wallOff:]) != 1762862400123456789 || b[HeaderLen+patternOff] != 0 || b[MsgLen-1] != 31 {
			t.Fatalf("payload %x", b[HeaderLen:])
		}
		rep, _ := replyType(fam)
		reply := append([]byte(nil), b...)
		reply[0] = rep
		binary.BigEndian.PutUint16(reply[4:], 0x4242)
		got, err := Parse(reply, fam)
		if err != nil || got != (Reply{ID: 0x4242, Seq: 0xbeef, Token: tok}) {
			t.Fatalf("parse %d: %+v %v", fam, got, err)
		}
		if _, err := Parse(b, fam); !errors.Is(err, ErrNotReply) {
			t.Fatalf("own request parsed as a reply: %v", err)
		}
	}
}

// Build and Parse refuse a short buffer and an unknown family.
func TestBuildAndParseRefuse(t *testing.T) {
	if _, err := Build(make([]byte, MsgLen-1), V4, 1, Token{}, 0); !errors.Is(err, ErrShort) {
		t.Fatalf("short buffer: %v", err)
	}
	if _, err := Build(make([]byte, MsgLen), Family(5), 1, Token{}, 0); !errors.Is(err, ErrFamily) {
		t.Fatalf("bad family: %v", err)
	}
	if _, err := Parse(make([]byte, MsgLen), Family(0)); !errors.Is(err, ErrFamily) {
		t.Fatalf("bad family: %v", err)
	}
}

// A built request allocates nothing (the probe builds into one buffer per socket).
func TestBuildAllocatesNothing(t *testing.T) {
	buf := make([]byte, MsgLen)
	if n := testing.AllocsPerRun(100, func() { _, _ = Build(buf, V4, 1, Token{}, 0) }); n != 0 {
		t.Fatalf("%v allocations per request", n)
	}
}

// FuzzICMPEcho (F-06 5.5.5, brief M-01 8.2 FuzzEchoReply): any bytes never panic, and what is
// accepted is exactly what brief 3.4.3 accepts: long enough, reply type, code 0; a reply parsed
// once parses the same again after being rebuilt from its fields.
func FuzzICMPEcho(f *testing.F) {
	b, _ := Build(make([]byte, MsgLen), V4, 7, Token{Nonce: 1, Gen: 1, Counter: 1}, 0)
	b[0] = TypeEchoReply4
	f.Add(b, uint8(4))
	f.Add(b[:MinReplyLen], uint8(4))
	f.Add(b[:MinReplyLen-1], uint8(4))
	f.Add([]byte{}, uint8(6))
	f.Add([]byte{TypeEchoReply6, 0, 0, 0, 0, 1, 0, 2}, uint8(6))
	f.Fuzz(func(t *testing.T, data []byte, fam uint8) {
		r, err := Parse(data, Family(fam))
		if err != nil {
			return
		}
		want, _ := replyType(Family(fam))
		if len(data) < MinReplyLen || data[0] != want || data[1] != 0 {
			t.Fatalf("accepted %x", data)
		}
		rb, err := Build(make([]byte, MsgLen), Family(fam), r.Seq, r.Token, 0)
		if err != nil {
			t.Fatal(err)
		}
		rb[0] = want
		binary.BigEndian.PutUint16(rb[4:], r.ID)
		if again, err := Parse(rb, Family(fam)); err != nil || again != r {
			t.Fatalf("rebuilt %+v, %v; want %+v", again, err, r)
		}
	})
}
