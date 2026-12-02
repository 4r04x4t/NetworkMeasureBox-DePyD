package wire

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// The reading rules of spec/api/collector.json, held by id and by the first 16 hex digits of
// the SHA-256 of each text (V-03 d). A rule added, removed, moved or reworded fails here: the
// rules are the contract of two code bases, so a change is made on purpose, in the spec and in
// this list, and the code and the vectors are looked at in the same change.
var ruleDigests = [][2]string{
	{"scan.body", "9986ead8d0eea7a8"},
	{"scan.grammar", "5a785446415ac416"},
	{"scan.string", "35e19ba6a1f7f09b"},
	{"scan.name", "be61d14b851599d3"},
	{"scan.duplicate", "206e94175561182e"},
	{"scan.unknown", "7281351b74f56281"},
	{"scan.depth", "539369b833134153"},
	{"scan.order", "499baa7760ae1740"},
	{"number.text", "77eea423e4cc3b93"},
	{"number.int", "8e09fe7d56d73ce1"},
	{"number.real", "66330ebec40f7cd5"},
	{"value.null", "cbe5167c08deee63"},
	{"value.fail", "e07fdd625dcc33b7"},
	{"value.text", "5d87294f5564a92a"},
	{"value.number_for_text", "0a63da7a3013428a"},
	{"value.code", "5efeaa267d04f170"},
	{"value.ip", "d25aaf9f825840dc"},
	{"value.ip_form", "b4d89ff79b675b79"},
	{"value.flag", "4127f9494461d0d1"},
	{"value.protocol", "3e6e6af6b79e4172"},
	{"clock.required", "1642b5893e3c44fa"},
	{"value.bool", "16075bdd92ce1f96"},
	{"shape.list", "114eab66986abe80"},
	{"row.element", "b3f8498065b8e5c0"},
	{"row.speed", "d3063dd9108c64cd"},
	{"row.event", "03ff8ccb657461f8"},
	{"row.ping", "39c0878250dd48e6"},
	{"row.correction", "86bd6b10c669fbcf"},
	{"correction.null", "9578f57f837350fa"},
	{"correction.skip", "c64dd864291e2995"},
	{"correction.text", "4005cf015e7ebaf8"},
	{"correction.range", "16ec6f0e4677f3d9"},
	{"correction.other", "6b6d50a4e1f8b857"},
	{"row.result", "f10bdf0536962b20"},
	{"row.diagnostics", "e97c3bbe89982063"},
	{"uid.strict", "14d5ed7492278168"},
	{"answer.bytes", "abf3f778a2048187"},
	{"bound.memory", "f0ab58674d10615b"},
	{"bound.time", "530c01ed393d17f1"},
	{"pass.two", "4de3410fcc8e78a4"},
}

func TestRulesAreTheOnesHeld(t *testing.T) {
	s := loadSpec(t)
	if len(s.Rules) != len(ruleDigests) {
		t.Fatalf("the spec has %d rules, this list %d", len(s.Rules), len(ruleDigests))
	}
	for k, r := range s.Rules {
		sum := sha256.Sum256([]byte(r.Text))
		if got := hex.EncodeToString(sum[:8]); r.ID != ruleDigests[k][0] || got != ruleDigests[k][1] {
			t.Errorf("rule %d: the spec has %s with digest %s, this list %s with %s", k, r.ID, got, ruleDigests[k][0], ruleDigests[k][1])
		}
	}
}
