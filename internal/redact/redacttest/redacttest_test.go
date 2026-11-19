package redacttest_test

import (
	"strings"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/redact/redacttest"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

// T-21: NoLeak's failure names the needle's key, number and offset, never the value or a part
// of it (checked with a planted leak); parts come from the random part only (O-F04-708).
func TestNoLeakMessageHoldsNoValue(t *testing.T) {
	sec := host.Secrets(t)
	v := sec.New()
	planted := redact.Needles{{Key: "telegram.token", Value: v, Kind: redact.KindSecret}}
	random := v[len("test-token-"):]
	cases := map[string]string{"whole": "x " + v, "part": "x " + random[5:9] + " y"}
	for name, out := range cases {
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { redacttest.NoLeak(tb, []byte(out), planted, redacttest.MinPart) })
		errs := rec.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0], "telegram.token") || !strings.Contains(errs[0], "byte 2") {
			t.Errorf("%s: messages %d, want one naming the key and the offset", name, len(errs))
		}
		for _, e := range errs {
			if redacttest.Find([]byte(e), planted, redacttest.MinPart) != nil {
				t.Errorf("%s: the failure message holds a part of the value", name)
			}
		}
	}
	if got := redacttest.Find([]byte(`"telegram.token":"[REDACTED_SECRET]","password_set":true`), planted, redacttest.MinPart); got != nil {
		t.Errorf("a part of the fixed prefix or the vocabulary counted as a leak: %v", got)
	}
}

// The prefix redacttest skips is reserved.TokenPrefix: an output that holds only the fixed prefix
// of a planted host.Secrets value is no leak; with another prefix its parts would count as one.
func TestTokenPrefixIsReserved(t *testing.T) {
	v := host.Secrets(t).New()
	if !strings.HasPrefix(v, reserved.TokenPrefix) {
		t.Fatalf("host.Secrets value without reserved.TokenPrefix")
	}
	planted := redact.Needles{{Key: "k", Value: v, Kind: redact.KindSecret}}
	if got := redacttest.Find([]byte("x "+reserved.TokenPrefix+" y"), planted, redacttest.MinPart); got != nil {
		t.Errorf("the fixed prefix alone counted as a leak: %v", got)
	}
}
