package lite

import (
	"bytes"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Package RTUI2 in the server: the firmware upload is streamed to the daemon (never read into
// the request), only with the octet type, a length up to MaxUpload, a session and its own
// Origin; the system forms take their fixed fields only.

// fakeUploader is fakeActions that also takes an upload; it keeps the bytes it read.
type fakeUploader struct {
	*fakeActions
	mu    sync.Mutex
	got   []byte
	ticks int
	size  int64
	ups   int
}

func (f *fakeUploader) Upload(r UploadRequest) ActionAnswer {
	var buf bytes.Buffer
	piece := make([]byte, 1000)
	for {
		n, err := r.Body.Read(piece)
		buf.Write(piece[:n])
		if n > 0 {
			r.Tick()
		}
		if err != nil {
			break
		}
	}
	f.mu.Lock()
	f.got, f.size, f.ups = buf.Bytes(), r.Size, f.ups+1
	f.ticks++
	f.mu.Unlock()
	return ActionAnswer{Body: map[string]int{"ok": 1}}
}

func uploadHead(origin, ctype string, token string) string {
	h := "POST /api/system/firmware/upload HTTP/1.1\r\nHost: " + ownHost + "\r\nContent-Type: " + ctype
	if token != "" {
		h += "\r\n" + cookie(token)
	}
	if origin != "" {
		h += "\r\nOrigin: " + origin
	}
	return h
}

func TestUploadRoute(t *testing.T) {
	fa, act := newFakeAuth(), &fakeActions{answer: ActionAnswer{Body: map[string]int{"ok": 1}}}
	up := &fakeUploader{fakeActions: act}
	b := newBed(t, func(c *Config) { c.Auth, c.Actions = fa, up })
	image := strings.Repeat("0123456789abcdef", 4096) // 64 KiB: more than the reader's buffer
	if r := b.do(uploadHead(ownOrigin, typeOctets, goodToken), image); r.status != 200 {
		t.Fatalf("upload: %d %s", r.status, r.body)
	}
	if string(up.got) != image || up.size != int64(len(image)) {
		t.Fatalf("the daemon read %d of %d bytes (size %d)", len(up.got), len(image), up.size)
	}
	for name, c := range map[string]struct {
		head, body string
		want       int
	}{
		"the form's type":    {uploadHead(ownOrigin, typeForm, goodToken), "abc", 400},
		"no Origin":          {uploadHead("", typeOctets, goodToken), "abc", 403},
		"another Origin":     {uploadHead("http://evil.example", typeOctets, goodToken), "abc", 403},
		"no session":         {uploadHead(ownOrigin, typeOctets, ""), "abc", 401},
		"over MaxUpload":     {uploadHead(ownOrigin, typeOctets, goodToken) + "\r\nContent-Length: " + strconv.Itoa(MaxUpload+1), "", 431},
		"nine digits":        {uploadHead(ownOrigin, typeOctets, goodToken) + "\r\nContent-Length: 100000000", "", 431},
		"no body":            {uploadHead(ownOrigin, typeOctets, goodToken) + "\r\nContent-Length: 0", "", 400},
		"chunked":            {uploadHead(ownOrigin, typeOctets, goodToken) + "\r\nTransfer-Encoding: chunked", "", 400},
		"a GET of the route": {"GET /api/system/firmware/upload HTTP/1.1\r\nHost: " + ownHost + "\r\n" + cookie(goodToken), "", 405},
	} {
		if r := b.do(c.head, c.body); r.status != c.want {
			t.Errorf("%s: %d, want %d", name, r.status, c.want)
		}
	}
	if up.ups != 1 {
		t.Fatalf("%d uploads reached the daemon, want 1", up.ups)
	}
	// a server whose actions take no upload answers 404
	plain := newBed(t, func(c *Config) { c.Auth, c.Actions = newFakeAuth(), act })
	if r := plain.do(uploadHead(ownOrigin, typeOctets, goodToken), "abc"); r.status != 404 {
		t.Fatalf("no uploader: %d", r.status)
	}
}

// TestSystemFormFields: the prepare form takes size and sig, the factory reset word, the flash
// the password alone; any other field is 400 before the daemon.
func TestSystemFormFields(t *testing.T) {
	b, _, act := actionBed(t)
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/api/system/firmware/prepare", "password=pw-1&size=100&sig=abc", 200},
		{"/api/system/firmware/prepare", "password=pw-1&word=RESET", 400},
		{"/api/system/firmware/flash", "password=pw-1", 200},
		{"/api/system/firmware/flash", "password=pw-1&size=1", 400},
		{"/api/system/factory-reset", "password=pw-1&word=RESET", 200},
		{"/api/system/factory-reset", "word=RESET", 400},
		{"/api/system/factory-reset", "password=pw-1&sig=x", 400},
	} {
		if r := b.do(post(c.path, ownOrigin), c.body); r.status != c.want {
			t.Errorf("%s %q: %d, want %d", c.path, c.body, r.status, c.want)
		}
	}
	if got := strings.Join(act.called(), ","); got != "prepare,flash,factory" {
		t.Fatalf("actions %s", got)
	}
}
