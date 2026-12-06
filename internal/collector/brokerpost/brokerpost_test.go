package brokerpost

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

	"nmb/internal/collector/wire"
	"nmb/internal/fetchspool"
)

// fakeBroker answers each request with "rc=0" and records the request and body files.
func fakeBroker(t *testing.T) (dir string, got chan [2]string) {
	t.Helper()
	dir = t.TempDir()
	for _, d := range []string{"req", "out"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	wake := filepath.Join(dir, "wake")
	if err := syscall.Mkfifo(wake, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	f, err := root.OpenFile("wake", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	got = make(chan [2]string, 4)
	go func() {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			id := sc.Text()
			req, _ := root.ReadFile(filepath.Join("req", id))
			st, _ := root.Stat(filepath.Join("req", id+".b"))
			body, _ := root.ReadFile(filepath.Join("req", id+".b"))
			mode := ""
			if st != nil {
				mode = st.Mode().Perm().String()
			}
			got <- [2]string{string(req), mode + "|" + string(body)}
			_ = root.WriteFile(filepath.Join("out", id), []byte(`{"ok": true}`), 0o600)
			_ = root.WriteFile(filepath.Join("out", id+".st"), []byte("rc=0\n"), 0o600)
		}
	}()
	return dir, got
}

// TestPostTokenOnlyInTheBodyFile: the token is the 0600 body file's first line and never in
// the request file; the collector's reader takes it back out.
func TestPostTokenOnlyInTheBodyFile(t *testing.T) {
	dir, got := fakeBroker(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ans, err := Post(ctx, fetchspool.Client{Dir: dir, Poll: time.Millisecond}, "col.example", PathIngest, "nmbc_secret", []byte(`{"protocol": 1}`))
	if err != nil || string(ans) != `{"ok": true}` {
		t.Fatalf("%q %v", ans, err)
	}
	g := <-got
	if strings.Contains(g[0], "nmbc_secret") || !strings.HasPrefix(g[0], "m=POST\nh=col.example\np=/api/ingest\n") {
		t.Fatalf("request file %q", g[0])
	}
	mode, body, _ := strings.Cut(g[1], "|")
	if mode != "-rw-------" {
		t.Fatalf("body file mode %s", mode)
	}
	r := strings.NewReader(body)
	tok, _, ok := wire.ReadBodyToken(r, maxToken)
	if !ok || tok != "nmbc_secret" || r.Len() != len(`{"protocol": 1}`) {
		t.Fatalf("body %q", body)
	}
}

func TestPostRefusesBadToken(t *testing.T) {
	for _, tok := range []string{"", "a\nb", "a b", strings.Repeat("a", maxToken+1)} {
		if _, err := Post(context.Background(), fetchspool.Client{Dir: t.TempDir()}, "c.example", PathPoll, tok, []byte("{}")); !errors.Is(err, ErrToken) {
			t.Errorf("%q: %v", tok, err)
		}
	}
}
