package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. The limits at their exact values, decoders side by side, the answers.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
)

// vList is a body whose list name holds n copies of el.
func vList(name, el string, n int) []byte {
	var sb strings.Builder
	sb.WriteString(`{"box_uid": "` + vUID + `", "` + name + `": [`)
	for k := 0; k < n; k++ {
		if k > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(el)
	}
	sb.WriteString("]}")
	return []byte(sb.String())
}

func TestVerifyListLimitsExactly(t *testing.T) {
	for _, c := range []struct {
		name string
		max  int
	}{{"speedtests", 2000}, {"ping_hours", 5000}, {"corrections", 20000}, {"events", 2000}} {
		for _, el := range []string{`{}`, `0`, `[]`, `null`} {
			listAround(t, c.name, el, c.max)
		}
	}
	for _, n := range []int{99, 100, 101} {
		_, r := ParsePoll(vList("results", `{"id": 1}`, n), Options{Limits: PollLimits(), NowMs: vNow})
		if want := map[bool]Refusal{false: RefNone, true: RefTooManyResults}[n > 100]; r != want {
			t.Errorf("results with %d: %s", n, r.Code())
		}
	}
}

// listAround reads a list with one element less than its limit, exactly its limit, and one more.
func listAround(t *testing.T, name, el string, limit int) {
	t.Helper()
	for _, n := range []int{limit - 1, limit, limit + 1} {
		_, r := ParseIngest(vList(name, el, n), vOpt())
		if want := map[bool]Refusal{false: RefNone, true: RefTooManyRows}[n > limit]; r != want {
			t.Errorf("%s with %d elements %s: %s, want %s", name, n, el, r.Code(), want.Code())
		}
	}
}

func TestVerifyBodyLimitsExactly(t *testing.T) {
	pad := func(n int) []byte {
		b := []byte(vBody(""))
		return append(b, bytes.Repeat([]byte{' '}, n-len(b))...)
	}
	for _, c := range []struct {
		n    int
		want Refusal
	}{{MaxIngestBody - 1, RefNone}, {MaxIngestBody, RefNone}, {MaxIngestBody + 1, RefBodyTooLarge}} {
		if _, r := ParseIngest(pad(c.n), vOpt()); r != c.want {
			t.Errorf("ingest body of %d: %s", c.n, r.Code())
		}
	}
	for _, c := range []struct {
		n    int
		want Refusal
	}{{MaxPollBody - 1, RefNone}, {MaxPollBody, RefNone}, {MaxPollBody + 1, RefBodyTooLarge}} {
		if _, r := ParsePoll(pad(c.n), Options{Limits: PollLimits(), NowMs: vNow}); r != c.want {
			t.Errorf("poll body of %d: %s", c.n, r.Code())
		}
	}
	// Options without limits refuse everything, also the empty object
	if _, r := ParseIngest([]byte(`{}`), Options{NowMs: vNow}); r != RefBodyTooLarge {
		t.Errorf("zero options: %s", r.Code())
	}
	// negative limits never accept
	if _, r := ParseIngest([]byte(vBody(`"speedtests": []`)), Options{Limits: Limits{Body: 100, Rows: [NumKinds]int{-1, -1, -1, -1, -1}}, NowMs: vNow}); r != RefNone {
		t.Errorf("an empty list under a negative limit: %s", r.Code())
	}
}

// ---- concurrency ------------------------------------------------------------------------

// vDigest is the refusal of a body, or everything read from it as one text.
func vDigest(in *Ingest, body []byte, opt Options) string {
	r := in.Parse(body, opt)
	if r != RefNone {
		return r.Code()
	}
	j, _ := json.Marshal(ingestOutput(in))
	return string(j)
}

// vReadMany reads 1500 of the bodies in a random order with one decoder; "" when every one read
// as wanted.
func vReadMany(seed int, bodies [][]byte, opts []Options, want []string) string {
	in, rnd := new(Ingest), newRand(seed)
	for n := 0; n < 1500; n++ {
		k := rnd.Intn(len(bodies))
		if s := vDigest(in, bodies[k], opts[k]); s != want[k] {
			return fmt.Sprintf("decoder %d, body %d: %s want %s", seed, k, s, want[k])
		}
	}
	return ""
}

// Eight decoders side by side read the vector bodies in random order: each reads what one
// decoder alone reads (no state is shared between decoders).
func TestVerifyConcurrentDecoders(t *testing.T) {
	var bodies [][]byte
	var opts []Options
	var want []string
	for _, f := range loadVectors(t) {
		for _, v := range f.Vectors {
			if f.Op != "ingest_decode" {
				break
			}
			b, o := vectorBody(t, v.Input), vectorOptions(v.Input, IngestLimits())
			bodies, opts, want = append(bodies, b), append(opts, o), append(want, vDigest(new(Ingest), b, o))
		}
	}
	var wg sync.WaitGroup
	errs := make(chan string, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			if e := vReadMany(seed, bodies, opts, want); e != "" {
				errs <- e
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

func TestVerifyRefusalsAreJSONAndFixed(t *testing.T) {
	for r := RefNone; r < numRefusals+3; r++ {
		b := AppendRefusal(nil, r)
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil || m["ok"] != false {
			t.Errorf("refusal %d: %s (%v)", r, b, err)
		}
		if r.Status() < 400 || r.Status() > 599 || r.Text() == "" || m["error"] != r.Text() {
			t.Errorf("refusal %d: status %d text %q, answer %s", r, r.Status(), r.Text(), b)
		}
	}
}

func TestVerifyAddedIsJSON(t *testing.T) {
	for _, a := range []Added{{}, {1, 2, 3, 4, 5}, {math.MaxInt64, math.MinInt64, -1, 0, 1}} {
		var m struct {
			OK    bool             `json:"ok"`
			Added map[string]int64 `json:"added"`
		}
		b := AppendAdded(nil, a)
		if err := json.Unmarshal(b, &m); err != nil || !m.OK || m.Added["speedtests"] != a.Speedtests || m.Added["corrected"] != a.Corrected {
			t.Errorf("added %v: %s (%v)", a, b, err)
		}
	}
}

// A command can never smuggle text into the answer.
func TestVerifyCommandsCannotSmuggle(t *testing.T) {
	bad := []Command{
		{ID: 1, Kind: `upload", "x": "`}, {ID: 1, Kind: "speedtest", Engine: `rtr", "x": "`}, {ID: 0, Kind: "upload"},
		{ID: 1, Kind: "upload", Engine: "rtr"}, {ID: 1, Kind: "diagnostics", ServerID: 1}, {ID: 1, Kind: "speedtest", Engine: "rtr", ServerID: -1},
		{ID: 1, Kind: "speedtest", Engine: "rtr", ServerID: MaxServerID + 1}, {ID: 1, Kind: "speedtest"}, {ID: 1, Kind: ""},
		{ID: maxID + 1, Kind: "upload"}, {ID: 1, Kind: "speedtest", Engine: "librespeed"}, {ID: 1, Kind: "Speedtest", Engine: "rtr"},
	}
	for _, c := range bad {
		out, err := AppendCommands([]byte("p"), []Command{{ID: 5, Kind: "upload"}, c})
		if err == nil || string(out) != "p" {
			t.Errorf("command %+v was written: %s", c, out)
		}
	}
	six := make([]Command, 6)
	for k := range six {
		six[k] = Command{ID: int64(k + 1), Kind: "upload"}
	}
	if _, err := AppendCommands(nil, six); err == nil {
		t.Error("six commands were written")
	}
	if out, err := AppendCommands(nil, six[:5]); err != nil || !json.Valid(out) {
		t.Errorf("five commands: %s %v", out, err)
	}
}
