package migrate

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func netID(i int) string { return fmt.Sprintf("%064x", i) }

func knownState(s string) bool { return s == "a6-bot" }

func answer(ids ...int) string {
	var parts []string
	for _, i := range ids {
		parts = append(parts, fmt.Sprintf(`{"id":%q,"marked_ts":%d}`, netID(i), 1000+i))
	}
	return `{"state_id":"a6-bot","networks":[` + strings.Join(parts, ",") + `]}`
}

// TestParseTrustAnswer (O-F04-159): the answer is outside input.
func TestParseTrustAnswer(t *testing.T) {
	if a, err := ParseTrustAnswer([]byte(answer(1, 2)), knownState); err != nil || len(a.Networks) != 2 {
		t.Fatalf("a valid answer: %v %v", a, err)
	}
	bad := map[string]string{
		"five networks":   answer(1, 2, 3, 4, 5),
		"unknown state":   strings.Replace(answer(1), "a6-bot", "a5-web", 1),
		"upper-case id":   strings.Replace(answer(1), netID(1), strings.ToUpper(netID(10)), 1),
		"63-digit id":     strings.Replace(answer(1), netID(1), netID(1)[1:], 1),
		"negative time":   strings.Replace(answer(1), "1001", "-1", 1),
		"time above 2^53": strings.Replace(answer(1), "1001", "9007199254740992", 1),
		"unknown member":  strings.Replace(answer(1), `"state_id"`, `"x":1,"state_id"`, 1),
		"no networks":     `{"state_id":"a6-bot"}`,
		"trailing data":   answer(1) + "{}",
		"too large":       answer(1) + strings.Repeat(" ", maxTrustAnswer),
		"not json":        "state_id=a6-bot",
		// I-JSON (F-04.md 1.3 point 1): member names exact and once (review round 1)
		"upper-case state":   strings.Replace(answer(1), `"state_id"`, `"STATE_ID"`, 1),
		"mixed-case member":  strings.Replace(answer(1), `"marked_ts"`, `"Marked_TS"`, 1),
		"upper-case id name": strings.Replace(answer(1), `"id"`, `"ID"`, 1),
		"case variant twice": strings.Replace(answer(1), `"state_id"`, `"STATE_ID":"zz","State_Id"`, 1),
		"state twice":        strings.Replace(answer(1), `"state_id"`, `"state_id":"evil","state_id"`, 1),
		"networks twice":     strings.Replace(answer(1), `}]}`, `}],"networks":[]}`, 1),
		"id twice":           strings.Replace(answer(1), `"marked_ts"`, `"id":"x","marked_ts"`, 1),
		"nested too deep":    `{"state_id":"a6-bot","networks":[[[[[[[[[[[[[[[[[[[]]]]]]]]]]]]]]]]]]]}`,
	}
	for name, in := range bad {
		if _, err := ParseTrustAnswer([]byte(in), knownState); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestTrustFold (O-F04-159, brief 3.10): ids not present are added with label "" and the
// file's time, a second fold adds nothing, an overflow folds nothing and says so.
func TestTrustFold(t *testing.T) {
	current := []TrustEntry{{ID: netID(1), Label: "home", MarkedTS: 5}}
	a, err := ParseTrustAnswer([]byte(answer(1, 2, 3)), knownState)
	if err != nil {
		t.Fatal(err)
	}
	r := FoldTrust(current, a)
	if r.Full || !slices.Equal(r.Added, []string{netID(2), netID(3)}) || len(r.Networks) != 3 ||
		r.Networks[0] != current[0] || r.Networks[1] != (TrustEntry{ID: netID(2), MarkedTS: 1002}) {
		t.Fatalf("fold: %+v", r)
	}
	if again := FoldTrust(r.Networks, a); len(again.Added) != 0 || len(again.Networks) != 3 {
		t.Errorf("a second fold must add nothing: %+v", again)
	}
}

// TestTrustFoldFull: a fold that would exceed 32 entries folds nothing (trust_fold_full).
func TestTrustFoldFull(t *testing.T) {
	a, err := ParseTrustAnswer([]byte(answer(1, 2, 3)), knownState)
	if err != nil {
		t.Fatal(err)
	}
	var full []TrustEntry
	for i := 100; i < 100+MaxTrustEntries-2; i++ { // 30 + 3 added = 33
		full = append(full, TrustEntry{ID: netID(i)})
	}
	over := FoldTrust(full, a)
	if !over.Full || len(over.Added) != 0 || len(over.Networks) != len(full) {
		t.Errorf("33 entries: nothing folded, Full: %+v", over)
	}
	if fits := FoldTrust(full[1:], a); fits.Full || len(fits.Networks) != MaxTrustEntries {
		t.Errorf("29 + 3 = 32 entries fold: %+v", fits)
	}
	if n := FullNotice(over.Count); n.Code != CodeTrustFoldFull || n.Params["count"] != "33" {
		t.Errorf("notice %+v", n)
	}
}

func TestEncodeTrust(t *testing.T) {
	s, err := EncodeTrust([]TrustEntry{{ID: netID(1), Label: "a<b", MarkedTS: 7}})
	want := `[{"id":"` + netID(1) + `","label":"a<b","marked_ts":7}]`
	if err != nil || s != want {
		t.Errorf("EncodeTrust = %s, want %s", s, want)
	}
	if s, _ := EncodeTrust(nil); s != "[]" {
		t.Errorf("empty: %s", s)
	}
}

// FuzzTrustAnswer: netd's answer is outside input; any bytes are refused or give an answer
// within every limit, and a fold of it never exceeds 32 entries.
func FuzzTrustAnswer(f *testing.F) {
	f.Add([]byte(answer(1, 2)))
	f.Add([]byte(answer(1, 2, 3, 4, 5)))
	f.Add([]byte(`{"state_id":"a6-bot","networks":[]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := ParseTrustAnswer(data, knownState)
		if err != nil {
			return
		}
		if len(a.Networks) > MaxMigratedEntries || a.StateID != "a6-bot" {
			t.Fatalf("limits broken: %+v", a)
		}
		for _, n := range a.Networks {
			if !IsNetworkID(n.ID) {
				t.Fatalf("id %q", n.ID)
			}
		}
		if r := FoldTrust(nil, a); len(r.Networks) > MaxTrustEntries {
			t.Fatalf("fold above the limit")
		}
	})
}
