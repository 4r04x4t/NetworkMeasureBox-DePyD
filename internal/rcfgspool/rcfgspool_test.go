package rcfgspool

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// spool makes a spool with a FIFO and a fake helper that answers each request with answer and
// the code, after it has read and removed the request; the request texts it saw are sent on got.
func spool(t *testing.T, code string, answer string) (string, <-chan string) {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"req", "out"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fifo := filepath.Join(dir, "wake")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 4)
	ready := make(chan struct{})
	go func() {
		f, err := os.OpenFile(fifo, os.O_RDWR, 0)
		close(ready)
		if err != nil {
			return
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			id := sc.Text()
			req := filepath.Join(dir, "req", id)
			b, _ := os.ReadFile(req)
			_ = os.Remove(req)
			got <- string(b)
			_ = os.WriteFile(filepath.Join(dir, "out", id), []byte(answer), 0o640)
			_ = os.WriteFile(filepath.Join(dir, "out", id+".st"), []byte("rc="+code+"\n"), 0o640)
		}
	}()
	<-ready
	return dir, got
}

func TestAskWritesRequestAndReadsAnswer(t *testing.T) {
	dir, got := spool(t, "0", "wifi_on=1\nlease=1 aa 10.0.0.2 pc\n")
	c := Client{Dir: dir, Poll: 10 * time.Millisecond}
	ans, err := c.Ask(context.Background(), "wifi", []Field{{"on", "1"}, {"ssid", "My Net"}, {"key", "secret-pass"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "a=wifi\non=1\nssid=My Net\nkey=secret-pass\n"; <-got != want {
		t.Fatalf("request text differs, want %q", want)
	}
	if ans.Code != CodeDone || len(ans.Lines) != 2 || ans.Lines[1] != "lease=1 aa 10.0.0.2 pc" {
		t.Fatalf("answer %+v", ans)
	}
	left, _ := os.ReadDir(filepath.Join(dir, "req"))
	if len(left) != 0 {
		t.Fatalf("request files left: %v", left)
	}
}

func TestAskRefusesBeforeWriting(t *testing.T) {
	dir, _ := spool(t, "0", "")
	c := Client{Dir: dir}
	for _, tc := range []struct {
		action string
		fields []Field
	}{
		{"rm", nil},
		{"wifi", []Field{{"ssid", "a\nkey=x"}}},
		{"wifi", []Field{{"ssid", "a\x00"}}},
		{"wifi", []Field{{"a", "show"}}},
		{"wifi", []Field{{"Ssid", "x"}}},
		{"wifi", []Field{{"ssid", "é"}}},
		{"wifi", []Field{{"key", strings.Repeat("k", MaxValue+1)}}},
	} {
		if _, err := c.Ask(context.Background(), tc.action, tc.fields); !errors.Is(err, ErrRequest) {
			t.Fatalf("%q %q: err %v, want ErrRequest", tc.action, tc.fields, err)
		}
	}
	left, _ := os.ReadDir(filepath.Join(dir, "req"))
	if len(left) != 0 {
		t.Fatalf("a refused request wrote %v", left)
	}
}

func TestAskWithoutHelper(t *testing.T) {
	c := Client{Dir: t.TempDir()}
	if _, err := c.Ask(context.Background(), "show", nil); err == nil {
		t.Fatal("no spool: want an error")
	}
}

func TestAskTimesOut(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"req", "out"} {
		_ = os.Mkdir(filepath.Join(dir, d), 0o700)
	}
	fifo := filepath.Join(dir, "wake")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenFile(fifo, os.O_RDWR, 0) // a reader that never answers
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := (Client{Dir: dir, Poll: 10 * time.Millisecond}).Ask(ctx, "show", nil); !errors.Is(err, ErrNoAns) {
		t.Fatalf("err %v, want ErrNoAns", err)
	}
	left, _ := os.ReadDir(filepath.Join(dir, "req"))
	if len(left) != 0 {
		t.Fatalf("request file left after the time out: %v", left)
	}
}
