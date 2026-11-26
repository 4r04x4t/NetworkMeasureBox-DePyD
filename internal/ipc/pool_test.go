package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// RT-1043b6: a frame reader back from the pool reads only its new connection: a frame the
// earlier connection had sent but nobody read, and its line buffer, are gone.
func TestPooledReaderReadsOnlyItsConnection(t *testing.T) {
	var rp readerPool
	fr := rp.get(strings.NewReader("{\"a\":1}\n{\"left\":\"behind\"}\n"))
	if line, err := fr.next(DefaultMaxFrame); err != nil || string(line) != "{\"a\":1}\n" {
		t.Fatalf("first frame %q, %v", line, err)
	}
	rp.put(fr)
	again := rp.get(strings.NewReader("{\"b\":2}\n"))
	line, err := again.next(DefaultMaxFrame)
	if err != nil || string(line) != "{\"b\":2}\n" {
		t.Fatalf("frame of the new connection %q, %v", line, err)
	}
	if _, err := again.next(DefaultMaxFrame); !errors.Is(err, io.EOF) {
		t.Fatalf("after the new connection's only frame: %v, want EOF", err)
	}
}

// RT-1043b6 (m1 of the check): a reader that took a frame larger than readBufBytes does not keep
// that buffer in the pool; one that took a small frame keeps its small buffer.
func TestPooledReaderDropsLargeBuffer(t *testing.T) {
	var rp readerPool
	big := append(bytes.Repeat([]byte("x"), readBufBytes+1), '\n')
	fr := rp.get(bytes.NewReader(big))
	if line, err := fr.next(MaxFrameLimit); err != nil || len(line) != len(big) {
		t.Fatalf("large frame: %d bytes, %v", len(line), err)
	}
	rp.put(fr)
	if cap(fr.buf) != 0 {
		t.Fatalf("the pooled reader keeps a buffer of %d bytes after a %d-byte frame", cap(fr.buf), len(big))
	}
	small := rp.get(strings.NewReader("{\"a\":1}\n"))
	if _, err := small.next(DefaultMaxFrame); err != nil {
		t.Fatal(err)
	}
	rp.put(small)
	if cap(small.buf) == 0 || cap(small.buf) > maxPooledBuf {
		t.Fatalf("a reader of a small frame keeps %d bytes, want 1..%d", cap(small.buf), maxPooledBuf)
	}
}

// streamFrame and churnFrame are the frames of TestStreamArgsOutliveTheirReader. The churn
// frame must be shorter than the stream frame: a reader's line buffer is then overwritten in
// place (a longer frame would grow it into a new array and leave the old bytes alone), so args
// that aliased the buffer would change.
func streamFrame(i int) (frame, args string) {
	args = fmt.Sprintf(`{"tok":"STREAM-%d-%s"}`, i, strings.Repeat("s", 40))
	return `{"v":1,"id":1,"verb":"status.watch","args":` + args + "}\n", args
}

const churnFrame = `{"v":1,"id":1,"verb":"status.get","args":{"tok":"XXXXXXXXXXXXXXXXXXXXXXXXXXXXXX"}}` + "\n"

// RT-1043b6 (M1 of the check): request args are a copy, never a slice of the reader's buffer. A
// stream handler holds its args after its client closed, its connection's serve returned and its
// reader went back to the pool; 200 other connections then reuse the pooled readers; the args
// are unchanged.
// One P, so that a reader put on it is the one the next connection gets.
func TestStreamArgsOutliveTheirReader(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	const streams = 3
	if f, _ := streamFrame(0); len(churnFrame) >= len(f) {
		t.Fatalf("the churn frame (%d bytes) must be shorter than the stream frame (%d)", len(churnFrame), len(f))
	}
	got := make(chan string, streams)
	release := make(chan struct{})
	watch := Verb{Spec: Spec{Name: "status.watch", Callers: anyComponent(), Stream: true},
		HandleStream: func(ctx context.Context, r *Request, s *Stream) error {
			if err := s.Open(nil); err != nil {
				return err
			}
			<-release // not ctx: the handler must outlive its connection, whose client closes
			got <- string(r.Args)
			return nil
		}}
	b := newBed(t, []string{"netd"}, watch, echo("status.get", anyComponent()))
	stop := context.AfterFunc(b.ctx, func() { close(release) }) // a hung test ends at the real deadline
	want := map[string]bool{}
	for i := 0; i < streams; i++ {
		rw := b.raw()
		f, args := streamFrame(i)
		want[args] = true
		rw.send(f)
		if l := rw.line(); !strings.Contains(l, `"ok":true`) {
			t.Fatalf("stream %d did not open: %q", i, l)
		}
		_ = rw.c.Close() // serve returns and its reader goes back to the pool
	}
	for i := 0; i < 200; i++ {
		rw := b.raw()
		rw.send(churnFrame)
		if l := rw.line(); !strings.Contains(l, `"ok":true`) {
			t.Fatalf("churn call %d: %q", i, l)
		}
		_ = rw.c.Close()
	}
	if stop() {
		close(release)
	}
	for i := 0; i < streams; i++ {
		if s := <-got; !want[s] {
			t.Errorf("a stream's args changed to %q", s)
		}
	}
}

// crossTalkWorkers and crossTalkRounds: concurrent clients, each making this many connections.
const (
	crossTalkWorkers = 8
	crossTalkRounds  = 60
)

// RT-1043b6 (M1 of the check): many concurrent connections through the pooled readers, each in
// one of five ways (pipelined frames, one byte at a time, frames then a partial frame, an
// oversized line, a partial frame only). Every answer carries its own connection's id and token;
// no byte of another connection, and nothing of a partial or refused frame, comes back.
func TestPooledReadersNoCrossTalk(t *testing.T) {
	b := newBed(t, []string{"netd"}, echo("status.get", anyComponent()))
	var wg sync.WaitGroup
	errs := make(chan string, crossTalkWorkers*crossTalkRounds*4)
	for w := 0; w < crossTalkWorkers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for r := 0; r < crossTalkRounds; r++ {
				crossTalkRound(b, fmt.Sprintf("w%d-r%d", w, r), (w+r)%5, errs)
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	n := 0
	for e := range errs {
		if n < 20 {
			t.Error(e)
		}
		n++
	}
	if n > 0 {
		t.Errorf("%d faults", n)
	}
}

// crossTalkRound is one connection of TestPooledReadersNoCrossTalk in the given mode.
func crossTalkRound(b *bed, tok string, mode int, errs chan<- string) {
	c, err := b.dir.DialUnix(SocketName, me())
	if err != nil {
		errs <- "dial: " + err.Error()
		return
	}
	stop := context.AfterFunc(b.ctx, func() { _ = c.Close() }) // a hung read ends at the real deadline
	defer stop()
	defer func() { _ = c.Close() }()
	var frames strings.Builder
	for i := 1; i <= 3; i++ {
		fmt.Fprintf(&frames, `{"v":1,"id":%d,"verb":"status.get","args":{"tok":"%s-%d"}}`+"\n", i, tok, i)
	}
	switch mode {
	case 0:
		_, _ = c.Write([]byte(frames.String()))
	case 1:
		for _, ch := range []byte(frames.String()) {
			_, _ = c.Write([]byte{ch})
		}
	case 2:
		_, _ = c.Write([]byte(frames.String() + `{"v":1,"id":9,"verb":"status.get","args":{"tok":"LEFT-` + tok))
	case 3:
		_, _ = c.Write([]byte(`{"v":1,"id":7,"verb":"status.get","args":{"tok":"` + strings.Repeat("Z", DefaultMaxFrame+10)))
	case 4:
		_, _ = c.Write([]byte(`{"v":1,"id":5,"verb":"status.get","args":{"tok":"PART-` + tok))
	}
	if mode >= 2 {
		_ = c.CloseWrite()
	}
	lines := readAnswers(c, mode <= 1)
	if len(lines) == 1 && strings.Contains(lines[0], `"busy"`) {
		return
	}
	checkAnswers(tok, mode, lines, errs)
}

// readAnswers reads answer lines until the server closes, or until three when three is set.
func readAnswers(c io.Reader, three bool) []string {
	var buf []byte
	tmp := make([]byte, 4096)
	for {
		n, err := c.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil || three && bytes.Count(buf, []byte("\n")) >= 3 {
			break
		}
	}
	if len(buf) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(buf), "\n"), "\n")
}

// checkAnswers applies the rules of TestPooledReadersNoCrossTalk to one connection's answers.
func checkAnswers(tok string, mode int, lines []string, errs chan<- string) {
	ok := 0
	for _, l := range lines {
		var a struct {
			ID     int64 `json:"id"`
			OK     bool  `json:"ok"`
			Result struct {
				Tok string `json:"tok"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(l), &a); err != nil {
			errs <- fmt.Sprintf("%s mode %d: bad line %q", tok, mode, l)
			continue
		}
		if strings.Contains(l, "LEFT") || strings.Contains(l, "PART") || strings.Contains(l, "ZZZ") {
			errs <- fmt.Sprintf("%s mode %d: bytes of a partial or refused frame came back: %q", tok, mode, l)
		}
		if a.OK {
			ok++
			if a.Result.Tok != fmt.Sprintf("%s-%d", tok, a.ID) {
				errs <- fmt.Sprintf("%s mode %d: answer of another frame: %q", tok, mode, l)
			}
		}
	}
	switch {
	case mode <= 2 && ok != 3:
		errs <- fmt.Sprintf("%s mode %d: %d ok answers: %q", tok, mode, ok, lines)
	case mode == 3 && (len(lines) != 1 || !strings.Contains(lines[0], "frame_limit")):
		errs <- fmt.Sprintf("%s mode 3: %q", tok, lines)
	case mode == 4 && len(lines) != 0:
		errs <- fmt.Sprintf("%s mode 4: %q", tok, lines)
	}
}
