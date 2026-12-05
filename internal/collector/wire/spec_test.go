package wire

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The tables, limits, code lists and error texts of this package against spec/api/collector.json
// (REQ-RM-1065, REQ-RM-0141; brief S-13 9.1: "checked against spec/api/collector.json"). A member
// added, renamed, retyped or re-bounded on one side only fails here.

const specPath = "../../../spec/api/collector.json"

// The spec file as the tests read it: every member the meta-schema allows, so that a member it
// does not allow fails the strict reading (parseSpec).
type specMember struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Min      *int64 `json:"min"`
	Max      *int64 `json:"max"`
	MaxBytes int    `json:"max_bytes"`
	Codes    string `json:"codes"`
	Of       string `json:"of"`
	Rows     string `json:"rows"`
	NullOK   bool   `json:"null_ok"`
	OnFail   string `json:"on_fail"`
	Note     string `json:"note"`
}

type specLimit struct {
	Name  string `json:"name"`
	Unit  string `json:"unit"`
	Value int64  `json:"value"`
	Desc  string `json:"desc"`
}

type specCodes struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
	Source string   `json:"source"`
}

type specObject struct {
	Name    string       `json:"name"`
	Desc    string       `json:"desc"`
	Members []specMember `json:"members"`
}

type specRequest struct {
	Path    string `json:"path"`
	Method  string `json:"method"`
	Body    string `json:"body"`
	MaxBody string `json:"max_body"`
}

type specError struct {
	Code   string `json:"code"`
	Status int    `json:"status"`
	Text   string `json:"text"`
	By     string `json:"by"`
	Python bool   `json:"python"`
	When   string `json:"when"`
}

type specAnswer struct {
	Name   string `json:"name"`
	Status int    `json:"status"`
	Body   string `json:"body"`
	Desc   string `json:"desc"`
}

type specCommand struct {
	Kind string `json:"kind"`
	Args string `json:"args"`
}

type specRule struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type specFile struct {
	Schema   string        `json:"$schema"`
	Format   int           `json:"format"`
	Compat   string        `json:"compat"`
	Desc     string        `json:"desc"`
	Contract []string      `json:"contract"`
	Limits   []specLimit   `json:"limits"`
	Codes    []specCodes   `json:"codes"`
	Objects  []specObject  `json:"objects"`
	Requests []specRequest `json:"requests"`
	Errors   []specError   `json:"errors"`
	Answers  []specAnswer  `json:"answers"`
	Commands []specCommand `json:"commands"`
	Rules    []specRule    `json:"rules"`
}

// parseSpec reads the spec text strictly: a member the structs above do not have is an error.
func parseSpec(raw []byte) (specFile, error) {
	var s specFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	err := dec.Decode(&s)
	return s, err
}

func readSpec(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func loadSpec(t *testing.T) specFile {
	t.Helper()
	s, err := parseSpec(readSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	if s.Compat != "nmb-collector-protocol-1" {
		t.Fatalf("compat %q", s.Compat)
	}
	return s
}

func (s specFile) limit(t *testing.T, name string) int64 {
	t.Helper()
	for _, l := range s.Limits {
		if l.Name == name {
			return l.Value
		}
	}
	t.Fatalf("the spec has no limit %q", name)
	return 0
}

func (s specFile) codes(t *testing.T, name string) []string {
	t.Helper()
	for _, c := range s.Codes {
		if c.Name == name {
			return c.Values
		}
	}
	t.Fatalf("the spec has no code list %q", name)
	return nil
}

var specTypeNames = map[ftype]string{
	tInt: "int", tReal: "real", tText: "text", tCode: "code", tIP: "ip", tBool: "bool", tRaw: "raw",
	tUID: "box_uid", tFlag: "flag", tISP: "object", tDiag: "object", tList: "list",
}

var specObjects = map[string][]field{
	"ingest": ingestFields, "isp": ispFields, "speed_row": speedFields, "ping_hour": pingFields,
	"correction": correctionFields, "event": eventFields, "diagnostics": diagFields, "poll": pollFields,
	"result": resultFields,
}

// rowObjectNames is the spec's object of each kind of row, and the limit of its list.
var rowObjectNames = [NumKinds][2]string{
	KindSpeed: {"speed_row", "speedtests"}, KindPing: {"ping_hour", "ping_hours"},
	KindCorrection: {"correction", "corrections"}, KindEvent: {"event", "events"}, KindResult: {"result", "results"},
}

func TestTablesMatchSpec(t *testing.T) {
	s := loadSpec(t)
	if len(s.Objects) != len(specObjects) {
		t.Errorf("the spec has %d objects, the code %d", len(s.Objects), len(specObjects))
	}
	for _, obj := range s.Objects {
		tab, ok := specObjects[obj.Name]
		if !ok {
			t.Errorf("object %s is not in the code", obj.Name)
			continue
		}
		if len(tab) != len(obj.Members) {
			t.Errorf("object %s: %d members in the spec, %d in the code", obj.Name, len(obj.Members), len(tab))
			continue
		}
		for k, m := range obj.Members {
			checkMember(t, s, obj.Name, &tab[k], m)
		}
	}
}

func checkMember(t *testing.T, s specFile, obj string, f *field, m specMember) {
	t.Helper()
	where := obj + "." + m.Name
	if f.name != m.Name {
		t.Errorf("%s: the code has %q at this place", where, f.name)
		return
	}
	if specTypeNames[f.typ] != m.Type {
		t.Errorf("%s: type %s in the spec, %s in the code", where, m.Type, specTypeNames[f.typ])
	}
	switch f.typ {
	case tInt, tReal, tText:
		checkBounds(t, where, f, m)
	case tCode:
		if !reflect.DeepEqual(s.codes(t, m.Codes), f.codes) {
			t.Errorf("%s: code list %s differs: code %v", where, m.Codes, f.codes)
		}
	case tList:
		checkList(t, where, f, m)
	case tISP, tDiag:
		if _, ok := specObjects[m.Of]; !ok {
			t.Errorf("%s: of %q names no object", where, m.Of)
		}
	case tRaw:
		if where == "diagnostics.markdown" && m.MaxBytes != MaxMarkdown {
			t.Errorf("%s: %d bytes in the spec, %d in the code", where, m.MaxBytes, MaxMarkdown)
		}
	}
}

// checkBounds: the range of a number and the byte limit of a text.
func checkBounds(t *testing.T, where string, f *field, m specMember) {
	t.Helper()
	lo, hi := int64(-1), int64(-1)
	if m.Min != nil {
		lo = *m.Min
	}
	if m.Max != nil {
		hi = *m.Max
	}
	switch f.typ {
	case tInt:
		if lo != f.min || hi != f.max {
			t.Errorf("%s: range in the code %d..%d, in the spec %d..%d", where, f.min, f.max, lo, hi)
		}
	case tReal:
		if float64(hi) != f.fmax || m.Min != nil {
			t.Errorf("%s: largest value in the code %v, in the spec %d", where, f.fmax, hi)
		}
	case tText:
		if m.MaxBytes != f.limit {
			t.Errorf("%s: %d bytes in the spec, %d in the code", where, m.MaxBytes, f.limit)
		}
	}
}

func checkList(t *testing.T, where string, f *field, m specMember) {
	t.Helper()
	names := rowObjectNames[f.sub]
	if m.Of != names[0] || m.Rows != names[1] || m.NullOK != f.nullOK {
		t.Errorf("%s: of %q rows %q null_ok %v in the spec; the code has %v, null_ok %v", where, m.Of, m.Rows, m.NullOK, names, f.nullOK)
	}
}

func TestLimitsMatchSpec(t *testing.T) {
	s := loadSpec(t)
	want := map[string]int64{
		"max_body_ingest": MaxIngestBody, "max_body_poll": MaxPollBody, "speedtests": MaxSpeedtests,
		"ping_hours": MaxPingHours, "corrections": MaxCorrections, "events": MaxEvents, "results": MaxResults,
		"commands_per_poll": MaxCommands, "server_id_max": MaxServerID, "number_text": maxNumberBytes,
		"member_name": maxNameBytes, "unknown_members": maxUnknown, "depth_known": knownDepth,
		"depth_skipped": skipDepth, "code_text": maxCodeBytes, "ip_text": maxIPBytes,
		"box_uid_min": minUIDBytes, "box_uid_max": maxUIDBytes, "future_ms": FutureMs,
	}
	if len(s.Limits) != len(want) {
		t.Errorf("the spec has %d limits, the code %d", len(s.Limits), len(want))
	}
	for name, v := range want {
		if got := s.limit(t, name); got != v {
			t.Errorf("limit %s: spec %d, code %d", name, got, v)
		}
	}
	il, pl := IngestLimits(), PollLimits()
	if il.Body != MaxIngestBody || pl.Body != MaxPollBody || pl.Rows[KindResult] != MaxResults || il.Rows[KindResult] != 0 {
		t.Errorf("default limits: %+v %+v", il, pl)
	}
	if il.Rows != [NumKinds]int{MaxSpeedtests, MaxPingHours, MaxCorrections, MaxEvents, 0} {
		t.Errorf("ingest list limits: %v", il.Rows)
	}
	for _, r := range s.Requests {
		if r.Method != "POST" || specObjects[r.Body] == nil || s.limit(t, r.MaxBody) == 0 {
			t.Errorf("request %+v", r)
		}
	}
}

func TestCodeListsMatchSpec(t *testing.T) {
	s := loadSpec(t)
	if !reflect.DeepEqual(s.codes(t, "command_engine"), commandEngines) {
		t.Errorf("command engines: code %v", commandEngines)
	}
	var kinds []string
	for _, c := range s.Commands {
		kinds = append(kinds, c.Kind)
	}
	if !reflect.DeepEqual(kinds, []string{CmdSpeedtest, CmdDiagnostics, CmdUpload}) {
		t.Errorf("command kinds in the spec: %v", kinds)
	}
	used := map[string]bool{"command_engine": true}
	for _, obj := range s.Objects {
		for _, m := range obj.Members {
			if m.Codes != "" {
				used[m.Codes] = true
			}
		}
	}
	for _, c := range s.Codes {
		if !used[c.Name] {
			t.Errorf("code list %s is used by no member", c.Name)
		}
	}
}

// TestRefusalsMatchSpec: the fixed error texts (brief S-13 5.1) are the spec's list, in its
// order, with its codes and statuses; the decoder's refusals are the ones marked "decoder".
func TestRefusalsMatchSpec(t *testing.T) {
	s := loadSpec(t)
	if len(s.Errors) != int(numRefusals)-1 {
		t.Fatalf("the spec has %d errors, the code %d", len(s.Errors), numRefusals-1)
	}
	for k, e := range s.Errors {
		r := Refusal(k + 1)
		if r.Code() != e.Code || r.Status() != e.Status || r.Text() != e.Text {
			t.Errorf("refusal %d: code has %s %d %q, spec %s %d %q", k+1, r.Code(), r.Status(), r.Text(), e.Code, e.Status, e.Text)
		}
		if byDecoder := r <= RefBoxUID || r == RefNotShared || r == RefBadLine; byDecoder != (e.By == "decoder") {
			t.Errorf("refusal %s: by %q in the spec", e.Code, e.By)
		}
	}
}

// V-09: there is no answer for "not refused". RefNone and every value outside the list read as
// the internal error, so a caller's mistake can never be sent as a success, as an empty error
// text or as a fault of the box.
func TestNoAnswerForNotRefused(t *testing.T) {
	want := `{"ok": false, "error": "internal error"}`
	for _, r := range []Refusal{RefNone, numRefusals, numRefusals + 1, 200, 255} {
		if r.Status() != 500 || r.Text() != "internal error" || r.Code() != "internal_error" {
			t.Errorf("refusal %d reads as %d %q %q", r, r.Status(), r.Text(), r.Code())
		}
		if got := string(AppendRefusal([]byte("x"), r)); got != "x"+want {
			t.Errorf("AppendRefusal(%d) = %s", r, got)
		}
	}
	if RefInternal.Status() != 500 || string(AppendRefusal(nil, RefInternal)) != want {
		t.Error("the internal error itself reads wrong")
	}
	for r := RefNone + 1; r < RefInternal; r++ {
		if r.Status() < 400 || r.Status() == 500 || r.Text() == "" || r.Text() == "internal error" {
			t.Errorf("refusal %s: status %d text %q", r.Code(), r.Status(), r.Text())
		}
	}
}

// TestRefusalTextsNeedNoEscape: AppendRefusal writes a text as it stands, so no text may hold a
// byte JSON would escape, and no two refusals may share a code.
func TestRefusalTextsNeedNoEscape(t *testing.T) {
	codes := map[string]bool{}
	for r := RefNone + 1; r < numRefusals; r++ {
		if codes[r.Code()] {
			t.Errorf("code %s twice", r.Code())
		}
		codes[r.Code()] = true
		for _, c := range []byte(r.Text()) {
			if c < 0x20 || c > 0x7e || c == '"' || c == '\\' {
				t.Errorf("refusal %s: text %q holds a byte that needs an escape", r.Code(), r.Text())
			}
		}
		var back struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		body := AppendRefusal(nil, r)
		if err := json.Unmarshal(body, &back); err != nil || back.OK || back.Error != r.Text() {
			t.Errorf("refusal %s: body %s reads back as %+v (%v)", r.Code(), body, back, err)
		}
	}
}

// TestAnswerExamplesOfSpec: the example bodies of the spec's "answers" are what the writers give.
func TestAnswerExamplesOfSpec(t *testing.T) {
	s := loadSpec(t)
	cmds, err := AppendCommands(nil, []Command{{ID: 3, Kind: CmdSpeedtest, Engine: "rtr", ServerID: 5}, {ID: 4, Kind: CmdUpload}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{
		"added":    string(AppendAdded(nil, Added{Speedtests: 2, PingHours: 1})),
		"commands": string(cmds),
		"refusal":  string(AppendRefusal(nil, RefBoxUID)),
	}
	if len(s.Answers) != len(got) {
		t.Errorf("the spec has %d answers", len(s.Answers))
	}
	for _, a := range s.Answers {
		if got[a.Name] != a.Body {
			t.Errorf("answer %s:\n got %s\nspec %s", a.Name, got[a.Name], a.Body)
		}
		if !json.Valid([]byte(a.Body)) || strings.Contains(a.Body, "\n") {
			t.Errorf("answer %s is not one line of JSON", a.Name)
		}
	}
}

// TestIndexConstants: the index constants name the members they say (a constant out of step
// with its table would store a value in the wrong column).
func TestIndexConstants(t *testing.T) {
	check := func(tab []field, idx int, name string) {
		t.Helper()
		if idx >= len(tab) || tab[idx].name != name {
			t.Errorf("index %d is not %s", idx, name)
		}
	}
	for idx, name := range map[int]string{
		SpID: "id", SpTS: "ts", SpEngine: "engine", SpServerID: "server_id", SpDownBps: "down_bps", SpLossPct: "loss_pct",
		SpUpLoadedLatMs: "up_loaded_lat_ms", SpClientIPv6: "client_ipv6", SpError: "error", SpBoundIface: "bound_iface",
		SpCycleTS: "cycle_ts", SpNmbVersion: "nmb_version", SpBoxMode: "box_mode", SpServerIP: "server_ip", SpSetupSource: "setup_source",
	} {
		check(speedFields, idx, name)
		if SpeedFieldName(idx) != name {
			t.Errorf("SpeedFieldName(%d) = %q", idx, SpeedFieldName(idx))
		}
	}
	check(pingFields, PhHour, "hour")
	check(pingFields, PhTarget, "target")
	check(pingFields, PhLost, "lost")
	check(pingFields, PhJitterUs, "jitter_us")
	check(eventFields, EvID, "id")
	check(eventFields, EvTS, "ts")
	check(eventFields, EvDetail, "detail")
	check(ispFields, IspName, "name")
	check(ispFields, IspConnectionType, "connection_type")
	check(ingestFields, inProtocol, "protocol")
	check(ingestFields, inSentAt, "sent_at")
	check(correctionFields, coValue, "value")
	check(resultFields, reMessage, "message")
	check(diagFields, diMarkdown, "markdown")
	if SpeedFieldName(-1) != "" || SpeedFieldName(NumSpeedFields) != "" {
		t.Error("SpeedFieldName outside the row")
	}
}

// TestTableLengths: every table is as long as its constant says.
func TestTableLengths(t *testing.T) {
	for name, pair := range map[string][2]int{
		"speed": {len(speedFields), NumSpeedFields}, "largest": {NumSpeedFields, MaxFields}, "ping": {len(pingFields), NumPingFields},
		"event": {len(eventFields), NumEventFields}, "isp": {len(ispFields), NumISPFields}, "ingest": {len(ingestFields), numHeadFields},
		"correction": {len(correctionFields), numCorrectionFields}, "result": {len(resultFields), numResultFields},
		"diagnostics": {len(diagFields), numDiagFields},
	} {
		if pair[0] != pair[1] {
			t.Errorf("table %s has %d members, its constant says %d", name, pair[0], pair[1])
		}
	}
}
