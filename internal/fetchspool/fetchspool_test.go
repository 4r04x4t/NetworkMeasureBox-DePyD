package fetchspool

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// spool makes a spool like /etc/init.d/nmb-fetch and a fake broker that answers each id with
// answer(req text, body) -> (status code, answer).
func spool(t *testing.T, answer func(req string, body []byte) (int, string)) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"req", "out"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	wake := filepath.Join(dir, "wake")
	if err := syscall.Mkfifo(wake, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(wake, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	go func() {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			id := sc.Text()
			req, _ := os.ReadFile(filepath.Join(dir, "req", id))
			body, _ := os.ReadFile(filepath.Join(dir, "req", id+".b"))
			code, ans := answer(string(req), body)
			_ = os.WriteFile(filepath.Join(dir, "out", id), []byte(ans), 0o600)
			_ = os.WriteFile(filepath.Join(dir, "out", id+".st"), []byte("rc="+strconv.Itoa(code)+"\n"), 0o600)
		}
	}()
	return dir
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestGetWritesRequestAndReadsAnswer(t *testing.T) {
	var got string
	dir := spool(t, func(req string, _ []byte) (int, string) { got = req; return 0, "hello" })
	b, err := Client{Dir: dir, Poll: time.Millisecond}.Do(ctx(t), Request{Host: "speed.cloudflare.com", Path: "/__down?bytes=10", Max: 100})
	if err != nil || string(b) != "hello" {
		t.Fatalf("got %q, %v", b, err)
	}
	if got != "m=GET\nh=speed.cloudflare.com\np=/__down?bytes=10\nn=100\n" {
		t.Fatalf("request text %q", got)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*", "*"))
	if len(left) != 0 {
		t.Fatalf("spool files left: %v", left)
	}
}

func TestPostBodyIsAFileNotInTheRequest(t *testing.T) {
	var req string
	var body []byte
	dir := spool(t, func(r string, b []byte) (int, string) { req, body = r, b; return 0, "ok" })
	_, err := Client{Dir: dir, Poll: time.Millisecond}.Do(ctx(t), Request{Host: "a.example", Path: "/up", Body: []byte("token=secret"), Max: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(req, "m=POST\n") || strings.Contains(req, "secret") || string(body) != "token=secret" {
		t.Fatalf("req %q body %q", req, body)
	}
}

func TestBrokerCodes(t *testing.T) {
	for code, want := range map[int]error{100: ErrRefused, 101: ErrCut, 102: ErrLate, 4: ErrFetch} {
		dir := spool(t, func(string, []byte) (int, string) { return code, "x" })
		_, err := Client{Dir: dir, Poll: time.Millisecond}.Do(ctx(t), Request{Host: "a.example", Path: "/", Max: 10})
		if !errors.Is(err, want) {
			t.Errorf("code %d: %v, want %v", code, err, want)
		}
	}
}

func TestAnswerCappedAtMax(t *testing.T) {
	dir := spool(t, func(string, []byte) (int, string) { return 0, strings.Repeat("a", 50) })
	b, err := Client{Dir: dir, Poll: time.Millisecond}.Do(ctx(t), Request{Host: "a.example", Path: "/", Max: 10})
	if err != nil || len(b) != 10 {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
}

func TestRefusedBeforeSending(t *testing.T) {
	bad := []Request{
		{Host: "A.example", Path: "/", Max: 1},
		{Host: "a.example:443", Path: "/", Max: 1},
		{Host: "a..example", Path: "/", Max: 1},
		{Host: "", Path: "/", Max: 1},
		{Host: "a.example", Path: "x", Max: 1},
		{Host: "a.example", Path: "/a b", Max: 1},
		{Host: "a.example", Path: "/a\nm=POST", Max: 1},
		{Host: "a.example", Path: "/@", Max: 1},
		{Host: "a.example", Path: "/" + strings.Repeat("a", 1024), Max: 1},
		{Host: "a.example", Path: "/", Max: 0},
		{Host: "a.example", Path: "/", Max: MaxAnswer + 1},
	}
	for _, r := range bad {
		if _, err := (Client{Dir: t.TempDir()}).Do(ctx(t), r); !errors.Is(err, ErrRequest) {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

func TestNoBrokerIsAnErrorNotAWait(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"req", "out"} {
		_ = os.Mkdir(filepath.Join(dir, d), 0o700)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "wake"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := Client{Dir: dir}.Do(ctx(t), Request{Host: "a.example", Path: "/", Max: 1})
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
	left, _ := filepath.Glob(filepath.Join(dir, "req", "*"))
	if len(left) != 0 {
		t.Fatalf("request left: %v", left)
	}
}

func TestNoStatusEndsWithContext(t *testing.T) {
	dir := spool(t, func(string, []byte) (int, string) { time.Sleep(time.Hour); return 0, "" })
	c, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := (Client{Dir: dir, Poll: time.Millisecond}).Do(c, Request{Host: "a.example", Path: "/", Max: 1}); !errors.Is(err, ErrNoAns) {
		t.Fatal(err)
	}
}

func TestBadStatusIgnored(t *testing.T) {
	for _, s := range []string{"", "rc=", "rc=x", "rc=-1", "ok", "rc=1000"} {
		name := filepath.Join(t.TempDir(), "st")
		_ = os.WriteFile(name, []byte(s), 0o600)
		if _, ok := readStatus(name); ok {
			t.Errorf("%q taken", s)
		}
	}
}
