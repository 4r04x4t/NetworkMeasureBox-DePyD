//go:build (amd64 || arm64 || arm) && !router

// Under -race (the race detector's own system calls are not the product's) and with cgo (a C
// thread of the cgo resolver starts with glibc's rseq and writev, which the filter refuses; the
// product is built with CGO_ENABLED=0, tools/lib.sh) the test reports not-product-build.

package general

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/nmbdlink"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tgapi"
	"nmb/internal/clock"
	"nmb/internal/sandbox"
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// noFilterLine is what the child prints where the filter cannot be installed.
const noFilterLine = "bot child: no seccomp here"

// TestSeccompBot (S-11g): under the general build's filter (the one nmb-bot --daemon installs)
// the whole daemon runs: HTTPS to a fake Telegram on the loopback (TLS handshake, long poll,
// sendMessage), nmbd's control socket (status.get, speed.results), and a stop. A call the
// filter refuses fails the child.
func TestSeccompBot(t *testing.T) {
	needProductBuild(t)
	res := host.ReExec(t, "bot-filter", botChild)
	if host.InChild() {
		return
	}
	out := string(res.Stdout)
	if strings.Contains(out, noFilterLine) {
		if runtime.GOARCH == "amd64" {
			t.Fatalf("the filter could not be installed on amd64:\n%s", out)
		}
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonModuleNotLoaded, "no seccomp for "+runtime.GOARCH+" here")
	}
	if res.Err != nil || res.ExitCode != 0 || !strings.Contains(out, "bot under filter ok") {
		t.Fatalf("child rc %d %v\n%s\n%s", res.ExitCode, res.Err, res.Stdout, res.Stderr)
	}
}

func botChild(t testing.TB) {
	clk := clock.New(nmbdlink.NewBootSource(), nil)
	run, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	n, err := bottest.StartNmbdWith(clk, run, map[string]any{"line": "up", "clock_synced": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	f := bottest.StartAPITLS(bottest.Token())
	defer f.Close()
	langs := childLangs(t)
	st := sandbox.Install(sandbox.On)
	if st.State() == sandbox.Unsupported {
		fmt.Printf("%s (state %s)\n", noFilterLine, st.State())
		return
	}
	if _, err := sandbox.Require(st); err != nil {
		t.Fatalf("Install(On): state %s, %v", st.State(), err)
	}
	set, why := secret.Parse([]byte(bottest.SecretFile("chat_ids = 4242")))
	if why != "" {
		t.Fatal(why)
	}
	var out bytes.Buffer
	stop := make(chan os.Signal, 1)
	d := Deps{Clock: clk, API: tgapi.NewAt(clk, f.Server.URL, f.Server.Client(), set.Token, "test"), Nmbd: nmbdLinkOf(clk, n), Settings: set,
		Log: bot.NewLogger(&lockedBuf{b: &out}, clk, 1), Stop: stop, Pace: DefaultPace(), Location: time.UTC,
		Languages: langs}
	code := make(chan int, 1)
	go func() { code <- Run(d) }()
	f.Queue(childUpdates())
	wait, cancel := clk.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	f.Wait(wait, func() bool { return len(f.Sent()) >= 4 })
	stop <- syscall.SIGTERM
	sent := f.Sent()
	if c := <-code; c != 0 || len(sent) != 4 || !strings.Contains(sent[0].Text, "Line: up") || !strings.Contains(sent[2].Text, "Deutsch") ||
		!strings.Contains(sent[3].Text, "keine Minute") { // /ping in the chat's new language
		t.Fatalf("exit %d, sent %+v, log %s", c, sent, out.String())
	}
	if l, ok := langs.Get(4242); !ok || l != "de" {
		t.Fatalf("language not kept under the filter: %q", l)
	}
	if methods, _ := f.Requests(); !slices.Contains(methods, "answerCallbackQuery") {
		t.Fatalf("press not answered: %v", methods)
	}
	fmt.Println("bot under filter ok")
}

// childLangs is the chat language file under the layout's state root, owned by the test's user.
func childLangs(t testing.TB) *LangFile {
	stateRoot, err := host.Layout(t).Dir(host.RootState)
	if err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	if err := os.Mkdir(filepath.Join(stateRoot, "nmb-bot"), 0o700); err != nil {
		t.Fatal(err)
	}
	langs := &LangFile{Root: stateRoot, RootRule: statefile.DirRule{UID: me, GID: statefile.AnyGroup}, Name: "nmb-bot",
		Rule: statefile.DirRule{UID: me, GID: statefile.AnyGroup, Mode: 0o700},
		File: statefile.FileRule{UID: me, GID: statefile.AnyGroup, Mode: 0o600}, Owners: []int64{4242}}
	langs.Load()
	return langs
}

// childUpdates are the owner's /status, /results, /lang de and a press of the ping button.
func childUpdates() string {
	date := strconv.FormatInt(bottest.APIDate().Unix(), 10)
	return `[{"update_id":1,"message":{"message_id":1,"date":` + date + `,"chat":{"id":4242,"type":"private"},"from":{"id":4242},"text":"/status"}},` +
		`{"update_id":2,"message":{"message_id":2,"date":` + date + `,"chat":{"id":4242,"type":"private"},"from":{"id":4242},"text":"/results"}},` +
		`{"update_id":3,"message":{"message_id":3,"date":` + date + `,"chat":{"id":4242,"type":"private"},"from":{"id":4242},"text":"/lang de"}},` +
		`{"update_id":4,"callback_query":{"id":"9","from":{"id":4242},"data":"/ping","message":{"message_id":3,"chat":{"id":4242,"type":"private"}}}}]`
}

// nmbdLinkOf is the bot's link to the fake nmbd's folder.
func nmbdLinkOf(clk clock.Clock, n *bottest.FakeNmbd) nmbdctl.Link {
	return nmbdctl.Link{Clock: clk, Folder: nmbdlink.Folder{Root: n.Root, RootRule: statefile.DirRule{UID: n.UID, GID: statefile.AnyGroup},
		Name: n.Name, Rule: statefile.DirRule{UID: n.UID, GID: statefile.AnyGroup, Mode: 0o750}}}
}
