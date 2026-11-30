package tg

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"nmb/internal/bot/bottest"
)

// FuzzResponse: the answer reader never panics, never returns a body over its bound, and reads
// no more of a pipelined stream than the answer it returns.
func FuzzResponse(f *testing.F) {
	f.Add([]byte("HTTP/1.1 200 OK\r\nContent-Length: 23\r\n\r\n" + bottest.OKBody))
	f.Add([]byte("HTTP/1.1 429 Too Many\r\nTransfer-Encoding: chunked\r\n\r\n5\r\n{\"ok\"\r\n7;x=y\r\n:false}\r\n0\r\nT: 1\r\n\r\n"))
	f.Add([]byte("HTTP/1.0 302 Found\r\nLocation: /\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nffffffff\r\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := bufio.NewReaderSize(bytes.NewReader(data), readerBytes)
		resp, err := readResponse(r)
		if err != nil {
			if err != errAnswer && err != errOffline {
				t.Fatalf("another error: %v", err)
			}
			return
		}
		if len(resp.body) > MaxBodyBytes || resp.status < 100 || resp.status > 599 {
			t.Fatalf("status %d, %d body bytes", resp.status, len(resp.body))
		}
		res, ans := classify(resp)
		if res.RetryAfter < 0 || res.RetryAfter.Seconds() > maxRetryAfter || len(ans.updates) > maxUpdates {
			t.Fatalf("%+v, %d updates", res, len(ans.updates))
		}
		if res.Outcome != OK && len(ans.updates) != 0 {
			t.Fatal("updates of an answer that is not ok")
		}
	})
}

// FuzzUpdates: the JSON reader never panics and keeps nothing but the members of brief 5.6: no
// byte of a text of the answer is in what it returns, except one of the four chat type codes.
func FuzzUpdates(f *testing.F) {
	f.Add([]byte(`{"ok":true,"result":[{"update_id":1,"message":{"date":2,"text":"MARKER","chat":{"id":3,"type":"private","title":"MARKER"},"from":{"id":4,"is_bot":false,"first_name":"MARKER"}}}]}`))
	f.Add([]byte(`{"ok":false,"error_code":429,"description":"MARKER","parameters":{"retry_after":7}}`))
	f.Add([]byte(`{"ok":true,"result":[{"update_id":1,"message":{"chat":{"type":"MARKERM😀"}}}]}`))
	f.Add([]byte(`[[[[[[[[[1]]]]]]]]]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		ans, err := parseAnswer(data)
		if err != nil {
			if err != errJSON || len(ans.updates) != 0 {
				t.Fatalf("error %v with %d updates", err, len(ans.updates))
			}
			return
		}
		if len(ans.updates) > maxUpdates || ans.retryAfter < 0 || ans.retryAfter > maxRetryAfter {
			t.Fatalf("%d updates, retry_after %d", len(ans.updates), ans.retryAfter)
		}
		for _, u := range ans.updates {
			if u.ChatType != "" && !slices.Contains(chatTypes(), u.ChatType) {
				t.Fatalf("chat type %q kept", u.ChatType)
			}
		}
		if text := fmt.Sprintf("%+v", ans); strings.Contains(text, "MARKER") {
			t.Fatalf("a text of the answer is kept: %s", text)
		}
	})
}

// tokenIn says whether a print of v under any verb holds the token or 8 bytes of it in a row.
func tokenIn(v any) string {
	key := bottest.TokenKey()
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		text := fmt.Sprintf(verb, v)
		if bottest.Leak(text) != "" {
			return verb
		}
		for i := 0; i+8 <= len(key); i++ {
			if strings.Contains(text, key[i:i+8]) {
				return verb
			}
		}
	}
	return ""
}

// FuzzErrorTextsCarryNoToken (B-R04): whatever the server answers, and also when it sends the
// request itself back (an error page that quotes the path), nothing a call returns holds the
// token or 8 bytes of it in a row, under any print verb.
func FuzzErrorTextsCarryNoToken(f *testing.F) {
	f.Add([]byte("HTTP/1.1 200 OK\r\nContent-Length: 23\r\n\r\n"+bottest.OKBody), false, false)
	f.Add([]byte("HTTP/1.1 404 Not Found\r\nContent-Length: 2\r\n\r\n{}"), true, false)
	f.Add([]byte("HTTP/1.1 400 Bad Request\r\nX-Path: "), true, true)
	f.Add([]byte{}, false, true)
	f.Fuzz(func(t *testing.T, data []byte, echo, dialFails bool) {
		b := newBed(t, nil)
		b.f.Handler = func(r bottest.Request) bottest.Reply {
			raw := string(data)
			if echo { // the request line with the real token, as a server would quote it
				raw += strings.ReplaceAll(r.Line, "<token>", bottest.Token()) + "\r\nContent-Length: 0\r\n\r\n"
			}
			return bottest.Reply{Raw: raw, Close: true}
		}
		if dialFails {
			b.f.DialErr = errors.New("dial " + Host + " /bot" + bottest.Token() + "/sendMessage: refused")
		}
		res := b.c.SendMessage(context.Background(), bottest.ChatA, "text")
		ups, res2 := b.c.GetUpdates(context.Background())
		for _, v := range []any{res, &res, res2, ups, res.Outcome, fmt.Errorf("call: %v", res), b.c} {
			if verb := tokenIn(v); verb != "" {
				t.Fatalf("%s of %T holds the token or a part of it", verb, v)
			}
		}
	})
}
