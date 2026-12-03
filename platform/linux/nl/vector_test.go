package nl

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/platform"
)

// answerVectors is the vector file of nl.Conn.Execute.
const answerVectors = "../../../spec/vectors/platform/nl-answer.json"

type answerFile struct {
	Op      string         `json:"op"`
	Vectors []answerVector `json:"vectors"`
}

type answerVector struct {
	ID    string `json:"id"`
	Input struct {
		Request   string `json:"request"`
		Datagrams []struct {
			Hex        string `json:"hex"`
			Sender     uint32 `json:"sender"`
			NotNetlink bool   `json:"not_netlink"`
			Cut        bool   `json:"cut"`
			PeekLen    int    `json:"peek_len"`
		} `json:"datagrams"`
	} `json:"input"`
	Expect struct {
		Output *answerOut `json:"output"`
		Error  *struct {
			Code   string `json:"code"`
			Errno  string `json:"errno"`
			Reason string `json:"reason"`
		} `json:"error"`
	} `json:"expect"`
}

type answerOut struct {
	Types  []uint16 `json:"types"`
	Forged uint64   `json:"forged"`
	Stray  uint64   `json:"stray"`
}

func loadAnswerVectors(t *testing.T) []answerVector {
	t.Helper()
	b, err := os.ReadFile(filepath.FromSlash(answerVectors))
	if err != nil {
		t.Fatal(err)
	}
	var f answerFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if f.Op != "nl_answer" || len(f.Vectors) == 0 {
		t.Fatalf("vector file: op %q, %d vectors", f.Op, len(f.Vectors))
	}
	return f.Vectors
}

// runAnswer plays one vector through Execute on the fake socket.
func runAnswer(t *testing.T, v answerVector) (answerOut, error) {
	t.Helper()
	var q []datagram
	for _, d := range v.Input.Datagrams {
		b, err := hex.DecodeString(d.Hex)
		if err != nil {
			t.Fatalf("%s: %v", v.ID, err)
		}
		q = append(q, datagram{data: b, sender: d.Sender, notNetlink: d.NotNetlink, cut: d.Cut, fullLenPeek: d.PeekLen})
	}
	c, _ := fakeConn(binary.LittleEndian, q...)
	m := Message{Header: Header{Type: unix.RTM_NEWLINK}}
	if v.Input.Request == "dump" {
		m = Message{Header: Header{Type: unix.RTM_GETLINK, Flags: FlagDump}, Data: make([]byte, 16)}
	}
	msgs, err := c.Execute(context.Background(), "vector", m)
	out := answerOut{Types: []uint16{}, Forged: c.Stats().Forged, Stray: c.Stats().Stray}
	for _, m := range msgs {
		out.Types = append(out.Types, m.Type)
	}
	return out, err
}

// T-N01-05 (nl part), O-F04-457, N01-R10: every vector of spec/vectors/platform/nl-answer.json
// (net/nl-forged-sender, nl-wrong-seq, nl-truncated, nl-extack, nl-dump-intr and more).
func TestNlAnswerVectors(t *testing.T) {
	for _, v := range loadAnswerVectors(t) {
		out, err := runAnswer(t, v)
		if e := v.Expect.Error; e != nil {
			var pe *platform.Error
			if !errors.As(err, &pe) {
				t.Errorf("%s: want error %s, got %v (output %+v)", v.ID, e.Code, err, out)
				continue
			}
			if pe.Code != e.Code || (e.Errno != "" && pe.Errno != e.Errno) || (e.Reason != "" && pe.Reason != e.Reason) {
				t.Errorf("%s: got code %s errno %s reason %q, want %s %s %q", v.ID, pe.Code, pe.Errno, pe.Reason, e.Code, e.Errno, e.Reason)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", v.ID, err)
			continue
		}
		if !reflect.DeepEqual(&out, v.Expect.Output) {
			t.Errorf("%s: got %+v, want %+v", v.ID, out, *v.Expect.Output)
		}
	}
}
