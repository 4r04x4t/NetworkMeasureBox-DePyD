//go:build !router

package server_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/websrv"
	"nmb/internal/web/server"
)

func TestDocumentGzipAndText(t *testing.T) {
	clk := fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil)
	srv := websrv.General(t, clk, "correct horse battery", 10000)
	payload := bytes.Repeat([]byte("abc"), 600)
	_ = srv.Register(server.Route{ID: "test.gz", Method: http.MethodGet, Pattern: "/api/test/gz", Role: server.RoleAnyone, Rate: server.RateRead,
		Handler: func(*server.Request) server.Answer {
			return server.Answer{Body: server.Document{Type: server.DocGzip, Inline: true, FileName: "out.tar.gz", Bytes: payload}}
		}})
	_ = srv.Register(server.Route{ID: "test.txt", Method: http.MethodGet, Pattern: "/api/test/txt", Role: server.RoleAnyone, Rate: server.RateRead,
		Handler: func(*server.Request) server.Answer {
			return server.Answer{Body: server.Document{Type: server.DocText, Inline: true, FileName: "out.txt", Bytes: []byte("hello\n")}}
		}})

	doReq := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr, r.Host = "127.0.0.1:40000", "localhost"
		r.Header.Set("Accept-Encoding", "gzip")
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}))
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}

	gz := doReq("/api/test/gz")
	if gz.Code != 200 || gz.Header().Get("Content-Type") != server.DocGzip || gz.Header().Get("Content-Encoding") != "" {
		t.Fatalf("gz headers: code=%d %v", gz.Code, gz.Header())
	}
	if !strings.HasPrefix(gz.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("gz disposition: %q", gz.Header().Get("Content-Disposition"))
	}
	txt := doReq("/api/test/txt")
	if txt.Code != 200 || txt.Header().Get("Content-Type") != server.DocText || txt.Body.String() != "hello\n" {
		t.Fatalf("txt: code=%d %q %v", txt.Code, txt.Body.String(), txt.Header())
	}
}
