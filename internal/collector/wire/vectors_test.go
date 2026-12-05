package wire

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// The vectors of spec/vectors/collector, run as they stand (T-COL-01, -02, -07, -08 at decode
// level, S13-R1, S13-R4). The output form is described in ingest-types.json.

const vectorDir = "../../../spec/vectors/collector"

type vectorFile struct {
	Op      string       `json:"op"`
	Vectors []vectorCase `json:"vectors"`
}

type vectorCase struct {
	ID     string         `json:"id"`
	Input  map[string]any `json:"input"`
	Expect struct {
		Output map[string]any `json:"output"`
		Error  *struct {
			Code string `json:"code"`
		} `json:"error"`
	} `json:"expect"`
}

func loadVectors(t testing.TB) []vectorFile {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(vectorDir, "*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no vector files in %s (%v)", vectorDir, err)
	}
	var out []vectorFile
	for _, name := range names {
		raw, err := os.ReadFile(name) // #nosec G304 -- a vector file of this repository, listed from the fixed folder vectorDir
		if err != nil {
			t.Fatal(err)
		}
		var f vectorFile
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out = append(out, f)
	}
	return out
}

// vectorBody is the request body of a vector: text, or bytes as hex.
func vectorBody(t testing.TB, in map[string]any) []byte {
	t.Helper()
	if h, ok := in["body_hex"].(string); ok {
		b, err := hex.DecodeString(h)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	return []byte(in["body"].(string))
}

func vectorOptions(in map[string]any, base Limits) Options {
	opt := Options{Limits: base, NowMs: int64(in["now_ms"].(float64))}
	lim, _ := in["limits"].(map[string]any)
	for name, v := range lim {
		n := int(v.(float64))
		switch name {
		case "body":
			opt.Limits.Body = n
		case "speedtests":
			opt.Limits.Rows[KindSpeed] = n
		case "ping_hours":
			opt.Limits.Rows[KindPing] = n
		case "corrections":
			opt.Limits.Rows[KindCorrection] = n
		case "events":
			opt.Limits.Rows[KindEvent] = n
		case "results":
			opt.Limits.Rows[KindResult] = n
		}
	}
	return opt
}

func TestVectors(t *testing.T) {
	seen := map[string]int{}
	for _, f := range loadVectors(t) {
		for _, v := range f.Vectors {
			seen[f.Op]++
			t.Run(v.ID, func(t *testing.T) { runVector(t, f.Op, v) })
		}
	}
	for _, op := range []string{"ingest_decode", "poll_decode", "answer_write", "logs_decode"} {
		if seen[op] == 0 {
			t.Errorf("no vector of op %s was run", op)
		}
	}
	if len(seen) != 4 {
		t.Errorf("ops run: %v, want exactly the four known ones", seen)
	}
}

func runVector(t *testing.T, op string, v vectorCase) {
	var got map[string]any
	var code string
	switch op {
	case "ingest_decode":
		got, code = ingestVector(t, v.Input)
	case "poll_decode":
		got, code = pollVector(t, v.Input)
	case "answer_write":
		got, code = answerVector(t, v.Input)
	case "logs_decode":
		got, code = logsVector(t, v.Input)
	default:
		t.Fatalf("unknown op %q", op)
	}
	if v.Expect.Error != nil {
		if code != v.Expect.Error.Code {
			t.Fatalf("refusal %q, want %q (output %v)", code, v.Expect.Error.Code, got)
		}
		return
	}
	if code != "" {
		t.Fatalf("refused with %q, want output %v", code, v.Expect.Output)
	}
	if !reflect.DeepEqual(got, v.Expect.Output) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(v.Expect.Output)
		t.Fatalf("output differs\n got %s\nwant %s", g, w)
	}
}

// plain is a Value as the vectors write it: a JSON number or a string; ok is false for NULL.
func plain(v Value) (any, bool) {
	switch v.Kind {
	case Int:
		return float64(v.I), true
	case Real:
		return v.F, true
	case Text:
		return string(v.B), true
	}
	return nil, false
}

// rowMap lists the members of a row that are not NULL, by their wire names.
func rowMap(tab []field, vals []Value) map[string]any {
	m := map[string]any{}
	for k, v := range vals {
		if p, ok := plain(v); ok {
			m[tab[k].name] = p
		}
	}
	return m
}

func putIf(out map[string]any, name string, rows []any) {
	if len(rows) > 0 {
		out[name] = rows
	}
}

var kindNames = [NumKinds]string{"speedtests", "ping_hours", "corrections", "events", "results"}

// statsMaps renders the counts of the validating pass: skipped rows per list and failed values
// per member.
func statsMaps(out map[string]any, st *Stats, headTab []field) {
	skipped, failed := map[string]any{}, map[string]any{}
	for kind, name := range kindNames {
		if st.Skipped[kind] > 0 {
			skipped[name] = float64(st.Skipped[kind])
		}
		for k, f := range rowFields(kind) {
			if st.Failed[kind][k] > 0 {
				failed[name+"."+f.name] = float64(st.Failed[kind][k])
			}
		}
	}
	for k, n := range st.Head {
		if n > 0 {
			failed["head."+headTab[k].name] = float64(n)
		}
	}
	for k, n := range st.ISP {
		if n > 0 {
			failed["isp."+ispFields[k].name] = float64(n)
		}
	}
	if len(skipped) > 0 {
		out["skipped"] = skipped
	}
	if len(failed) > 0 {
		out["failed"] = failed
	}
}

var diagStateNames = map[DiagState]string{DiagOK: "ok", DiagNoTS: "no_ts", DiagNoText: "no_text", DiagFuture: "future"}

func ingestVector(t testing.TB, input map[string]any) (map[string]any, string) {
	in, r := ParseIngest(vectorBody(t, input), vectorOptions(input, IngestLimits()))
	if r != RefNone {
		return nil, r.Code()
	}
	return ingestOutput(in), ""
}

// ingestOutput is a decoded body in the vectors' output form.
func ingestOutput(in *Ingest) map[string]any {
	out := map[string]any{"box_uid": in.BoxUID}
	head := map[string]any{}
	for name, v := range map[string]Value{"box_name": in.BoxName, "case_id": in.CaseID, "app_version": in.AppVersion, "sent_at": in.SentAt} {
		if p, ok := plain(v); ok {
			head[name] = p
		}
	}
	if len(head) > 0 {
		out["head"] = head
	}
	if isp := rowMap(ispFields, in.ISP[:]); len(isp) > 0 {
		out["isp"] = isp
	}
	if in.ShareDiagnostics {
		out["share_diagnostics"] = true
	}
	if in.AllowRemoteControl {
		out["allow_remote_control"] = true
	}
	ingestRows(out, in)
	if in.Diagnostics != DiagAbsent {
		d := map[string]any{"state": diagStateNames[in.Diagnostics]}
		if in.Diagnostics == DiagOK || in.Diagnostics == DiagFuture {
			d["ts"] = float64(in.DiagnosticsTS)
		}
		if md := in.Markdown(nil); md != nil {
			d["markdown"] = string(md)
		}
		out["diagnostics"] = d
	}
	statsMaps(out, in.Stats(), ingestFields)
	return out
}

func ingestRows(out map[string]any, in *Ingest) {
	var speed, ping, events, corrs []any
	si, sr := in.Speedtests(), SpeedRow{}
	for si.Next(&sr) {
		speed = append(speed, rowMap(speedFields, sr.Vals[:]))
	}
	pi, pr := in.PingHours(), PingHour{}
	for pi.Next(&pr) {
		ping = append(ping, rowMap(pingFields, pr.Vals[:]))
	}
	ei, er := in.Events(), Event{}
	for ei.Next(&er) {
		events = append(events, rowMap(eventFields, er.Vals[:]))
	}
	ci, c := in.Corrections(), Correction{}
	for ci.Next(&c) {
		m := map[string]any{"id": float64(c.ID), "field": SpeedFieldName(c.Field), "value": nil}
		if p, ok := plain(c.CID); ok {
			m["cid"] = p
		}
		if p, ok := plain(c.Value); ok {
			m["value"] = p
		}
		corrs = append(corrs, m)
	}
	putIf(out, "speedtests", speed)
	putIf(out, "ping_hours", ping)
	putIf(out, "events", events)
	putIf(out, "corrections", corrs)
}

func pollVector(t testing.TB, input map[string]any) (map[string]any, string) {
	p, r := ParsePoll(vectorBody(t, input), vectorOptions(input, PollLimits()))
	if r != RefNone {
		return nil, r.Code()
	}
	return pollOutput(p), ""
}

func pollOutput(p *Poll) map[string]any {
	out := map[string]any{"box_uid": p.BoxUID}
	if p.AllowRemoteControl {
		out["allow_remote_control"] = true
	}
	var results []any
	ri, res := p.Results(), Result{}
	for ri.Next(&res) {
		m := map[string]any{"id": float64(res.ID)}
		if v, ok := plain(res.OK); ok {
			m["ok"] = v
		}
		if v, ok := plain(res.Message); ok {
			m["message"] = v
		}
		results = append(results, m)
	}
	putIf(out, "results", results)
	statsMaps(out, p.Stats(), pollFields)
	return out
}

func refusalByCode(code string) (Refusal, bool) {
	if code == "none" {
		return RefNone, true // "not refused": the writers must turn it into the internal error
	}
	for r := RefNone + 1; r < numRefusals; r++ {
		if r.Code() == code {
			return r, true
		}
	}
	return RefNone, false
}

func num(m map[string]any, name string) int64 {
	f, _ := m[name].(float64)
	return int64(f)
}

func text(m map[string]any, name string) string {
	s, _ := m[name].(string)
	return s
}

func answerVector(t testing.TB, input map[string]any) (map[string]any, string) {
	switch input["kind"] {
	case "added":
		a := input["added"].(map[string]any)
		body := AppendAdded(nil, Added{num(a, "speedtests"), num(a, "ping_hours"), num(a, "events"), num(a, "diagnostics"), num(a, "corrected")})
		return map[string]any{"body": string(body)}, ""
	case "refusal":
		r, ok := refusalByCode(text(input, "code"))
		if !ok {
			t.Fatalf("no refusal with the code %v", input["code"])
		}
		return map[string]any{"status": float64(r.Status()), "body": string(AppendRefusal(nil, r))}, ""
	case "commands":
		var cmds []Command
		for _, raw := range input["commands"].([]any) {
			c := raw.(map[string]any)
			cmds = append(cmds, Command{ID: num(c, "id"), Kind: text(c, "kind"), Engine: text(c, "engine"), ServerID: num(c, "server_id")})
		}
		prefix := []byte("kept")
		body, err := AppendCommands(prefix, cmds)
		if err != nil {
			if string(body) != "kept" {
				t.Fatalf("a refused command list wrote %q", body)
			}
			return nil, "command_refused"
		}
		return map[string]any{"body": string(body[len(prefix):])}, ""
	}
	t.Fatalf("unknown answer kind %v", input["kind"])
	return nil, ""
}

// TestVectorCounts keeps the vector set from shrinking unnoticed.
func TestVectorCounts(t *testing.T) {
	counts := map[string]int{}
	for _, f := range loadVectors(t) {
		counts[f.Op] += len(f.Vectors)
	}
	want := map[string]int{"ingest_decode": 250, "poll_decode": 20, "answer_write": 40}
	var ops []string
	for op := range want {
		ops = append(ops, op)
	}
	sort.Strings(ops)
	for _, op := range ops {
		if counts[op] < want[op] {
			t.Errorf("op %s: %d vectors, want at least %d", op, counts[op], want[op])
		}
	}
}

func logsVector(t *testing.T, in map[string]any) (map[string]any, string) {
	l, ref := ParseLogs(vectorBody(t, in))
	if ref != RefNone {
		return nil, ref.Code()
	}
	return map[string]any{"kind": l.Kind, "first_seq": float64(l.FirstSeq), "lines": float64(l.Lines()), "chain": l.Chain}, ""
}
