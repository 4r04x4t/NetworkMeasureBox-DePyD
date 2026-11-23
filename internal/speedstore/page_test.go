package speedstore

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nmb/internal/ipc"
)

// SPD1-R18: the verb's arguments are checked, its answer is a page of rows oldest first with
// the counters, and its callers are the ones it was given.
func TestVerb(t *testing.T) {
	run, _ := folder(t, "nmbd")
	s := openStore(t, run, nil, fakeClock(at()))
	for i := 1; i <= 3; i++ {
		if _, err := s.Append(okRow(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	call := verbCaller(t, s)
	p, err := call(`{"after_id":1,"limit":1}`)
	if err != nil || len(p.Rows) != 1 || p.Rows[0].ID != 2 || !p.More || p.Store != PlaceRAM {
		t.Fatalf("page %+v %v", p, err)
	}
	if p, err = call(``); err != nil || len(p.Rows) != 3 || p.More {
		t.Fatalf("no args: %+v %v", p, err)
	}
	for _, bad := range []string{`{"limit":51}`, `{"after_id":-1}`, `{"limit":-1}`, `{"x":1}`, `[1]`} {
		_, err := call(bad)
		wantInvalid(t, bad, err)
	}
}

func wantInvalid(t *testing.T, args string, err error) {
	t.Helper()
	var e *ipc.Error
	if !errors.As(err, &e) || e.Code != ipc.CodeInvalid {
		t.Errorf("%s: %v", args, err)
	}
}

// SPD1-R18: an answer stays below the IPC payload however long the rows are.
func TestPageFitsTheFrame(t *testing.T) {
	run, _ := folder(t, "nmbd")
	st := newStick(t, true)
	s := openStore(t, run, st, fakeClock(at()))
	long := strings.Repeat("x", 1000)
	for i := 1; i <= 60; i++ {
		r := okRow(int64(i))
		r.Error = &long
		r.ServerName = str(strings.Repeat("s", 256))
		r.ResultURL = str("https://speed.test/" + strings.Repeat("r", 2000))
		if _, err := s.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.Rows(0, MaxPageRows)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	if len(b) > ipc.MaxPayload || !p.More || len(p.Rows) == 0 {
		t.Fatalf("answer of %d bytes, %d rows, more %v", len(b), len(p.Rows), p.More)
	}
}

// verbCaller checks the verb's row and returns a call of its handler.
func verbCaller(t *testing.T, s *Store) func(string) (Page, error) {
	t.Helper()
	v := s.Verb(ipc.Callers{Components: []string{"priv"}})
	if v.Name != VerbResults || len(v.Callers.Components) != 1 || v.Callers.AnyComponent {
		t.Fatalf("spec %+v", v.Spec)
	}
	return func(args string) (Page, error) {
		res, err := v.Handle(t.Context(), &ipc.Request{Verb: VerbResults, Args: json.RawMessage(args)})
		if err != nil {
			return Page{}, err
		}
		return res.(Page), nil
	}
}
