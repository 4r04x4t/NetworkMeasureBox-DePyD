package golden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// The suite-level validations of brief section 9 and T-CASE-1, each with a planted case that only
// that rule refuses (verifier F-05a round 2, blocking 4).

// The input kind belongs to the group: group plant has call, text and exchange, not command.
func TestInputKindOfGroup(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("kind")
	c.Input = goldenfile.RawInput{Kind: goldenfile.KindCommand, Command: "calc"}
	p.mustRefuse("a command case in a group without command", c, "is not a kind of group plant")
}

// A case uses only the recording fakes its group lists: group plant lists which, not run or write.
func TestSinksOfGroup(t *testing.T) {
	p := newPlant(t)
	nft := "/usr/sbin/nft"
	c := p.baseCase("which")
	c.Input.Sinks = &goldenfile.Sinks{Which: map[string]*string{"nft": &nft}}
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("a listed fake refused: %v", err)
	}
	c = p.baseCase("run")
	c.Input.Sinks = &goldenfile.Sinks{Answers: []goldenfile.Answer{{Argv: []string{"nft", "-f", "-"}}}}
	p.mustRefuse("answers of a group without run", c, "sink run is not listed")
	c = p.baseCase("write")
	c.Input.Sinks = &goldenfile.Sinks{Writes: []string{"/proc/sys/net/ipv4/ip_forward"}}
	p.mustRefuse("writes of a group without write", c, "sink write is not listed")
}

// A case file of 1 MiB loads; one byte more is refused by its size before it is read.
func TestCaseFileSizeLimit(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("big")
	c.Python.Run.Output = map[string]any{"n": 1, "pad": ""}
	base := len(mustEncode(t, c))
	c.Python.Run.Output = map[string]any{"n": 1, "pad": strings.Repeat("a", goldenfile.MaxFileBytes-base)}
	p.reviewPython(c)
	if data := mustEncode(t, c); len(data) != goldenfile.MaxFileBytes {
		t.Fatalf("planted case of %d bytes, want %d", len(data), goldenfile.MaxFileBytes)
	}
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("a case file of 1 MiB refused: %v", err)
	}
	c.Python.Run.Output = map[string]any{"n": 1, "pad": strings.Repeat("a", goldenfile.MaxFileBytes-base+1)}
	p.reviewPython(c)
	path := p.put(c)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.suite("").Load(path); err == nil || !strings.Contains(err.Error(), "larger than 1 MiB") {
		t.Errorf("a case file above 1 MiB: %v", err)
	}
}

// A case file that is a symbolic link is refused, by Load and by the group listing.
func TestSymlinkedCaseFile(t *testing.T) {
	p := newPlant(t)
	target := p.put(p.baseCase("real"))
	if err := os.Rename(target, filepath.Join(p.dir, "elsewhere.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(p.dir, "elsewhere.json"), target); err != nil {
		t.Fatal(err)
	}
	if _, err := p.suite("").Load(target); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("Load of a symbolic link: %v", err)
	}
	if _, err := p.suite("").LoadGroup("plant"); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("LoadGroup with a symbolic link: %v", err)
	}
	// The listing refuses it by itself, not only through Load.
	if _, err := p.suite("").CaseFiles("plant"); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("CaseFiles with a symbolic link: %v", err)
	}
}
