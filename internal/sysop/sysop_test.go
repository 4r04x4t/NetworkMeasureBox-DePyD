package sysop

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// helperDir is the root helper's spool as /etc/init.d/nmb-rcfg makes it, with a fake helper
// that answers every request with rc=code after reading it; the request texts go on got.
func helperDir(t *testing.T, code string) (Client, <-chan string) {
	t.Helper()
	d := t.TempDir()
	for _, sub := range []string{"req", "out"} {
		if err := os.Mkdir(filepath.Join(d, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(d, "wake"), 0o620); err != nil {
		t.Fatal(err)
	}
	w, err := os.OpenFile(filepath.Join(d, "wake"), os.O_RDWR, 0) // the helper's end
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	got := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(w)
		for sc.Scan() {
			id := sc.Text()
			b, _ := os.ReadFile(filepath.Join(d, "req", id))
			got <- string(b)
			_ = os.WriteFile(filepath.Join(d, "out", id), nil, 0o640)
			_ = os.WriteFile(filepath.Join(d, "out", id+".st"), []byte("rc="+code+"\n"), 0o640)
		}
	}()
	return Client{Dir: d, Owner: uint32(os.Getuid())}, got // #nosec G115 -- a uid
}

func goodSig() string {
	return base64.StdEncoding.EncodeToString(append([]byte("Ed"), make([]byte, 72)...))
}

// TestAskAllowList: only a verb of the list with exactly its fields, in order, each checked, is
// sent; the request reaches the helper's spool as its action and fields.
func TestAskAllowList(t *testing.T) {
	c, got := helperDir(t, "0")
	for name, f := range map[string][]Field{
		"no fields":      nil,
		"bad size":       {{"size", "0"}, {"sig", goodSig()}},
		"size too large": {{"size", "8126465"}, {"sig", goodSig()}},
		"size with zero": {{"size", "0100"}, {"sig", goodSig()}},
		"bad sig":        {{"size", "100"}, {"sig", "abc"}},
		"field twice":    {{"size", "100"}, {"size", "100"}},
		"field order":    {{"sig", goodSig()}, {"size", "100"}},
		"unknown field":  {{"size", "100"}, {"cmd", "reboot"}},
		"line in value":  {{"size", "100\nverb=factory"}, {"sig", goodSig()}},
	} {
		if _, err := c.Ask(VerbPrepare, f...); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	if _, err := c.Ask("reboot"); err == nil {
		t.Error("a verb outside the list was sent")
	}
	if _, err := c.Ask(VerbFlash, Field{"size", "1"}); err == nil {
		t.Error("flash with a field was sent")
	}
	id, err := c.Ask(VerbPrepare, Field{"size", "6751037"}, Field{"sig", goodSig()})
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	if want := "a=fw_prepare\nsize=6751037\nsig=" + goodSig() + "\n"; <-got != want {
		t.Fatal("request differs")
	}
	if len(got) != 0 {
		t.Fatal("a refused request reached the helper")
	}
}

// TestAskRefused: a status other than done is an error; without a helper Ask fails.
func TestAskRefused(t *testing.T) {
	c, _ := helperDir(t, "2")
	if _, err := c.Ask(VerbFlash); err != ErrRequest {
		t.Fatalf("refused status: %v", err)
	}
	d := t.TempDir()
	_ = os.Mkdir(filepath.Join(d, "req"), 0o700)
	_ = syscall.Mkfifo(filepath.Join(d, "wake"), 0o620)
	if _, err := (Client{Dir: d}).Ask(VerbCancel); err == nil {
		t.Fatal("no helper, no error")
	}
}

// TestReadStrict: the answer is taken only as the owner's regular file of one link, at most
// AnswerMax bytes, every line of the helper's form.
func TestReadStrict(t *testing.T) {
	c, _ := helperDir(t, "0")
	ans := filepath.Join(c.Dir, "out", "fw")
	good := "id=ab12\nstate=verified\ncode=ok\nsize=6751037\nsha256=" + strings.Repeat("a", 64) + "\nversion=OpenWrt 22.03.7 r20265-f85a79bcb4\nmem_kb=7012\nwhere=ram\n"
	_ = os.WriteFile(ans, []byte(good), 0o644)
	a, err := c.Read()
	if err != nil || a.State != "verified" || a.Size != 6751037 || a.ID != "ab12" || a.MemKB != 7012 || a.Version != "OpenWrt 22.03.7 r20265-f85a79bcb4" {
		t.Fatalf("%+v %v", a, err)
	}
	for name, text := range map[string]string{
		"html in version": strings.Replace(good, "OpenWrt", "<script>", 1),
		"bad sha":         strings.Replace(good, strings.Repeat("a", 64), "zz", 1),
		"unknown key":     good + "cmd=x\n",
		"no state":        "id=ab\n",
		"upper state":     strings.Replace(good, "verified", "Verified", 1),
		"too large":       good + strings.Repeat("version=x\n", 120),
	} {
		_ = os.WriteFile(ans, []byte(text), 0o644)
		if _, err := c.Read(); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	_ = os.WriteFile(ans, []byte(good), 0o644)
	if _, err := (Client{Dir: c.Dir, Owner: c.Owner + 1}).Read(); err == nil {
		t.Error("another owner's answer taken")
	}
	_ = os.Link(ans, filepath.Join(c.Dir, "out", "fw2"))
	if _, err := c.Read(); err == nil {
		t.Error("an answer of two links taken")
	}
	_ = os.Remove(filepath.Join(c.Dir, "out", "fw2"))
	_ = os.Rename(ans, filepath.Join(c.Dir, "out", "real"))
	_ = os.Symlink(filepath.Join(c.Dir, "out", "real"), ans)
	if _, err := c.Read(); err == nil {
		t.Error("a link taken")
	}
}

// TestUpload: the body goes through the FIFO in pieces, exactly size bytes; no reader, a file
// in the FIFO's place and a short body are errors.
func TestUpload(t *testing.T) {
	c, _ := helperDir(t, "0")
	pipe := filepath.Join(c.Dir, "fw.pipe")
	body := bytes.Repeat([]byte("image-"), 50000)
	if err := c.Upload(bytes.NewReader(body), int64(len(body)), func() {}); err == nil {
		t.Fatal("no FIFO, no error")
	}
	_ = syscall.Mkfifo(pipe, 0o600)
	if err := c.Upload(bytes.NewReader(body), int64(len(body)), func() {}); err == nil {
		t.Fatal("no reader, no error")
	}
	got := make(chan []byte)
	go func() {
		f, err := os.Open(pipe) // #nosec G304 -- the test's own FIFO
		if err != nil {
			got <- nil
			return
		}
		b, _ := io.ReadAll(f)
		_ = f.Close()
		got <- b
	}()
	ticks := 0
	var err error
	for range 1000 { // the reader opens its end in its own time
		if err = c.Upload(bytes.NewReader(append(body, "more"...)), int64(len(body)), func() { ticks++ }); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if b := <-got; !bytes.Equal(b, body) || ticks < len(body)/chunk {
		t.Fatalf("read %d of %d bytes, %d ticks", len(b), len(body), ticks)
	}
	_ = os.Remove(pipe)
	_ = os.WriteFile(pipe, nil, 0o600)
	if err := c.Upload(bytes.NewReader(body), 10, func() {}); err == nil {
		t.Fatal("a regular file taken as the FIFO")
	}
}
