package wire

import (
	"strings"
	"testing"

	"nmb/internal/identity"
)

// S13-R4: the wire copy of the strict box id rule and internal/identity.CheckNative accept the
// same ids, and neither accepts what only Python's rule takes.

func uidSamples() []string {
	return []string{
		"nmb-abcd-efgh-jkmn", "nmb-abcdef", "nmb-" + strings.Repeat("a", 36), "nmb-ABCD-0189-xyZ", "nmb-------", "nmb-abcde",
		"nmb-" + strings.Repeat("a", 37), "NMB-abcd-efgh-jkmn", "abcd-efgh-jkmn-nmb", "nmb-/../../x", "nmb-abcd.efgh", "nmb-abcd efgh",
		"nmb-ábcd-efgh", "nmb-abcd_efgh", "nmb-abcd\nefgh", "", "nmb-", "nmb", "nm", "nmb-abcd\x00efgh", "nmb-abcd-efgh-jkm١",
		" nmb-abcd-efgh-jkmn", "nmb-abcd-efgh-jkmn ", "nmb-abcd-efgh-jkmn\n", "nmb-abcd%2fefgh", "nmb-abcd\\efgh", "nmb-\xff\xfe\xfd\xfc\xfb\xfa",
	}
}

func TestBoxUIDAgreesWithIdentity(t *testing.T) {
	for _, id := range uidSamples() {
		wire, native := BoxUIDValid([]byte(id)), identity.CheckNative(id) == ""
		if wire != native {
			t.Errorf("%q: wire rule %v, identity.CheckNative %v", id, wire, native)
		}
	}
	for _, f := range loadVectors(t) {
		for _, v := range f.Vectors {
			uid, ok := vectorUID(v)
			if !ok {
				continue
			}
			accepted := v.Expect.Error == nil
			if native := identity.CheckNative(uid) == ""; native != accepted || BoxUIDValid([]byte(uid)) != accepted {
				t.Errorf("%s: the vector says %v, identity.CheckNative %v, the wire rule %v", v.ID, accepted, native, BoxUIDValid([]byte(uid)))
			}
		}
	}
}

// vectorUID is the id a box-uid vector tests, when its body holds one as a plain string.
func vectorUID(v vectorCase) (string, bool) {
	if !strings.Contains(v.ID, ".box-uid-") || strings.Contains(v.ID, "not-a-string") || strings.Contains(v.ID, "absent") {
		return "", false
	}
	p, r := ParsePoll([]byte(v.Input["body"].(string)), Options{Limits: PollLimits(), NowMs: testNow})
	if r == RefNone {
		return p.BoxUID, true
	}
	var probe body
	if probe.parse([]byte(v.Input["body"].(string)), pollFields, Options{Limits: PollLimits(), NowMs: testNow}) != RefNone {
		return "", false
	}
	return string(probe.uid[:probe.uidLen]), true
}

// TestBoxUIDNotPythonsRule: ids that Python's own rule takes and the strict rule must refuse.
func TestBoxUIDNotPythonsRule(t *testing.T) {
	for _, id := range []string{"nmb-/../../x", "nmb-ábcd-efgh", "nmb-abcd efgh", "nmb-a/b/c/d/e", "nmb-..-..-.."} {
		if !identity.PythonAccepts(id) {
			t.Fatalf("%q: the sample must be one Python's rule accepts", id)
		}
		if BoxUIDValid([]byte(id)) {
			t.Errorf("%q passes the strict rule", id)
		}
		body := []byte(`{"box_uid": "` + id + `"}`)
		if _, r := ParseIngest(body, ingestOpts()); r != RefBoxUID {
			t.Errorf("ingest with %q: %s", id, r.Code())
		}
		if _, r := ParsePoll(body, Options{Limits: PollLimits(), NowMs: testNow}); r != RefBoxUID {
			t.Errorf("poll with %q: %s", id, r.Code())
		}
	}
}

// FuzzBoxUID: the two rules agree on every input, and an accepted id holds no byte that could
// leave a folder or a URL path segment.
func FuzzBoxUID(f *testing.F) {
	for _, id := range uidSamples() {
		f.Add(id)
	}
	f.Fuzz(func(t *testing.T, id string) {
		wire := BoxUIDValid([]byte(id))
		if native := identity.CheckNative(id) == ""; wire != native {
			t.Fatalf("%q: wire rule %v, identity.CheckNative %v", id, wire, native)
		}
		if wire && (strings.ContainsAny(id, "/\\.%\x00 \n") || len(id) > 40 || !strings.HasPrefix(id, "nmb-")) {
			t.Fatalf("%q was accepted", id)
		}
	})
}
