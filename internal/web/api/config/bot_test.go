//go:build !router

package config_test

import (
	"errors"
	"maps"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/web/api/config"
)

type botStore struct {
	m      map[string]string
	writes int
	fail   bool
}

func (s *botStore) Read() (map[string]string, error) {
	if s.fail {
		return nil, errors.New("x")
	}
	return maps.Clone(s.m), nil
}

func (s *botStore) Write(v map[string]string) error {
	s.writes++
	s.m = maps.Clone(v)
	return nil
}

// The bot's keys (BOTCONF): settable by their F-04a name, checked (the bot's name rule too),
// stored in the bot store, listed as editable with their value; a same value writes nothing.
func TestBotKeysSetAndListed(t *testing.T) {
	b := newBed(t, "[web]\nenabled = true\nactions = all\n")
	bs := &botStore{m: map[string]string{}}
	area, err := config.New(config.Deps{Clock: b.clk, Settings: b.st, Table: speedconf.NewWebTable(limits), Root: b.st.src, Bot: bs})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key, text, code string
		changed         bool
	}{
		{"telegram.summary_hour", "21", "", true},
		{"telegram.summary_hour", "21", "", false},
		{"telegram.summary_hour", "24", "range", false},
		{"telegram.language", "de", "", true},
		{"telegram.language", "xx", "not_allowed", false},
		{"telegram.name", "Home box", "", true},
		{"telegram.name", "<script>", "bad_name", false},
		{"telegram.notify_speed", "failed", "", true},
		{"telegram.daily_report", "true", "", true},
	} {
		r, err := area.SetOne(tc.key, tc.text)
		if err != nil || r.Changed != tc.changed || (tc.code == "") != (r.Code == "") || r.Changed && !r.Bot {
			t.Errorf("%s=%s: %+v %v", tc.key, tc.text, r, err)
		}
	}
	want := map[string]string{"telegram.summary_hour": "21", "telegram.language": "de", "telegram.name": "Home box",
		"telegram.notify_speed": "failed", "telegram.daily_report": "true"}
	if !maps.Equal(bs.m, want) || bs.writes != 5 {
		t.Fatalf("%v writes %d", bs.m, bs.writes)
	}
	checkBotKeysListed(t, b, area, want)
	if _, code := config.CheckBotValue(schema.Load(), "telegram.token", "x"); code == "" {
		t.Fatal("a secret is a bot key")
	}
}

// checkBotKeysListed: the five bot keys are listed as editable with their value.
func checkBotKeysListed(t *testing.T, b *bed, area *config.Area, want map[string]string) {
	t.Helper()
	conf := b.st.Read()
	found := 0
	for _, e := range area.Catalog(&conf) {
		if v, ok := want[e.Key]; ok {
			found++
			if e.State != config.StateEditable || e.Value == nil || *e.Value != v || e.Source != "web" {
				t.Errorf("%s: %+v", e.Key, e)
			}
		}
	}
	if found != 5 {
		t.Fatalf("listed %d", found)
	}
}
