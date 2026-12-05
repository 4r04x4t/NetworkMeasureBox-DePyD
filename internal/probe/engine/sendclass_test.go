package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The vectors of spec/vectors/probe/send-classify.json (brief M-01 3.5 as changed by FIX-eperm,
// KF-0510): the outcome of one send by its errno. EPERM (a send the router itself refused) is
// lost_unsendable like ENETUNREACH; the local faults stay not_measured.
func TestSendClassifyVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "vectors", "probe", "send-classify.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vf struct {
		Area, Op string
		Vectors  []struct {
			ID     string
			Input  struct{ Errno string }
			Expect struct {
				Output struct{ Outcome string }
			}
		}
	}
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "probe" || vf.Op != "send_classify" || len(vf.Vectors) < 14 {
		t.Fatalf("vector file: %v", err)
	}
	names := map[string]syscall.Errno{"ebadf": syscall.EBADF}
	for _, e := range []syscall.Errno{syscall.EPERM, syscall.EACCES, syscall.EINVAL, syscall.EMSGSIZE, syscall.ENOBUFS,
		syscall.EAGAIN, syscall.ENOMEM, syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ENETDOWN, syscall.EHOSTDOWN,
		syscall.ENODEV, syscall.EADDRNOTAVAIL} {
		names[errnoCode(e)] = e
	}
	outcomes := map[sendOutcome]string{sentOK: "sent", unsendable: "lost_unsendable", notMeasured: "not_measured"}
	for _, v := range vf.Vectors {
		var err error
		if v.Input.Errno != "" {
			e, ok := names[v.Input.Errno]
			if !ok {
				t.Fatalf("%s: unknown errno %q", v.ID, v.Input.Errno)
			}
			// wrapped, as the socket layer returns it
			err = fmt.Errorf("sendto: %w", errors.Join(e))
		}
		if got := outcomes[classify(err)]; got != v.Expect.Output.Outcome {
			t.Errorf("%s: %s, want %s", v.ID, got, v.Expect.Output.Outcome)
		}
	}
}
