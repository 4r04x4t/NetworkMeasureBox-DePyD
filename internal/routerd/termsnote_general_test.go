//go:build !router

package routerd

import (
	"context"
	"encoding/json"
	"testing"

	"nmb/internal/ipc"
)

// terms.note: root only, a fixed event set and a plain name; queued for the loop.
func TestTermsNoteVerb(t *testing.T) {
	dm := &daemon{}
	v := dm.termsVerbs()[0]
	if len(v.Callers.Components) != 1 || v.Callers.Components[0] != RootComponent {
		t.Fatalf("callers %+v", v.Callers)
	}
	call := func(event, name string) error {
		b, _ := json.Marshal(TermsNote{Event: event, Name: name})
		_, err := v.Handle(context.Background(), &ipc.Request{Args: b})
		return err
	}
	if err := call("cli_rtr_accept", "c01.netztest.at"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{{"web_rtr_accept", "x"}, {"cli_rtr_accept", "a b"}, {"cli_rtr_accept", ""}} {
		if call(bad[0], bad[1]) == nil {
			t.Errorf("%v taken", bad)
		}
	}
	if l := dm.notes.take(); len(l) != 1 || l[0].event != "cli_rtr_accept" {
		t.Fatalf("%+v", l)
	}
}
