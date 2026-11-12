//go:build race && amd64

package golden

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// T-P0-1 (REQ-WP-0049, "pass in its gate"): a failing gating case makes the test process of its
// package exit non-zero, as in a package's gate. The test re-executes its own binary (no nested
// go build) and is built only into run A (race, amd64), so it never re-executes a binary under
// qemu-user in runs C-F.

const (
	p0DirEnv  = "NMB_P0_DIR"
	p0GateEnv = "NMB_P0_GATE"
)

func init() { goldenfile.Register("plant", p0Adapter{}) }

// p0Adapter: call "calc" answers {"n": 5} for every input; call "parse" is not implemented; an
// exchange is answered by the toy echo protocol.
type p0Adapter struct{}

func (p0Adapter) Accepts() (kinds, calls []string) {
	return []string{goldenfile.KindCall, goldenfile.KindExchange}, []string{"calc", "parse"}
}

func (p0Adapter) Run(in goldenfile.Input) (goldenfile.Output, error) {
	switch {
	case in.Kind == goldenfile.KindExchange:
		return echoExchange{}.Run(in)
	case in.Call == "calc":
		return goldenfile.Output{Kind: goldenfile.EncJSON, Value: map[string]any{"n": 5}}, nil
	}
	return goldenfile.Output{}, goldenfile.ErrNotImplemented
}

// asExchange turns the planted case into a reviewed exchange case of group plant whose recording
// answers "hi" with fromBox; expected is the recording, or wantFromBox under python_wrong.
func asExchange(p *plant, c *goldenfile.Case, fromBox, wantFromBox string) {
	e := p.exchangeCase("one", recording(fromBox))
	e.ID, e.Group = c.ID, c.Group
	if wantFromBox != fromBox {
		e.Review.Verdict, e.Review.KF = goldenfile.VerdictPythonWrong, []string{"KF-0901"}
		e.Expected.Frames = recording(wantFromBox)
	}
	*c = *e
}

// TestP0Helper is the re-executed side: it runs the planted group's cases like a component's
// TestGolden. Without the environment variable it does nothing.
func TestP0Helper(t *testing.T) {
	dir := os.Getenv(p0DirEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	s, err := goldenfile.NewSuite(goldenfile.Config{
		Golden: filepath.Join(dir, "golden"), Register: filepath.Join(dir, "KNOWN_PYTHON_FAULTS.md"),
		Brief: filepath.Join(dir, "brief.md"), GatePackage: os.Getenv(p0GateEnv),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.RunCases(t, "plant")
}

func TestGatingCaseFailsPackage(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	scenarios := []struct {
		name     string
		setup    func(*plant, *goldenfile.Case)
		gate     string
		wantFail bool
	}{
		{"gating case that differs", func(*plant, *goldenfile.Case) {}, "", true},
		{"gating case without a native result", func(_ *plant, c *goldenfile.Case) { c.Input.Call = "parse" }, "", true},
		{"open case that differs", func(_ *plant, c *goldenfile.Case) {
			c.Review.Verdict, c.Review.Note = goldenfile.VerdictOpen, "planted open case"
		}, "", false},
		{"gating case that matches", func(_ *plant, c *goldenfile.Case) { c.Expected.Output = map[string]any{"n": 5} }, "", false},
		{"gating exchange case that matches", func(p *plant, c *goldenfile.Case) { asExchange(p, c, "6869", "6869") }, "", false},
		{"gating exchange case that differs", func(p *plant, c *goldenfile.Case) { asExchange(p, c, "6869", "686a") }, "", true},
		{"stale case, unrelated gate", func(p *plant, c *goldenfile.Case) {
			c.Expected.Output = map[string]any{"n": 5}
			p.write("KNOWN_PYTHON_FAULTS.md", plantedRegister+newEntry)
		}, "Q-99", false},
		{"stale case, gate of the new entry's package", func(p *plant, c *goldenfile.Case) {
			c.Expected.Output = map[string]any{"n": 5}
			p.write("KNOWN_PYTHON_FAULTS.md", plantedRegister+newEntry)
		}, "W-94", true},
	}
	for _, sc := range scenarios {
		p := newPlant(t)
		c := p.baseCase("one")
		sc.setup(p, c)
		p.put(c)
		cmd := exec.Command(bin, "-test.run=^TestP0Helper$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), p0DirEnv+"="+p.dir, p0GateEnv+"="+sc.gate)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		failed := errors.As(err, &exit)
		if err != nil && !failed {
			t.Fatalf("%s: %v", sc.name, err)
		}
		if failed != sc.wantFail || !strings.Contains(string(out), "TestP0Helper") {
			t.Errorf("%s: helper failed=%v, want %v; output:\n%s", sc.name, failed, sc.wantFail, out)
		}
	}
}
