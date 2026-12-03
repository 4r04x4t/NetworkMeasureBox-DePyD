//go:build !router

package server_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"nmb/internal/web/server"
)

// KindStrList (brief S-02 4.4: config.set's "clear" list): an array of checked texts, bodies only.

func listFields() []server.Field {
	return []server.Field{{Name: "clear", Kind: server.KindStrList, Min: 1, Max: 8, MaxItems: 3,
		Check: func(s string) bool { return !strings.Contains(s, "!") }}}
}

func TestKindStrList(t *testing.T) {
	v, e := server.ParseBody([]byte(`{"clear":["a","bb"]}`), listFields())
	if e != nil || !slices.Equal(v.List("clear"), []string{"a", "bb"}) {
		t.Fatalf("list: %v %+v", v.List("clear"), e)
	}
	got := v.List("clear")
	got[0] = "changed"
	if v.List("clear")[0] != "a" {
		t.Fatal("List gives the stored slice")
	}
	if v, e := server.ParseBody([]byte(`{"clear":[]}`), listFields()); e != nil || !v.Has("clear") || len(v.List("clear")) != 0 {
		t.Fatalf("empty list: %+v", e)
	}
	for body, code := range map[string]string{
		`{"clear":"a"}`:               server.CodeType,
		`{"clear":["a",1]}`:           server.CodeType,
		`{"clear":[["a"]]}`:           server.CodeType,
		`{"clear":["a","b","c","d"]}`: server.CodeLength,
		`{"clear":[""]}`:              server.CodeLength,
		`{"clear":["123456789"]}`:     server.CodeLength,
		`{"clear":["a!"]}`:            server.CodePattern,
		`{"clear":["a\u0001"]}`:       server.CodeControlChar,
	} {
		_, e := server.ParseBody([]byte(body), listFields())
		if e == nil || e.Code != code {
			t.Errorf("%s: %+v, want %s", body, e, code)
		}
	}
	if _, e := server.ParseBody([]byte(`{"flag":["a"]}`), []server.Field{{Name: "flag", Kind: server.KindStr, Max: 8}}); e == nil || e.Code != server.CodeType {
		t.Fatalf("an array for a text: %+v", e)
	}
}

func TestKindText(t *testing.T) {
	f := []server.Field{{Name: "v", Kind: server.KindText, Min: 0, Max: 20}}
	for body, text := range map[string]string{`{"v":"a b"}`: "a b", `{"v":10}`: "10", `{"v":-1.5e3}`: "-1.5e3",
		`{"v":true}`: "true", `{"v":false}`: "false", `{"v":""}`: ""} {
		v, e := server.ParseBody([]byte(body), f)
		if e != nil || v.Str("v") != text {
			t.Errorf("%s: %q %+v", body, v.Str("v"), e)
		}
	}
	for body, code := range map[string]string{`{"v":null}`: server.CodeType, `{"v":[1]}`: server.CodeType,
		`{"v":{}}`: server.CodeType, `{"v":"123456789012345678901"}`: server.CodeLength, `{"v":"a\u0007"}`: server.CodeControlChar} {
		if _, e := server.ParseBody([]byte(body), f); e == nil || e.Code != code {
			t.Errorf("%s: %+v, want %s", body, e, code)
		}
	}
}

func TestKindStrListNotInQuery(t *testing.T) {
	b := newBed(t, nil)
	for i, f := range []server.Field{listFields()[0], {Name: "v", Kind: server.KindText, Max: 8}} {
		err := b.srv.Register(server.Route{ID: "t.q" + string(rune('a'+i)), Method: http.MethodGet, Pattern: "/api/t/q" + string(rune('a'+i)),
			Role: server.RoleOwner, Rate: server.RateRead, Query: []server.Field{f},
			Handler: func(*server.Request) server.Answer { return server.Answer{} }})
		if err == nil {
			t.Fatalf("kind %d in a query was taken", f.Kind)
		}
	}
}
