//go:build !router

// Package theme is the web area of the theme add-ons (package P-09s; brief P-09 5.3-5.5,
// addendum P-09s 5): list, offer (upload), install, choose, remove, and the active colours the
// shell applies. Owner only, every POST with the server's CSRF layers. The handlers only parse
// and format: the store holds every rule, and no answer carries a byte of an uploaded file
// (codes and offsets only; the theme values are re-written from checked integers).
//
// The upload is a JSON member holding the file in base64 (no raw-body route kind exists, brief
// P-09 B-1): the web process only decodes base64; the file's bytes go to the checker unread.
package theme

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"nmb/internal/addons"
	"nmb/internal/addons/format"
	"nmb/internal/addons/store"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteList         = "theme.list"
	RouteActive       = "theme.active"
	RouteSheet        = "theme.sheet"
	RoutePreview      = "theme.preview"
	RouteOffer        = "theme.offer"
	RouteInstall      = "theme.install"
	RouteSelect       = "theme.select"
	RouteRemove       = "theme.remove"
	RouteRemoveBroken = "theme.remove_broken"
	RouteShipped      = "theme.shipped"
	RouteShippedOffer = "theme.shipped_offer"
	base              = "/api/theme"
	confirmWord       = "YES"
	maxFileB64        = (format.PackageLimit + 2) / 3 * 4
	offerMaxBody      = maxFileB64 + maxSigB64 + 256
	maxSigB64         = (format.SigSize + 2) / 3 * 4
	maxShippedName    = 48
)

// Store is what the area needs of the store.
type Store interface {
	List(ctx context.Context, session string) ([]store.Entry, string, []store.Offer, error)
	Active(ctx context.Context) (format.Theme, bool)
	MakeOffer(ctx context.Context, session string, file, sig []byte) (store.Offer, error)
	Install(ctx context.Context, session, handle string, trust, replace bool) (string, bool, error)
	Select(ctx context.Context, id string) error
	Remove(ctx context.Context, id string) (bool, error)
	RemoveBroken(ctx context.Context) error
	Broken() int
	OfferTheme(session, handle string) (format.Theme, bool)
	Shipped(ctx context.Context) ([]store.Available, error)
	OfferShipped(ctx context.Context, session, name string) (store.Offer, error)
}

// Area is the theme area.
type Area struct {
	st    Store
	audit func(event string, names []string)
}

// New makes the area; audit may be nil.
func New(st Store, audit func(string, []string)) (*Area, error) {
	if st == nil {
		return nil, errors.New("theme area: a store is needed")
	}
	return &Area{st: st, audit: audit}, nil
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

var (
	b64Chars    = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)
	handleChars = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func isB64(s string) bool    { return b64Chars.MatchString(s) }
func isHandle(s string) bool { return handleChars.MatchString(s) }
func isID(s string) bool     { return s == store.BuiltIn || format.ValidID(s) }

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	yes := server.Field{Name: "confirm", Kind: server.KindEnum, Enum: []string{confirmWord}, Required: true}
	id := server.Field{Name: "id", Kind: server.KindStr, Min: 1, Max: format.IDMax, Check: isID, Required: true}
	for _, rt := range []server.Route{
		{ID: RouteList, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveList},
		{ID: RouteActive, Method: http.MethodGet, Pattern: base + "/active", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveActive},
		{ID: RouteSheet, Method: http.MethodGet, Pattern: base + "/active.css", Role: server.RoleOwner, Rate: server.RateRead,
			Query: []server.Field{{Name: "v", Kind: server.KindInt, Min: 0, Max: server.MaxSafeInt}}, Handler: a.serveSheet},
		{ID: RoutePreview, Method: http.MethodGet, Pattern: base + "/offer.css", Role: server.RoleOwner, Rate: server.RateRead,
			Query: []server.Field{{Name: "offer", Kind: server.KindStr, Min: 32, Max: 32, Check: isHandle, Required: true}}, Handler: a.servePreview},
		{ID: RouteOffer, Method: http.MethodPost, Pattern: base + "/offer", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: offerMaxBody,
			Body: []server.Field{{Name: "file", Kind: server.KindStr, Min: 1, Max: maxFileB64, Check: isB64, Required: true},
				{Name: "sig", Kind: server.KindStr, Min: 0, Max: maxSigB64, Check: isB64}}, Handler: a.serveOffer},
		{ID: RouteInstall, Method: http.MethodPost, Pattern: base + "/install", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 256,
			Body: []server.Field{{Name: "offer", Kind: server.KindStr, Min: 32, Max: 32, Check: isHandle, Required: true}, yes,
				{Name: "trust", Kind: server.KindBool}, {Name: "replace", Kind: server.KindBool}}, Handler: a.serveInstall},
		{ID: RouteSelect, Method: http.MethodPost, Pattern: base + "/select", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 128,
			Body: []server.Field{id}, Handler: a.serveSelect},
		{ID: RouteRemove, Method: http.MethodPost, Pattern: base + "/remove", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 128,
			Body: []server.Field{id, yes}, Handler: a.serveRemove},
		{ID: RouteRemoveBroken, Method: http.MethodPost, Pattern: base + "/remove_broken", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64,
			Body: []server.Field{yes}, Handler: a.serveRemoveBroken},
		{ID: RouteShipped, Method: http.MethodGet, Pattern: base + "/shipped", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveShipped},
		{ID: RouteShippedOffer, Method: http.MethodPost, Pattern: base + "/shipped/offer", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 128,
			Body:    []server.Field{{Name: "name", Kind: server.KindStr, Min: 1, Max: maxShippedName, Check: addons.ValidShippedName, Required: true}},
			Handler: a.serveShippedOffer},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// colours is a theme's colours by token name, written from the integers.
func colours(t *format.Theme) map[string]string {
	out := make(map[string]string, format.NumTokens)
	for i, n := range format.TokenNames() {
		out[n] = t.Colors[i].Hex()
	}
	return out
}

type themeView struct {
	Layout  string            `json:"layout"`
	Density string            `json:"density"`
	Icons   string            `json:"icons"`
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Version string            `json:"version"`
	Licence string            `json:"licence"`
	Signed  bool              `json:"signed"`
	State   string            `json:"state"`
	Colors  map[string]string `json:"colors"`
}

type offerView struct {
	themeView
	Offer     string `json:"offer"`
	Installed string `json:"installed"`
}

func view(t *format.Theme, signed bool, state string) themeView {
	return themeView{ID: t.ID, Name: t.Name, Version: t.Version, Licence: format.LicenceID(t.Licence), Signed: signed, State: state, Colors: colours(t),
		Layout: format.Word(format.Layouts(), t.Layout), Density: format.Word(format.Densities(), t.Density), Icons: format.Word(format.IconSets(), t.Icons)}
}

func (a *Area) serveList(r *server.Request) server.Answer {
	list, effective, offers, err := a.st.List(r.Ctx, r.SessionKey())
	if err != nil {
		return failed(err)
	}
	themes := make([]themeView, 0, len(list))
	for i := range list {
		state := list[i].State
		if state == "ok" && list[i].Theme.ID == effective {
			state = "in_use"
		}
		themes = append(themes, view(&list[i].Theme, list[i].Signed, state))
	}
	ov := make([]offerView, 0, len(offers))
	for i := range offers {
		ov = append(ov, offerView{themeView: view(&offers[i].Theme, offers[i].Signed, "offered"), Offer: offers[i].Handle, Installed: offers[i].Installed})
	}
	return server.Answer{Body: map[string]any{"builtin": store.BuiltIn, "effective": effective, "themes": themes, "offers": ov,
		"broken": a.st.Broken(), "kinds": format.Kinds(), "limit_bytes": format.PackageLimit}}
}

func (a *Area) serveActive(r *server.Request) server.Answer {
	t, ok := a.st.Active(r.Ctx)
	if !ok {
		return server.Answer{Body: map[string]any{"id": store.BuiltIn}}
	}
	scheme := "light"
	if format.DarkScheme(t.Colors[format.TokBg]) {
		scheme = "dark"
	}
	return server.Answer{Body: map[string]any{"id": t.ID, "colors": colours(&t), "scheme": scheme,
		"layout": format.Word(format.Layouts(), t.Layout), "density": format.Word(format.Densities(), t.Density),
		"icons": format.Word(format.IconSets(), t.Icons)}}
}

// Sheet is the style sheet of a theme (brief P-09 4.4), written from the integers only:
// ":root{" then each token as "--nmb-<name>:#rrggbb;" in table order, then "color-scheme:dark"
// or "light", "}" and a line feed; for a theme package then its canonical style sheet (P-09t,
// format.CanonCSS: checked by the checker and again by this process).
func Sheet(t *format.Theme) []byte {
	var b strings.Builder
	b.WriteString(":root{")
	for i, n := range format.TokenNames() {
		b.WriteString("--nmb-" + n + ":" + t.Colors[i].Hex() + ";")
	}
	scheme := "light"
	if format.DarkScheme(t.Colors[format.TokBg]) {
		scheme = "dark"
	}
	b.WriteString("color-scheme:" + scheme + "}\n")
	b.WriteString(t.CSS)
	return []byte(b.String())
}

// serveSheet is the chosen theme's style sheet, linked by the shell after app.css; empty for the
// built-in look (or when the chosen theme cannot be used).
func (a *Area) serveSheet(r *server.Request) server.Answer {
	var css []byte
	if t, ok := a.st.Active(r.Ctx); ok {
		css = Sheet(&t)
	}
	return server.Answer{Body: server.Document{Type: server.DocCSS, Inline: true, Bytes: css}}
}

// servePreview is the style sheet of one of this session's offers (P-09t): the page links it in
// place of the chosen theme's sheet to show the theme before it is installed. Not found for any
// other handle; the same checked, canonical bytes as Sheet, under the document policy.
func (a *Area) servePreview(r *server.Request) server.Answer {
	t, ok := a.st.OfferTheme(r.SessionKey(), r.Query.Str("offer"))
	if !ok {
		return server.Answer{Err: &server.Error{Code: server.CodeNotFound, Detail: "no such offer"}}
	}
	return server.Answer{Body: server.Document{Type: server.DocCSS, Inline: true, Bytes: Sheet(&t)}}
}

func (a *Area) serveOffer(r *server.Request) server.Answer {
	file, err1 := base64.StdEncoding.Strict().DecodeString(r.Body.Str("file"))
	sig, err2 := base64.StdEncoding.Strict().DecodeString(r.Body.Str("sig"))
	switch {
	case err1 != nil:
		return invalid("file", server.CodePattern)
	case err2 != nil || (len(sig) != 0 && len(sig) != format.SigSize):
		return invalid("sig", "signature_invalid")
	case len(file) > format.PackageLimit:
		return invalid("file", "too_large")
	}
	o, err := a.st.MakeOffer(r.Ctx, r.SessionKey(), file, sig)
	var ref *store.Refused
	if errors.As(err, &ref) {
		issues := make([]server.Issue, 0, len(ref.Issues))
		for _, is := range ref.Issues {
			issues = append(issues, server.Issue{Field: "file[" + strconv.Itoa(int(is.At)) + "]", Code: format.CodeWord(is.Code)})
		}
		a.note("addon_rejected")
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the theme file is refused", Issues: issues}}
	}
	if err != nil {
		return failed(err)
	}
	return server.Answer{Body: offerView{themeView: view(&o.Theme, o.Signed, "offered"), Offer: o.Handle, Installed: o.Installed}}
}

// shippedView is a shipped theme file as listed (package ADDONS-FIX).
type shippedView struct {
	themeView
	File      string `json:"file"`
	Installed string `json:"installed"`
}

// serveShipped lists the shipped theme files the checker accepted, with their colours.
func (a *Area) serveShipped(r *server.Request) server.Answer {
	list, err := a.st.Shipped(r.Ctx)
	if err != nil {
		return failed(err)
	}
	out := make([]shippedView, 0, len(list))
	for i := range list {
		out = append(out, shippedView{themeView: view(&list[i].Theme, list[i].Signed, "shipped"), File: list[i].Name, Installed: list[i].Installed})
	}
	return server.Answer{Body: map[string]any{"available": out}}
}

// serveShippedOffer offers a shipped file to this session; it is installed as an upload is.
func (a *Area) serveShippedOffer(r *server.Request) server.Answer {
	o, err := a.st.OfferShipped(r.Ctx, r.SessionKey(), r.Body.Str("name"))
	if err != nil {
		return failed(err)
	}
	return server.Answer{Body: offerView{themeView: view(&o.Theme, o.Signed, "offered"), Offer: o.Handle, Installed: o.Installed}}
}

func (a *Area) serveInstall(r *server.Request) server.Answer {
	id, unchosen, err := a.st.Install(r.Ctx, r.SessionKey(), r.Body.Str("offer"), r.Body.Bool("trust"), r.Body.Bool("replace"))
	if err != nil {
		return failed(err)
	}
	a.note("addon_installed")
	return server.Answer{Body: map[string]any{"id": id, "unchosen": unchosen}}
}

func (a *Area) serveSelect(r *server.Request) server.Answer {
	if err := a.st.Select(r.Ctx, r.Body.Str("id")); err != nil {
		return failed(err)
	}
	a.note("theme_selected")
	return server.Answer{Body: map[string]any{"effective": r.Body.Str("id")}}
}

func (a *Area) serveRemove(r *server.Request) server.Answer {
	unchosen, err := a.st.Remove(r.Ctx, r.Body.Str("id"))
	if err != nil {
		return failed(err)
	}
	a.note("addon_removed")
	return server.Answer{Body: map[string]any{"unchosen": unchosen}}
}

func (a *Area) serveRemoveBroken(r *server.Request) server.Answer {
	if err := a.st.RemoveBroken(r.Ctx); err != nil {
		return failed(err)
	}
	a.note("addon_removed")
	return server.Answer{Body: map[string]any{"broken": 0}}
}

func (a *Area) note(event string) {
	if a.audit != nil {
		a.audit(event, []string{"theme"})
	}
}

func invalid(field, code string) server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the value is not taken",
		Issues: []server.Issue{{Field: field, Code: code}}}}
}

// failed maps a store refusal to the error body; the store's words go in an issue.
func failed(err error) server.Answer {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return server.Answer{Err: &server.Error{Code: server.CodeNotFound, Detail: "no such offer or theme"}}
	case errors.Is(err, store.ErrExists):
		return server.Answer{Err: &server.Error{Code: "exists", Detail: "a theme with this id is installed"}}
	case errors.Is(err, store.ErrLimit):
		return server.Answer{Err: &server.Error{Code: "full", Detail: "too many themes or offers"}}
	case errors.Is(err, store.ErrNoKey):
		return server.Answer{Err: &server.Error{Code: "no_key", Detail: "this build has no add-on key"}}
	case errors.Is(err, store.ErrNeedsTrust):
		return server.Answer{Err: &server.Error{Code: "confirm_required", Detail: "an unsigned theme needs the second confirmation",
			Issues: []server.Issue{{Field: "trust", Code: "unsigned_needs_trust"}}}}
	case errors.Is(err, store.ErrBadSignature), errors.Is(err, store.ErrSigCanonical):
		return invalid("sig", err.Error())
	case errors.Is(err, store.ErrNotAllowed):
		return invalid("id", server.CodeNotAllowed)
	case errors.Is(err, store.ErrCheckFailed):
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the add-on checker did not answer",
			Issues: []server.Issue{{Code: "check_failed"}}}}
	}
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the theme store cannot be read or written"}}
}
