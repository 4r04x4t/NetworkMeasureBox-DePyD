package ipc

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The table check (what speccheck refuses in spec/ipc/verbs.json, brief 3.11.3, O-F04-365,
// O-F04-654): max_frame within 64 KiB..1,536 KiB, answer_timeout_s within 1..3,600, at least one
// caller, callers that are component codes, unique verb codes, no stream that holds its
// connection.
func TestValidateSpecs(t *testing.T) {
	ok := []Spec{{Name: "status.get", Callers: Callers{AnyComponent: true}},
		{Name: "config.import", Callers: Callers{Components: []string{"priv"}}, MaxFrame: MaxFrameLimit},
		{Name: "speed.hold", Callers: Callers{Components: []string{"priv"}}, AnswerTimeout: 900 * time.Second, HoldsConnection: true}}
	if err := ValidateSpecs(ok); err != nil {
		t.Fatalf("a good table: %v", err)
	}
	base := Spec{Name: "x.y", Callers: Callers{Components: []string{"web"}}}
	bad := map[string]Spec{
		"max_frame over 1,536 KiB": {Name: "x.y", Callers: base.Callers, MaxFrame: 1536<<10 + 1},
		"max_frame under 64 KiB":   {Name: "x.y", Callers: base.Callers, MaxFrame: 1024},
		"answer over 3,600 s":      {Name: "x.y", Callers: base.Callers, AnswerTimeout: 3601 * time.Second},
		"answer under 1 s":         {Name: "x.y", Callers: base.Callers, AnswerTimeout: time.Millisecond},
		"no caller":                {Name: "x.y"},
		"caller not a code":        {Name: "x.y", Callers: Callers{Components: []string{"Web"}}},
		"name not a code":          {Name: "x..y", Callers: base.Callers},
		"stream holding":           {Name: "x.y", Callers: base.Callers, Stream: true, HoldsConnection: true},
	}
	for what, s := range bad {
		if err := ValidateSpecs([]Spec{s}); err == nil {
			t.Errorf("a row with %s was accepted", what)
		}
	}
	if err := ValidateSpecs([]Spec{base, base}); err == nil {
		t.Error("a verb listed twice was accepted")
	}
	for _, name := range []string{"a", "status.get", "own_action.begin", "speed.ookla_clear", "a1.b2"} {
		if !VerbCode(name) {
			t.Errorf("VerbCode(%q) = false", name)
		}
	}
	for _, name := range []string{"", ".a", "a.", "A", "1a", "a..b", "a-b", "a.1", strings.Repeat("a", 65)} {
		if VerbCode(name) {
			t.Errorf("VerbCode(%q) = true", name)
		}
	}
}

// FuzzIPCFrame (brief 6.2; O-F04-365): any byte stream, read at the default limit and at a
// verb's max_frame, gives frames no longer than the limit, and every frame decodes to a request
// that keeps the frame's rules or to an error body, never a panic; a decoded request's own
// source passes the own-source check only when its member of exactly the name source is the
// peer's. grow puts the fuzz input's first frame next to the limit (up to 255 bytes on either
// side; leading spaces are JSON whitespace), so both sides of both limits are fuzzed (review
// round 1).
func FuzzIPCFrame(f *testing.F) {
	f.Add([]byte(`{"v":1,"id":1,"verb":"status.get","args":{}}`+"\n"), false, uint8(0))
	f.Add([]byte(`{"v":1,"id":9007199254740991,"verb":"a.b","args":{"x":[1,{"y":null}]}}`+"\n{}\n"), true, uint8(0))
	f.Add([]byte(`{"v":1,"id":"1","verb":"a","args":{}}`+"\n"+`{"v":1,"id":1,"id":2}`+"\n"), false, uint8(0))
	f.Add([]byte(`{"v":1,"id":2,"verb":"own_action.begin","args":{"source":"web","Source":"netd"}}`+"\n"), false, uint8(0))
	f.Add([]byte(`{"v":1,"id":3,"verb":"status.get","args":{}}`+"\n"), false, uint8(40))
	f.Add([]byte(`{"v":1,"id":4,"verb":"config.import","args":{}}`+"\n"), true, uint8(50))
	f.Add([]byte(`{"v":1,"id":5,"verb":"config.import","args":{}}`+"\n"), true, uint8(30))
	f.Add(bytes.Repeat([]byte("x"), 70<<10), false, uint8(0))
	f.Fuzz(func(t *testing.T, stream []byte, big bool, grow uint8) {
		limit := DefaultMaxFrame
		if big {
			limit = MaxFrameLimit
		}
		if grow > 0 {
			stream = append(bytes.Repeat([]byte(" "), max(0, limit-int(grow))), stream...)
		}
		fr := newFrameReader(bytes.NewReader(stream))
		line, err := fr.next(limit)
		if len(stream) > limit && !bytes.Contains(stream[:limit], []byte("\n")) && !errors.Is(err, errTooLong) {
			t.Fatalf("a stream without a newline in its first %d bytes gave %v, not errTooLong", limit, err)
		}
		for i := 0; err == nil && i < 64; i++ {
			if len(line) > limit || line[len(line)-1] != '\n' {
				t.Fatalf("frame of %d bytes over the limit %d or without its newline", len(line), limit)
			}
			checkDecoded(t, line)
			line, err = fr.next(limit)
		}
	})
}

func checkDecoded(t *testing.T, line []byte) {
	t.Helper()
	req, e := decodeRequest(line)
	if e != nil {
		if e.Key != KeyPrefix+string(e.Code) || len(e.Detail) > MaxDetailBytes {
			t.Fatalf("error body %+v", e)
		}
		return
	}
	if req.ID < 1 || req.ID > MaxID || !VerbCode(req.Verb) || !isObject(req.Args) {
		t.Fatalf("decoded request breaks the rules: %+v", req)
	}
	var exact map[string]json.RawMessage
	_ = json.Unmarshal(req.Args, &exact)
	if ownSource(req.Args, []string{"netd"}) && string(exact["source"]) != `"netd"` {
		t.Fatalf("args %s passed the own-source check of netd", req.Args)
	}
}

// FuzzTextBytes (review round 1): the receiving half of a text argument (config.import's text or
// text_b64, from another process) gives at most its limit, the bytes of exactly one member, and
// an error for anything else, never a panic.
func FuzzTextBytes(f *testing.F) {
	f.Add("abc", "", uint8(0), uint16(8))
	f.Add("", "aGVsbG8=", uint8(1), uint16(5))
	f.Add("", "aGVsbG8", uint8(1), uint16(5))
	f.Add("x", "eA==", uint8(2), uint16(1))
	f.Add("", "eA==\n", uint8(1), uint16(4))
	f.Fuzz(func(t *testing.T, text, b64 string, which uint8, limit uint16) {
		var x Text
		if which%3 != 1 {
			x.Text = &text
		}
		if which%3 != 0 {
			x.B64 = &b64
		}
		got, err := x.Bytes(int(limit))
		if err != nil {
			return
		}
		switch {
		case len(got) > int(limit):
			t.Fatalf("%d bytes over the limit %d", len(got), limit)
		case x.Text != nil && x.B64 != nil:
			t.Fatal("both members accepted")
		case x.Text != nil && string(got) != text:
			t.Fatal("the text changed")
		case x.B64 != nil && base64.StdEncoding.EncodeToString(got) != b64:
			t.Fatalf("text_b64 %q is not the standard form of what it gave", b64)
		}
	})
}

// FuzzAnswerDecode: a client reading any line as an answer or an event gets a result object,
// a checked error body or a protocol error, never a panic.
func FuzzAnswerDecode(f *testing.F) {
	f.Add([]byte(`{"v":1,"id":1,"ok":true,"result":{}}`), int64(1))
	f.Add([]byte(`{"v":1,"id":0,"ok":false,"error":{"code":"busy","key":"ipc.error.busy","detail":"x"}}`), int64(3))
	f.Add([]byte(`{"v":1,"id":2,"event":{"a":1}}`), int64(2))
	f.Fuzz(func(t *testing.T, line []byte, id int64) {
		raw, e, err := decodeAnswer(line, id)
		if err == nil && (raw == nil) == (e == nil) {
			t.Fatalf("answer %q: result %q and error %v", line, raw, e)
		}
		if err == nil && raw != nil && !isObject(raw) {
			t.Fatalf("result %q is not an object", raw)
		}
		_, _ = decodeEvent(line, id)
	})
}

// flakyAcceptor fails its first accept with EMFILE, then gives one connection, then blocks until
// it is closed.
type flakyAcceptor struct {
	calls  int
	conn   *net.UnixConn
	closed chan struct{}
	once   sync.Once
}

func (a *flakyAcceptor) AcceptUnix() (*net.UnixConn, error) {
	a.calls++
	switch a.calls {
	case 1:
		return nil, syscall.EMFILE
	case 2:
		return a.conn, nil
	}
	<-a.closed
	return nil, net.ErrClosed
}

func (a *flakyAcceptor) Close() error {
	a.once.Do(func() { close(a.closed) })
	return nil
}

// A failed accept (no descriptor left) pauses on the clock and goes on: the socket keeps
// serving (it would otherwise be dead until the component restarts).
func TestAcceptFailureDoesNotEndTheServer(t *testing.T) {
	b := newBed(t, []string{"netd"}, emptyVerb("status.get", anyComponent()))
	srvSide, cliSide := unixPair(t)
	a := &flakyAcceptor{conn: srvSide, closed: make(chan struct{})}
	ended := make(chan error, 1)
	go func() { ended <- b.srv.Serve(a) }()
	if !b.sawNotice("ipc_accept_failed") {
		t.Fatal("no notice of the failed accept")
	}
	settle(t, b, 1) // the pause
	b.clk.Advance(acceptPauseMin)
	if _, err := cliSide.Write([]byte(statusGet)); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(cliSide).ReadString('\n')
	if err != nil || line != `{"v":1,"id":1,"ok":true,"result":{}}`+"\n" {
		t.Fatalf("after a failed accept: %q, %v", line, err)
	}
	_ = b.srv.Close()
	if err := <-ended; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Serve ended with %v", err)
	}
}

// unixPair is a connected pair of Unix stream sockets.
func unixPair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out [2]*net.UnixConn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "pair")
		c, err := net.FileConn(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[i] = c.(*net.UnixConn)
		t.Cleanup(func() { _ = c.Close() })
	}
	return out[0], out[1]
}

// The figures of F-04c 3.10.1 and 3.12 and of brief 3.11.3, written out here so that a changed
// constant fails a test (review round 1: the behaviour tests above use the same figures written
// out; this table holds the ones a behaviour test cannot pin exactly).
func TestContractFigures(t *testing.T) {
	for name, c := range map[string]struct{ got, want int64 }{
		"frame 64 KiB":                  {DefaultMaxFrame, 64 << 10},
		"config.import 1,536 KiB":       {MaxFrameLimit, 1536 << 10},
		"envelope reserve 1 KiB":        {EnvelopeReserve, 1 << 10},
		"payload 63 KiB":                {MaxPayload, 63 << 10},
		"32 connections per socket":     {MaxConns, 32},
		"8 connections per uid":         {MaxConnsPerUID, 8},
		"4 streams per uid":             {MaxStreamsPerUID, 4},
		"idle 30 s":                     {int64(IdleTimeout), int64(30 * time.Second)},
		"slow reader 5 s":               {int64(StreamWriteTimeout), int64(5 * time.Second)},
		"connect 1 s":                   {int64(ConnectTimeout), int64(time.Second)},
		"answer 2 s":                    {int64(DefaultAnswerTimeout), int64(2 * time.Second)},
		"answer_timeout_s at most 3600": {int64(MaxAnswerTimeout), int64(3600 * time.Second)},
		"detail 1 KiB":                  {MaxDetailBytes, 1 << 10},
		"id up to 2^53 - 1":             {MaxID, 9007199254740991},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", name, c.got, c.want)
		}
	}
}
