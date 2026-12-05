//go:build !router

package store

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	nmbclock "nmb/internal/clock"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/addons/check"
	"nmb/internal/addons/format"
	fake "nmb/internal/testbed/clock"
)

// procChecker runs the checker's code in the test process over the real request format.
type procChecker struct{ calls int }

func (p *procChecker) Check(_ context.Context, kind format.Kind, file []byte) (format.Result, error) {
	p.calls++
	var out bytes.Buffer
	check.Run(bytes.NewReader(append(check.Request(kind, len(file)), file...)), &out)
	r, err := format.ReadVerdict(kind, out.Bytes())
	if err != nil {
		return r, ErrCheckFailed
	}
	return r, nil
}

type downChecker struct{}

func (downChecker) Check(context.Context, format.Kind, []byte) (format.Result, error) {
	return format.Result{}, ErrCheckFailed
}

type memFiles struct {
	b      []byte
	writes int
}

func (m *memFiles) Read() ([]byte, error) { return m.b, nil }
func (m *memFiles) Write(b []byte) error  { m.b = append([]byte(nil), b...); m.writes++; return nil }

func official(t *testing.T, id string) []byte {
	b, err := os.ReadFile(filepath.Join("../../../addons/theme", id+".json")) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type bed struct {
	st    *Store
	files *memFiles
	clk   *fake.FakeClock
	key   ed25519.PrivateKey
}

func newBed(t *testing.T) *bed {
	pub, priv, _ := ed25519.GenerateKey(nil)
	b := &bed{files: &memFiles{}, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil), key: priv}
	var err error
	b.st, err = New(Deps{Files: b.files, Checker: &procChecker{}, Clock: b.clk, Keys: []ed25519.PublicKey{pub}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestUploadOffersOnly(t *testing.T) {
	b := newBed(t)
	o, err := b.st.MakeOffer(t.Context(), "s1", official(t, "navy"), nil)
	if err != nil || o.Theme.ID != "navy" || o.Signed || len(o.Handle) != 32 {
		t.Fatalf("offer: %v %+v", err, o)
	}
	if b.files.writes != 0 {
		t.Fatal("an upload stored something")
	}
}

func TestUnsignedNeedsSecondConfirm(t *testing.T) {
	b := newBed(t)
	o, _ := b.st.MakeOffer(t.Context(), "s1", official(t, "navy"), nil)
	if _, _, err := b.st.Install(t.Context(), "s1", o.Handle, false, false); !errors.Is(err, ErrNeedsTrust) || b.files.writes != 0 {
		t.Fatalf("unsigned without the second tick: %v", err)
	}
	if id, _, err := b.st.Install(t.Context(), "s1", o.Handle, true, false); err != nil || id != "navy" {
		t.Fatalf("install: %v", err)
	}
	if _, _, err := b.st.Install(t.Context(), "s1", o.Handle, true, true); !errors.Is(err, ErrNotFound) {
		t.Fatal("TestOfferReplay: a used handle installed again")
	}
}

func TestSignedBadge(t *testing.T) {
	b := newBed(t)
	file := official(t, "navy")
	sig := ed25519.Sign(b.key, format.SignedMessage(format.KindTheme, file))
	o, err := b.st.MakeOffer(t.Context(), "s1", file, sig)
	if err != nil || !o.Signed {
		t.Fatalf("signed offer: %v", err)
	}
	if _, _, err := b.st.Install(t.Context(), "s1", o.Handle, false, false); err != nil {
		t.Fatalf("a signed theme needs no second tick: %v", err)
	}
	bad := append([]byte(nil), sig...)
	bad[0] ^= 1
	if _, err := b.st.MakeOffer(t.Context(), "s1", file, bad); !errors.Is(err, ErrBadSignature) {
		t.Fatal("tampered signature taken")
	}
	nc := bytes.ReplaceAll(file, []byte("\n"), []byte("\r\n"))
	if _, err := b.st.MakeOffer(t.Context(), "s1", nc, ed25519.Sign(b.key, format.SignedMessage(format.KindTheme, nc))); !errors.Is(err, ErrSigCanonical) {
		t.Fatal("a signed file not in canonical form was taken")
	}
	// after a restart the badge comes from the stored signature, checked again
	again, _ := New(Deps{Files: b.files, Checker: &procChecker{}, Clock: b.clk, Keys: b.st.d.Keys})
	list, _, _, _ := again.List(t.Context(), "s1")
	if len(list) != 1 || !list[0].Signed || list[0].State != "ok" {
		t.Fatalf("after restart: %+v", list)
	}
	nokey, _ := New(Deps{Files: b.files, Checker: &procChecker{}, Clock: b.clk})
	if list, _, _, _ := nokey.List(t.Context(), "s1"); list[0].Signed || list[0].State != "broken" {
		t.Fatal("TestSignedBadgeOnlyFromParent: signed without a key")
	}
	if _, err := nokey.MakeOffer(t.Context(), "s1", file, sig); !errors.Is(err, ErrNoKey) {
		t.Fatal("no key: a signature was taken")
	}
}

func TestInstallNeverChoosesAndSelect(t *testing.T) {
	b := newBed(t)
	o, _ := b.st.MakeOffer(t.Context(), "s1", official(t, "navy"), nil)
	_, _, _ = b.st.Install(t.Context(), "s1", o.Handle, true, false)
	if _, ok := b.st.Active(t.Context()); ok {
		t.Fatal("an install chose the theme")
	}
	if err := b.st.Select(t.Context(), "navy"); err != nil {
		t.Fatal(err)
	}
	if th, ok := b.st.Active(t.Context()); !ok || th.ID != "navy" {
		t.Fatal("select")
	}
	o2, _ := b.st.MakeOffer(t.Context(), "s1", official(t, "navy"), nil)
	if _, _, err := b.st.Install(t.Context(), "s1", o2.Handle, true, false); !errors.Is(err, ErrExists) {
		t.Fatal("an installed id replaced without replace")
	}
	if _, unchosen, err := b.st.Install(t.Context(), "s1", o2.Handle, true, true); err != nil || !unchosen {
		t.Fatal("TestReplaceInUseNeedsChoice")
	}
	if _, ok := b.st.Active(t.Context()); ok {
		t.Fatal("replaced theme still in use")
	}
	if b.st.Select(t.Context(), "teal-slate") == nil || b.st.Select(t.Context(), "amoled") != nil {
		t.Fatal("select of a missing theme / the built-in look")
	}
	_ = b.st.Select(t.Context(), "navy")
	if unchosen, err := b.st.Remove(t.Context(), "navy"); err != nil || !unchosen {
		t.Fatal("TestRemoveInUse")
	}
	if list, eff, _, _ := b.st.List(t.Context(), "s1"); len(list) != 0 || eff != BuiltIn {
		t.Fatal("after remove")
	}
}

func TestOfferOtherSessionAndExpiry(t *testing.T) {
	b := newBed(t)
	o, _ := b.st.MakeOffer(t.Context(), "s1", official(t, "navy"), nil)
	if _, _, err := b.st.Install(t.Context(), "s2", o.Handle, true, false); !errors.Is(err, ErrNotFound) {
		t.Fatal("another session's offer installed")
	}
	if _, _, offers, _ := b.st.List(t.Context(), "s2"); len(offers) != 0 {
		t.Fatal("another session's offer listed")
	}
	b.clk.Advance(OfferLife)
	if _, _, err := b.st.Install(t.Context(), "s1", o.Handle, true, false); !errors.Is(err, ErrNotFound) {
		t.Fatal("TestOfferExpires")
	}
	for i := 0; i < MaxOffers+2; i++ {
		_, _ = b.st.MakeOffer(t.Context(), "s1", official(t, "navy"), nil)
		b.clk.Advance(time.Second)
	}
	if _, _, offers, _ := b.st.List(t.Context(), "s1"); len(offers) != MaxOffers {
		t.Fatalf("offers per session: %d", len(offers))
	}
	b.st.DropSession("s1")
	if _, _, offers, _ := b.st.List(t.Context(), "s1"); len(offers) != 0 {
		t.Fatal("logout keeps offers")
	}
}

func TestRefusedCarriesCodesOnly(t *testing.T) {
	b := newBed(t)
	file := bytes.Replace(official(t, "navy"), []byte(`"format"`), []byte(`"<img src=x onerror=alert(1)>": 1, "format"`), 1)
	_, err := b.st.MakeOffer(t.Context(), "s1", file, nil)
	var r *Refused
	if !errors.As(err, &r) || len(r.Issues) != 1 || format.CodeWord(r.Issues[0].Code) != "unknown_member" {
		t.Fatalf("got %v", err)
	}
}

func TestInstallLimit(t *testing.T) {
	b := newBed(t)
	base := official(t, "navy")
	for i := 0; i < MaxInstalled+1; i++ {
		id := "t" + string(rune('a'+i))
		file := bytes.Replace(base, []byte(`"id": "navy"`), []byte(`"id": "`+id+`"`), 1)
		o, err := b.st.MakeOffer(t.Context(), "s1", file, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = b.st.Install(t.Context(), "s1", o.Handle, true, false)
		if i < MaxInstalled && err != nil || i == MaxInstalled && !errors.Is(err, ErrLimit) {
			t.Fatalf("%d: %v", i, err)
		}
	}
}

func TestFallbackBrokenAndNoChild(t *testing.T) {
	b := newBed(t)
	o, _ := b.st.MakeOffer(t.Context(), "s1", official(t, "navy"), nil)
	_, _, _ = b.st.Install(t.Context(), "s1", o.Handle, true, false)
	_ = b.st.Select(t.Context(), "navy")
	// a stored file changed on disk: the checker refuses it; listed as broken, never deleted
	b.files.b = bytes.Replace(b.files.b, []byte(`#38bdf8`), []byte(`#000000`), -1)
	again, _ := New(Deps{Files: b.files, Checker: &procChecker{}, Clock: b.clk})
	if _, ok := again.Active(t.Context()); ok || again.Broken() != 1 {
		t.Fatal("TestFallbackBroken")
	}
	_ = again.Select(t.Context(), "amoled")
	if !strings.Contains(string(b.files.b), "navy") {
		t.Fatal("a save dropped a broken file")
	}
	down, _ := New(Deps{Files: b.files, Checker: downChecker{}, Clock: b.clk})
	if _, ok := down.Active(t.Context()); ok {
		t.Fatal("TestFallbackNoChild")
	}
	if _, err := down.MakeOffer(t.Context(), "s1", official(t, "navy"), nil); !errors.Is(err, ErrCheckFailed) {
		t.Fatal("no checker: an offer was made")
	}
}

// The socket protocol of the real checker unit, with check.Run serving each connection.
func TestSocketChecker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			check.Run(c, c)
			_ = c.Close()
		}
	}()
	r, err := SocketChecker{Path: path, Clock: nmbclock.New(nil, nil)}.Check(t.Context(), format.KindTheme, official(t, "navy"))
	if err != nil || r.Theme.ID != "navy" {
		t.Fatalf("socket: %v", err)
	}
	if _, err := (SocketChecker{Path: path + "x", Clock: nmbclock.New(nil, nil)}).Check(t.Context(), format.KindTheme, []byte("{}")); !errors.Is(err, ErrCheckFailed) {
		t.Fatal("no socket must be check_failed")
	}
}
