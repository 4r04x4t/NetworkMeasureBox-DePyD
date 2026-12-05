//go:build !router

package store

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"nmb/internal/addons"
	"nmb/internal/addons/format"
)

// checkShippedTrust: an unsigned shipped file still needs the trust tick; a signed one installs.
func checkShippedTrust(t *testing.T, b *bed) {
	t.Helper()
	o, err := b.st.OfferShipped(t.Context(), "s1", "teal-slate.json")
	if err != nil || o.Signed {
		t.Fatalf("offer: %+v %v", o, err)
	}
	if _, _, err := b.st.Install(t.Context(), "s1", o.Handle, false, false); !errors.Is(err, ErrNeedsTrust) {
		t.Fatalf("unsigned without trust: %v", err)
	}
	if o, err = b.st.OfferShipped(t.Context(), "s1", "navy.json"); err != nil || !o.Signed {
		t.Fatalf("signed offer: %+v %v", o, err)
	}
	if _, _, err := b.st.Install(t.Context(), "s1", o.Handle, false, false); err != nil {
		t.Fatalf("signed install: %v", err)
	}
}

// The shipped files: a refused one is left out, a checker that cannot run is not cached, a
// signed one is offered as signed, and an offer still needs the store's own rules.
func TestShippedOffers(t *testing.T) {
	b := newBed(t)
	navy := official(t, "navy")
	sig := ed25519.Sign(b.key, format.SignedMessage(format.KindTheme, navy))
	files := []addons.Shipped{{Name: "navy.json", Bytes: navy, Sig: sig}, {Name: "bad.json", Bytes: []byte(`{"id":"x"}`)},
		{Name: "teal-slate.json", Bytes: official(t, "teal-slate")}}
	reads := 0
	b.st.d.Shipped = func() ([]addons.Shipped, error) { reads++; return files, nil }
	b.st.d.Checker = downChecker{}
	if _, err := b.st.Shipped(t.Context()); !errors.Is(err, ErrCheckFailed) {
		t.Fatalf("checker down: %v", err)
	}
	b.st.d.Checker = &procChecker{}
	list, err := b.st.Shipped(t.Context())
	if err != nil || len(list) != 2 || list[0].Theme.ID != "navy" || !list[0].Signed || list[1].Signed || reads != 2 {
		t.Fatalf("list %+v %v reads %d", list, err, reads)
	}
	if _, err := b.st.OfferShipped(t.Context(), "s1", "bad.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused file was offered: %v", err)
	}
	checkShippedTrust(t, b)
	if list, _ := b.st.Shipped(t.Context()); list[0].Installed != "1.0.0" || reads != 2 {
		t.Fatalf("installed not shown or files read again: %+v %d", list, reads)
	}
}
