package redact_test

import (
	"reflect"
	"testing"

	"nmb/internal/redact"
)

// T-12: State for set, empty, the mark and weak values; the result type holds no value.
func TestPresenceState(t *testing.T) {
	weak := func(key, value string) bool { return key == "network.wifi_psk" && value == "networkmeasurebox" }
	cases := []struct {
		value string
		want  redact.PresenceState
	}{
		{"", redact.PresenceState{}},
		{redact.KeepCurrentMark, redact.PresenceState{}},
		{"networkmeasurebox", redact.PresenceState{Set: true, Weak: true}},
		{"q7x-long-enough", redact.PresenceState{Set: true}},
	}
	for _, c := range cases {
		if got := redact.State("network.wifi_psk", c.value, weak); got != c.want {
			t.Errorf("case %+v: got %+v", c.want, got)
		}
	}
	typ := reflect.TypeOf(redact.PresenceState{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Type.Kind() != reflect.Bool {
			t.Errorf("field %s is not a flag", typ.Field(i).Name)
		}
	}
}
