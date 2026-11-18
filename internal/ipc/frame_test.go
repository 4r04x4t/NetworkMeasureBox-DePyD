package ipc

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// T-IPC-1 (F-04c section 6): a request is answered with its id; bad JSON, a request that is not
// of the frame's form (also a member that differs from v, id, verb or args only by case) and an
// unknown verb are answered with an error body and the connection goes on; every error answer is
// the one error body with ipc.error.<code> (O-F04-293).
func TestBadFramesAnsweredAndConnectionKept(t *testing.T) {
	b := newBed(t, []string{"netd"}, echo("status.get", anyComponent()))
	r := b.raw()
	cases := []struct {
		frame string
		code  Code
		id    int64
	}{
		{`not json` + "\n", CodeInvalid, 0},
		{`{"v":1,"id":3,"verb":"status.get","args":{},"extra":1}` + "\n", CodeInvalid, 3},
		{`{"v":1,"id":4,"id":5,"verb":"status.get","args":{}}` + "\n", CodeInvalid, 0},
		{`{"v":2,"id":6,"verb":"status.get","args":{}}` + "\n", CodeInvalid, 6},
		{`{"v":1,"id":0,"verb":"status.get","args":{}}` + "\n", CodeInvalid, 0},
		{`{"v":1,"id":9007199254740992,"verb":"status.get","args":{}}` + "\n", CodeInvalid, 0},
		{`{"v":1,"id":"7","verb":"status.get","args":{}}` + "\n", CodeInvalid, 0},
		{`{"v":1,"id":1.5,"verb":"status.get","args":{}}` + "\n", CodeInvalid, 0},
		{`{"v":1,"id":8,"verb":"Status.Get","args":{}}` + "\n", CodeInvalid, 8},
		{`{"v":1,"id":9,"verb":"status.get","args":[]}` + "\n", CodeInvalid, 9},
		{`{"v":1,"id":10,"verb":"status.get"}` + "\n", CodeInvalid, 10},
		{"{\"v\":1,\"id\":11,\"verb\":\"status.get\",\"args\":{\"a\":\"\xff\"}}\n", CodeInvalid, 0},
		{`{"v":1,"id":12,"verb":"no.such","args":{}}` + "\n", CodeUnknownVerb, 12},
		// members by their exact names (review round 1): encoding/json alone reads the first as
		// status.get with id 3, and dispatches log.purge for the second
		{`{"V":1,"ID":3,"VERB":"status.get","ARGS":{}}` + "\n", CodeInvalid, 0},
		{`{"v":1,"id":14,"verb":"status.get","args":{},"VERB":"log.purge","Id":7}` + "\n", CodeInvalid, 14},
		{`{"v":1,"id":15,"vErb":"status.get","args":{}}` + "\n", CodeInvalid, 15},
	}
	for _, c := range cases {
		r.send(c.frame)
		checkError(t, r.line(), c.id, c.code)
	}
	r.send(`{"v":1,"id":13,"verb":"status.get","args":{"x":"<&>"}}` + "\n")
	if got := r.line(); got != `{"v":1,"id":13,"ok":true,"result":{"x":"<&>"}}`+"\n" {
		t.Fatalf("after the bad frames: %q", got)
	}
}

// checkError parses an answer that must be an error with the one error body.
func checkError(t *testing.T, line string, id int64, code Code) *Error {
	t.Helper()
	raw, e, err := decodeAnswer([]byte(line), id)
	if err != nil || raw != nil || e == nil {
		t.Fatalf("answer %q: %v, want error %s for id %d", line, err, code, id)
	}
	if e.Code != code || e.Key != KeyPrefix+string(code) {
		t.Fatalf("answer %q: code %s key %s, want %s", line, e.Code, e.Key, code)
	}
	var body struct {
		Error json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal([]byte(line), &body)
	if _, err := CheckErrorBody(body.Error); err != nil {
		t.Fatalf("error body of %q: %v", line, err)
	}
	return e
}

// T-C03-80 (O-F04-352, O-F04-365): a non-root peer is cut at 64 KiB before parsing (the answer
// has id 0: the frame was not read as JSON) and the connection is closed; a frame of exactly
// 64 KiB is parsed; the root peer may send up to 1,536 KiB to config.import only, and a frame over
// a verb's own limit is refused after the verb is known.
func TestReadLimitPerPeerBeforeParsing(t *testing.T) {
	b := newBed(t, []string{"config"}, emptyVerb("status.get", anyComponent()), importVerb())
	r := b.raw() // peer "web": read limit 64 KiB
	r.send(paddedRequest(5, "status.get", 64<<10))
	if got := r.line(); got != `{"v":1,"id":5,"ok":true,"result":{}}`+"\n" {
		t.Fatalf("a frame of exactly 64 KiB: %q", got)
	}
	r.send(paddedRequest(6, "status.get", 64<<10+1))
	if e := checkError(t, r.line(), 0, CodeInvalid); e.Reason() != ReasonFrameLimit {
		t.Fatalf("reason %q, want frame_limit", e.Reason())
	}
	if !r.closed() {
		t.Fatal("the connection stayed open after a frame over the read limit")
	}
	b.peers.set("priv") // the root component: config.import's 1,536 KiB
	root := b.raw()
	root.send(paddedRequest(7, "config.import", 1536<<10))
	if got := root.line(); got != `{"v":1,"id":7,"ok":true,"result":{"ok":true}}`+"\n" {
		t.Fatalf("config.import at 1,536 KiB: %q", cut(got))
	}
	root.send(paddedRequest(8, "status.get", 100<<10))
	if e := checkError(t, root.line(), 8, CodeInvalid); e.Reason() != ReasonFrameLimit {
		t.Fatalf("a frame over status.get's own limit: reason %q", e.Reason())
	}
	root.send(paddedRequest(9, "config.import", 1536<<10+1))
	checkError(t, root.line(), 0, CodeInvalid)
	if !root.closed() {
		t.Fatal("the root peer's connection stayed open after a frame over its read limit")
	}
}

func cut(s string) string {
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

func emptyVerb(name string, c Callers) Verb {
	return Verb{Spec: Spec{Name: name, Callers: c}, Handle: func(context.Context, *Request) (any, error) { return nil, nil }}
}

func paddedRequest(id int64, verb string, size int) string {
	head := `{"v":1,"id":` + strconv.FormatInt(id, 10) + `,"verb":"` + verb + `","args":{"pad":"`
	tail := `"}}` + "\n"
	return head + strings.Repeat("x", size-len(head)-len(tail)) + tail
}

func importVerb() Verb {
	return Verb{Spec: Spec{Name: "config.import", Callers: Callers{Components: []string{"priv"}}, MaxFrame: MaxFrameLimit},
		Handle: func(context.Context, *Request) (any, error) { return map[string]bool{"ok": true}, nil }}
}
