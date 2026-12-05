package routerd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/status"
	"nmb/internal/testbed/tier"
)

// verbFolders are the packages whose verbs the daemon's server can carry: this one, the status
// record's, the runner's and the result store's.
func verbFolders() []string { return []string{".", "../status", "../speed/runner", "../speedstore"} }

// verbNames reads every verb name the sources of verbFolders declare (a constant named Verb...
// with a text of the form word.word). A verb added later is in the list without a change here.
func verbNames(t *testing.T) []string {
	t.Helper()
	decl := regexp.MustCompile(`\bVerb[A-Za-z0-9]*\s*=\s*"([a-z]+\.[a-z_.]+)"`)
	var names []string
	for _, dir := range verbFolders() {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no sources in %s: %v", dir, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			text, err := os.ReadFile(f) // #nosec G304 -- a source file of this module
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range decl.FindAllSubmatch(text, -1) {
				names = append(names, string(m[1]))
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Attack test 9 of RT-BOT-1 (B-R10, brief D4): a peer whose uid hosts the component bot is
// answered on status.get and refused on every other verb the server's packages declare. The
// test walks the declared verbs, so a new verb is refused for the bot until someone decides.
// It fails when bot is added to the callers of any verb but those of botVerbs in the general
// build (S-11g; botMay).
func TestBotComponentVerbs(t *testing.T) {
	names := verbNames(t)
	for _, must := range []string{status.VerbGet, status.VerbWatch, runner.VerbRun, runner.VerbJob, runner.VerbStop,
		speedstore.VerbResults, VerbOutages} {
		if !slices.Contains(names, must) {
			t.Fatalf("the walk does not find %s: %v", must, names)
		}
	}
	b := runBed(t, confOneServer, &stubEngine{}, time.Hour)
	d := b.deps()
	d.Peers = PeerTable{b.uid: BotComponent}
	done := b.launch(d)
	b.waitCount(lastStartLine, 1)
	dir, err := b.folder().handles()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	for _, verb := range names {
		if botMay(verb) && verb == runner.VerbRun {
			continue // it would start a job; TestOpenToBot checks its callers
		}
		checkBotVerb(t, b, dir, verb)
	}
	// nothing was started or stopped by the walk
	det := b.record().details()
	for member, want := range map[string]any{"speed_state": "idle", "speed_waiting": 0.0, "speed_last_status": nil} {
		if det[member] != want {
			t.Errorf("the walk changed the runner: %s is %v", member, det[member])
		}
	}
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Error("unclean stop")
	}
}

// checkBotVerb: a verb the general build opens to the bot is answered, status.get is answered
// with the component's record, every other verb is refused with no answer.
func checkBotVerb(t *testing.T, b *bed, dir *statefile.Dir, verb string) {
	t.Helper()
	code, raw := callAsBot(t, b, dir, verb)
	t.Logf("%s: code %q, %d answer bytes", verb, code, len(raw))
	if botMay(verb) {
		// the general build opens these to the bot (S-11g)
		if code == ipc.CodeRefused {
			t.Errorf("%s is refused for the bot in the general build", verb)
		}
		return
	}
	if verb == status.VerbGet {
		if rec, err := status.Decode(raw); code != "" || err != nil || rec.Component != Component {
			t.Errorf("status.get was not answered for the bot: code %q, %v", code, err)
		}
		return
	}
	if (code != ipc.CodeRefused && code != ipc.CodeUnknownVerb) || len(raw) != 0 {
		t.Errorf("%s was not refused for the bot: code %q, answer %q", verb, code, raw)
	}
}

// callAsBot calls one verb on the bed's daemon over a connection of its own and returns the
// answer's code ("" for a result) and the result's bytes.
func callAsBot(t *testing.T, b *bed, dir *statefile.Dir, verb string) (ipc.Code, json.RawMessage) {
	t.Helper()
	ctx := tier.RealDeadline(t, hangLimit)
	cl, err := ipc.Dial(ctx, b.clk, ipc.ComponentTarget(dir, b.uid), nil)
	if err != nil {
		t.Fatalf("%s: dial: %v", verb, err)
	}
	defer func() { _ = cl.Close() }()
	var raw json.RawMessage
	if err := cl.Call(ctx, verb, struct{}{}, &raw); err != nil {
		return ipc.CodeOf(err), raw
	}
	return "", raw
}
