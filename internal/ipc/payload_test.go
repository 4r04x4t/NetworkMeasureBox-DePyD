package ipc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-C03-81 (O-F04-353): a result of 63 KiB answers inside one 64 KiB frame; a result that
// would pass the frame is answered internal, never cut or sent over the limit.
func TestPayloadInsideTheFrame(t *testing.T) {
	sized := func(name string, n int) Verb {
		return Verb{Spec: Spec{Name: name, Callers: anyComponent()}, Handle: func(context.Context, *Request) (any, error) {
			return map[string]string{"d": strings.Repeat("x", n)}, nil
		}}
	}
	b := newBed(t, []string{"netd"}, sized("status.get", 63<<10-len(`{"d":""}`)), sized("status.big", 64<<10))
	r := b.raw()
	r.send(statusGet)
	if got := r.line(); len(got) > 64<<10 || !strings.HasPrefix(got, `{"v":1,"id":1,"ok":true,"result":{"d":"x`) {
		t.Fatalf("a 63 KiB result: %d bytes, %q", len(got), cut(got))
	}
	r.send(`{"v":1,"id":2,"verb":"status.big","args":{}}` + "\n")
	checkError(t, r.line(), 2, CodeInternal)
}

// textVector is the form of spec/vectors/ipc/config-import-escape.json.
type textVector struct {
	ID    string `json:"id"`
	Input struct {
		Fixture  string `json:"text_fixture"`
		Hex      string `json:"text_hex"`
		MaxFrame int    `json:"max_frame"`
	} `json:"input"`
	Expect struct {
		Output *struct {
			Member       string `json:"member"`
			EncodedBytes int    `json:"encoded_bytes"`
		} `json:"output"`
		Error *struct {
			Code Code `json:"code"`
		} `json:"error"`
	} `json:"expect"`
}

// T-C03-81 (O-F04-354): the vectors ipc/config-import-escape: text_b64 for 1 MiB of '"', text
// for UTF-8 that fits, text_b64 for bytes that are not UTF-8, a refusal for what fits in neither.
func TestTextArgVectors(t *testing.T) {
	const area = "../../spec/vectors/ipc/"
	raw, err := os.ReadFile(area + "config-import-escape.json")
	if err != nil {
		t.Fatal(err)
	}
	var vf struct {
		Vectors []textVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &vf); err != nil || len(vf.Vectors) < 4 {
		t.Fatalf("vectors: %v (%d)", err, len(vf.Vectors))
	}
	fixtures := fixtureSums(t, area)
	for _, v := range vf.Vectors {
		in := vectorText(t, area, v, fixtures)
		got, err := TextArg(in, v.Input.MaxFrame)
		if v.Expect.Error != nil {
			if CodeOf(err) != v.Expect.Error.Code {
				t.Errorf("%s: %v, want %s", v.ID, err, v.Expect.Error.Code)
			}
			continue
		}
		member, enc := describeText(t, got)
		if err != nil || member != v.Expect.Output.Member || enc != v.Expect.Output.EncodedBytes {
			t.Errorf("%s: %s of %d bytes (%v), want %s of %d", v.ID, member, enc, err, v.Expect.Output.Member, v.Expect.Output.EncodedBytes)
		}
		if back, err := got.Bytes(len(in)); err != nil || !bytes.Equal(back, in) {
			t.Errorf("%s: the receiving half gives %d bytes, %v", v.ID, len(back), err)
		}
	}
}

func vectorText(t *testing.T, area string, v textVector, sums map[string]string) []byte {
	t.Helper()
	if v.Input.Fixture == "" {
		b, err := hex.DecodeString(v.Input.Hex)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b, err := os.ReadFile(filepath.Join(area, filepath.FromSlash(v.Input.Fixture))) // #nosec G304 -- a fixture of spec/vectors/ipc
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != sums[v.Input.Fixture] {
		t.Fatalf("fixture %s does not match its SHA-256 in fixtures.json", v.Input.Fixture)
	}
	return b
}

func fixtureSums(t *testing.T, area string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(area + "fixtures.json") // #nosec G304 -- the fixture index of spec/vectors/ipc
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Fixtures []struct{ Path, Sha256 string } `json:"fixtures"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range fx.Fixtures {
		out[f.Path] = f.Sha256
	}
	return out
}

// describeText names the member TextArg chose and the size of its encoded value.
func describeText(t *testing.T, x Text) (string, int) {
	t.Helper()
	switch {
	case x.Text != nil && x.B64 == nil:
		b, _ := Marshal(*x.Text)
		return "text", len(b)
	case x.B64 != nil && x.Text == nil:
		return "text_b64", len(*x.B64) + 2
	}
	t.Fatal("TextArg set both members or none")
	return "", 0
}

// A config.import request with the 1 MiB text of '"' travels whole to the root peer's handler
// (the frame is measured after encoding, without HTML escaping).
func TestConfigImportCarriesTheEscapedText(t *testing.T) {
	text := bytes.Repeat([]byte(`"`), 1<<20)
	got := make(chan []byte, 1)
	v := Verb{Spec: Spec{Name: "config.import", Callers: Callers{Components: []string{"priv"}}, MaxFrame: MaxFrameLimit},
		Handle: func(_ context.Context, r *Request) (any, error) {
			var a struct {
				Mode string `json:"mode"`
				Text
			}
			if err := r.Decode(&a); err != nil {
				return nil, err
			}
			b, err := a.Bytes(1 << 20)
			got <- b
			return nil, err
		}}
	b := newBed(t, []string{"config"}, v)
	b.peers.set("priv")
	cl := b.dial(v.Spec)
	arg, err := TextArg(text, MaxFrameLimit)
	if err != nil || arg.B64 == nil {
		t.Fatalf("TextArg: %v", err)
	}
	if err := cl.Call(b.ctx, "config.import", struct {
		Mode string `json:"mode"`
		Text
	}{"whole", arg}, nil); err != nil {
		t.Fatalf("config.import: %v", err)
	}
	if !bytes.Equal(<-got, text) {
		t.Fatal("the text arrived changed")
	}
	if e, err := Marshal("<&>"); err != nil || string(e) != `"<&>"` {
		t.Fatalf("the encoder escapes HTML characters: %s", e)
	}
	for in, want := range map[string]string{"a\u2028b\u2029": "\"a\u2028b\u2029\"", `\u2028`: `"\\u2028"`,
		"\\\u2029": "\"\\\\\u2029\"", "\x01\u2028": "\"\\u0001\u2028\""} {
		if e, err := Marshal(in); err != nil || string(e) != want {
			t.Errorf("Marshal(%q) = %q, want %q (line separators as they are, review round 1)", in, e, want)
		}
	}
}

// O-F04-293: CheckErrorBody refuses every body that is not the one error body (members by their
// exact names, review round 1: encoding/json alone reads the body with "CODE":"busy" as busy).
func TestCheckErrorBodyRefuses(t *testing.T) {
	good := `{"code":"refused","key":"ipc.error.refused","detail":"x","params":{"reason":"not_caller"}}`
	if _, err := CheckErrorBody([]byte(good)); err != nil {
		t.Fatalf("a good body: %v", err)
	}
	for _, bad := range []string{`{"code":"refused","key":"api.error.refused","detail":"x"}`,
		`{"code":"nope","key":"ipc.error.nope","detail":"x"}`, `{"code":"refused","key":"ipc.error.refused"}`,
		`{"code":"refused","key":"ipc.error.refused","detail":"x","extra":1}`,
		`{"code":"refused","key":"ipc.error.refused","detail":"` + strings.Repeat("d", 1024+1) + `"}`,
		`{"code":"refused","code":"refused","key":"ipc.error.refused","detail":"x"}`, `[]`,
		`{"code":"refused","key":"ipc.error.refused","detail":"x","CODE":"busy","KEY":"ipc.error.busy"}`,
		`{"CODE":"busy","KEY":"ipc.error.busy","DETAIL":"x"}`, `{"code":"refused","key":"ipc.error.refused","detail":null}`} {
		if _, err := CheckErrorBody([]byte(bad)); err == nil {
			t.Errorf("accepted %s", cut(bad))
		}
	}
	if e := NewError("made_up", strings.Repeat("é", 1024)); e.Code != CodeInternal || len(e.Detail) > 1024 {
		t.Fatalf("NewError: %s, %d bytes", e.Code, len(e.Detail))
	}
}

// A handler's own error text never reaches the answer: any error that is not *Error is
// answered internal with a fixed detail.
func TestHandlerErrorTextHidden(t *testing.T) {
	v := Verb{Spec: Spec{Name: "status.get", Callers: anyComponent()}, Handle: func(context.Context, *Request) (any, error) {
		return nil, os.ErrPermission
	}}
	b := newBed(t, []string{"netd"}, v)
	r := b.raw()
	r.send(statusGet)
	line := r.line()
	e := checkError(t, line, 1, CodeInternal)
	if e.Detail != "internal error" || strings.Contains(line, "permission") {
		t.Fatalf("answer %q", line)
	}
}
