package log

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"
)

// vectorFile is the form of spec/vectors/log/*.json (F-07's vector file form, as C-03a's).
type vectorFile struct {
	Area    string   `json:"area"`
	Op      string   `json:"op"`
	Vectors []vector `json:"vectors"`
}

type vector struct {
	ID     string          `json:"id"`
	Desc   string          `json:"desc"`
	Input  json.RawMessage `json:"input"`
	Expect json.RawMessage `json:"expect"` // expect.output once loaded
}

func loadVectors(t *testing.T, name, op string) []vector {
	t.Helper()
	raw, err := os.ReadFile("../../../spec/vectors/log/" + name) // #nosec G304 -- a vector file of spec/vectors/log
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if f.Area != "log" || f.Op != op || len(f.Vectors) == 0 {
		t.Fatalf("%s: area %q op %q with %d vectors", name, f.Area, f.Op, len(f.Vectors))
	}
	for i := range f.Vectors {
		f.Vectors[i].Expect = expectOutput(t, name, f.Vectors[i].ID, f.Vectors[i].Expect)
	}
	return f.Vectors
}

// expectOutput is a vector's expect.output (F-07 4.1: the expected answer lives there).
func expectOutput(t *testing.T, name, id string, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var e struct {
		Output json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(raw, &e); err != nil || len(e.Output) == 0 {
		t.Fatalf("%s %s: no expect.output (%v)", name, id, err)
	}
	return e.Output
}

// vfield is a field of a vector's input.
type vfield struct {
	Key   string   `json:"key"`
	Str   *string  `json:"str"`
	Int   *int64   `json:"int"`
	Uint  *string  `json:"uint"`
	Bool  *bool    `json:"bool"`
	Code  *string  `json:"code"`
	Iface *string  `json:"iface"`
	Group []vfield `json:"group"`
	Known *bool    `json:"known"`
	Text  *vtext   `json:"text"`
}

// vtext is a long text: prefix, then repeat times n.
type vtext struct {
	Prefix string `json:"prefix"`
	Repeat string `json:"repeat"`
	Times  int    `json:"times"`
}

func (v *vtext) String() string {
	if v == nil {
		return ""
	}
	b := []byte(v.Prefix)
	for range v.Times {
		b = append(b, v.Repeat...)
	}
	return string(b)
}

func (v vfield) field(t *testing.T) Field {
	var f Field
	switch {
	case v.Str != nil:
		f = Str(v.Key, *v.Str)
	case v.Text != nil:
		f = Str(v.Key, v.Text.String())
	case v.Int != nil:
		f = Int(v.Key, *v.Int)
	case v.Uint != nil:
		n, err := strconv.ParseUint(*v.Uint, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		f = Uint(v.Key, n)
	case v.Bool != nil:
		f = Bool(v.Key, *v.Bool)
	case v.Code != nil:
		f = Code(v.Key, *v.Code)
	case v.Iface != nil:
		f = Iface(v.Key, *v.Iface)
	default:
		gs := make([]Field, 0, len(v.Group))
		for _, g := range v.Group {
			gs = append(gs, g.field(t))
		}
		f = Group(v.Key, gs...)
	}
	return Maybe(f, v.Known == nil || *v.Known)
}

// lineInput is the input of op line: a logging call and the stamp.
type lineInput struct {
	Level        string   `json:"level"`
	Comp         string   `json:"comp"`
	Sub          string   `json:"sub"`
	Event        string   `json:"event"`
	Msg          string   `json:"msg"`
	MsgHex       string   `json:"msg_hex"`
	MsgText      *vtext   `json:"msg_text"`
	Fields       []vfield `json:"fields"`
	Err          *string  `json:"err"`
	ErrText      *vtext   `json:"err_text"`
	Stack        *string  `json:"stack"`
	StackText    *vtext   `json:"stack_text"`
	Src          string   `json:"src"`
	Ev           *int64   `json:"ev"`
	Wall         string   `json:"wall"`
	Boot         *string  `json:"boot"`
	Mono         *int64   `json:"mono"`
	PID          int      `json:"pid"`
	Seq          int64    `json:"seq"`
	Synced       bool     `json:"synced"`
	Scrubber     bool     `json:"scrubber"`
	RefusedNames []string `json:"refused_names"`
}

// nameScrubber scrubs nothing and refuses the vector's names (the vector's stand-in for C-04).
type nameScrubber struct{ refused []string }

func (n nameScrubber) Scrub(dst, src []byte) []byte { return append(dst, src...) }
func (n nameScrubber) RefusedName(s string) bool {
	for _, r := range n.refused {
		if r == s {
			return true
		}
	}
	return false
}

// encodeInput runs a vector's call through prepare and fit, with the vector's stamp.
func encodeInput(t *testing.T, in lineInput) []byte {
	t.Helper()
	c := &Core{}
	if in.Scrubber {
		c.scrub.set(nameScrubber{refused: in.RefusedNames})
	}
	comp, ok := ComponentByCode(in.Comp)
	lvl, lok := ParseLevel(in.Level)
	if !ok || !lok {
		t.Fatalf("component %q or level %q unknown", in.Comp, in.Level)
	}
	st := &compState{core: c, comp: comp}
	p := st.prepareText(lvl, in.Sub, in.Event, in.msg(t), in.err(), in.fields(t))
	p.stack.orig = escapedString(in.stack())
	p.src = in.Src
	wall, err := time.Parse(time.RFC3339Nano, in.Wall)
	if err != nil {
		t.Fatal(err)
	}
	p.time, p.pid = wall, in.PID
	p.boot, p.mono, p.unsynced = unknownBoot, 0, true
	if in.Boot != nil && in.Mono != nil {
		p.boot, p.mono, p.unsynced = *in.Boot, *in.Mono, false
	}
	p.unsynced = p.unsynced || !in.Synced
	if in.Ev != nil {
		p.ev, p.hasEv = *in.Ev, true
	}
	return p.fit().withSeq(in.Seq)
}

func (in lineInput) msg(t *testing.T) string {
	switch {
	case in.MsgHex != "":
		b, err := hex.DecodeString(in.MsgHex)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	case in.MsgText != nil:
		return in.MsgText.String()
	}
	return in.Msg
}

func (in lineInput) err() error {
	switch {
	case in.Err != nil:
		return errors.New(*in.Err)
	case in.ErrText != nil:
		return errors.New(in.ErrText.String())
	}
	return nil
}

func (in lineInput) stack() string {
	if in.Stack != nil {
		return *in.Stack
	}
	return in.StackText.String()
}

func (in lineInput) fields(t *testing.T) []Field {
	out := make([]Field, 0, len(in.Fields))
	for _, f := range in.Fields {
		out = append(out, f.field(t))
	}
	return out
}

// T-C03-01 (T-LOG-1), T-C03-02: the line vectors of spec/vectors/log/line.json, byte for byte.
func TestLineVectors(t *testing.T) {
	for _, v := range loadVectors(t, "line.json", "line") {
		t.Run(v.ID, func(t *testing.T) {
			var in lineInput
			var want struct {
				Line string `json:"line"`
			}
			if err := json.Unmarshal(v.Input, &in); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(v.Expect, &want); err != nil {
				t.Fatal(err)
			}
			if got := string(encodeInput(t, in)); got != want.Line {
				t.Errorf("%s\n got %q\nwant %q", v.Desc, got, want.Line)
			}
		})
	}
}
