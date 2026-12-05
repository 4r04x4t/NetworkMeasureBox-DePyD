package routerd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// productFiles parses the non-test files of this package.
func productFiles(t *testing.T) map[string]*ast.File {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = f
	}
	if len(files) < 4 {
		t.Fatalf("only %d product files found: the source tests prove nothing", len(files))
	}
	return files
}

// selects reports whether n is the selector x.name.
func selects(n ast.Node, x, name string) bool {
	sel, ok := n.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == x
}

// stdoutUse is what one product file does with stdout.
type stdoutUse struct {
	reads, sinkWrites int
	bad               []string
}

// visit looks at one node.
func (u *stdoutUse) visit(n ast.Node) bool {
	switch x := n.(type) {
	case *ast.BinaryExpr:
		// a comparison with nil is no use of the writer
		u.reads -= countIf(isStdout(x.X) && x.Op == token.EQL)
	case *ast.SelectorExpr:
		u.reads += countIf(isStdout(x))
		if selects(x, "os", "Stdout") || selects(x, "os", "Stderr") || isPrint(x) {
			u.bad = append(u.bad, "names "+x.Sel.Name)
		}
	case *ast.CallExpr:
		u.sinkWrites += countIf(isOutWrite(x))
		if id, ok := x.Fun.(*ast.Ident); ok && (id.Name == "print" || id.Name == "println") {
			u.bad = append(u.bad, "calls "+id.Name)
		}
	}
	return true
}

// isPrint: fmt.Print*, fmt.Fprint* (not the Sprint family, which writes nowhere).
func isPrint(sel *ast.SelectorExpr) bool {
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == "fmt" && strings.Contains(sel.Sel.Name, "rint") && !strings.HasPrefix(sel.Sel.Name, "S")
}

// B-R06 (KF-0254): one writer. Only the sink (sink.go) writes to stdout: the Stdout of Deps is
// read once (handed to the logger), the sink's writer is used once, and nothing in the package
// names os.Stdout, os.Stderr or a print function.
func TestOnlyTheSinkWritesStdout(t *testing.T) {
	total := stdoutUse{}
	for name, f := range productFiles(t) {
		use := stdoutUse{}
		ast.Inspect(f, use.visit)
		for _, b := range use.bad {
			t.Errorf("%s %s", name, b)
		}
		if use.sinkWrites > 0 && name != "sink.go" {
			t.Errorf("%s writes to the logger's output", name)
		}
		total.reads += use.reads
		total.sinkWrites += use.sinkWrites
	}
	if total.reads != 1 || total.sinkWrites != 1 {
		t.Fatalf("Stdout read %d times, the sink's writer used %d times; want 1 and 1", total.reads, total.sinkWrites)
	}
}

func isStdout(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Stdout"
}

func countIf(b bool) int {
	if b {
		return 1
	}
	return 0
}

// isOutWrite: a call "<x>.out.Write(...)".
func isOutWrite(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Write" {
		return false
	}
	inner, ok := sel.X.(*ast.SelectorExpr)
	return ok && inner.Sel.Name == "out"
}

// B-R07: no goroutine is started in this package without the wrapper that recovers a panic
// (the daemon then writes its fixed panic line and ends with code 70): the one go statement of
// the package is in spawn (sink.go), on a function literal whose first statement is the
// deferred recover. A go statement added anywhere else fails here.
func TestNoBareGoStatement(t *testing.T) {
	found := 0
	for name, f := range productFiles(t) {
		for _, d := range f.Decls {
			found += goStatements(t, name, d)
		}
	}
	if found != 1 {
		t.Fatalf("%d go statements in the package, want the one of spawn", found)
	}
}

// goStatements counts the go statements of one declaration; each must be the one of spawn.
func goStatements(t *testing.T, file string, d ast.Decl) int {
	t.Helper()
	fn, ok := d.(*ast.FuncDecl)
	if !ok || fn.Body == nil {
		return 0
	}
	found := 0
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		g, ok := n.(*ast.GoStmt)
		if !ok {
			return true
		}
		found++
		if file != "sink.go" || fn.Name.Name != "spawn" || fn.Recv != nil || !recoversFirst(g) {
			t.Errorf("%s: func %s starts a goroutine without the recovering wrapper", file, fn.Name.Name)
		}
		return true
	})
	return found
}

// recoversFirst: "go func() { defer func() { ... recover() ... }(); ... }()".
func recoversFirst(g *ast.GoStmt) bool {
	lit, ok := g.Call.Fun.(*ast.FuncLit)
	if !ok || len(lit.Body.List) == 0 {
		return false
	}
	def, ok := lit.Body.List[0].(*ast.DeferStmt)
	if !ok {
		return false
	}
	recovers := false
	ast.Inspect(def, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "recover" {
				recovers = true
			}
		}
		return true
	})
	return recovers
}

// Finding 1, by construction: the daemon's loop and its stop path never write to stdout and
// never wait for it without a bound. Only sink.go names the queue; outside it the logger
// reaches the sink through offer (never waits), finish (bounded by a timer) and room; and
// the one blocking send of the package is in through, which every caller gives a deadline.
// M-01: a send that is a case of a select with a default (measure.go's emit, which the probe's
// engine calls on its own goroutine) cannot wait and is allowed.
func TestLoopNeverWaitsForStdout(t *testing.T) {
	for name, f := range productFiles(t) {
		// speedcli.go is the client behind nmbd --speedtest (M-04a), a process of its own that
		// waits between its questions; the daemon never runs it.
		if name == "sink.go" || name == speedFile {
			continue
		}
		nonBlocking := nonBlockingSends(f)
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SendStmt); ok && nonBlocking[s] {
				return true
			}
			if what := waitsOrReachesIn(n); what != "" {
				t.Errorf("%s %s", name, what)
			}
			return true
		})
	}
}

// nonBlockingSends are the sends of a file that are a case of a select with a default clause.
func nonBlockingSends(f *ast.File) map[*ast.SendStmt]bool {
	out := map[*ast.SendStmt]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectStmt)
		if !ok {
			return true
		}
		var sends []*ast.SendStmt
		hasDefault := false
		for _, c := range sel.Body.List {
			cc := c.(*ast.CommClause)
			if cc.Comm == nil {
				hasDefault = true
			} else if s, ok := cc.Comm.(*ast.SendStmt); ok {
				sends = append(sends, s)
			}
		}
		for _, s := range sends {
			out[s] = hasDefault
		}
		return true
	})
	return out
}

// waitsOrReachesIn says what a node outside sink.go does that could make the loop wait.
func waitsOrReachesIn(n ast.Node) string {
	switch x := n.(type) {
	case *ast.SendStmt:
		return "sends on a channel: the loop must not wait"
	case *ast.SelectorExpr:
		if x.Sel.Name == "queue" || x.Sel.Name == "through" || x.Sel.Name == "put" && isSinkSel(x.X) {
			return "reaches into the sink (" + x.Sel.Name + ")"
		}
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Sleep" || sel.Sel.Name == "After") {
			return "calls " + sel.Sel.Name
		}
	}
	return ""
}

// isSinkSel: "<x>.sink".
func isSinkSel(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "sink"
}

// forbiddenImport: packages no file of this package may import: the network and other programs.
// net/netip (M-01: the probe's target addresses) is a package of address values only.
func forbiddenImport(path string) bool {
	return path == "net" || strings.HasPrefix(path, "net/") && path != "net/netip" || path == "os/exec"
}

// ipcFiles are the files of the status path (RT-1043b2), the only ones that may import
// internal/ipc: the server on the control socket, its notices, the socket's mode, the client.
// SPD-1 adds the speed.results verb of the server (speed.go) and its client (resultscli.go).
// M-04a adds the runner's verbs on the server (speedrun.go) and the speed test client (speedcli.go).
var ipcFiles = map[string]bool{"status.go": true, "notices.go": true, "sockops.go": true, "statuscli.go": true,
	"speed.go": true, "resultscli.go": true, "callroot_general.go": true, // P-02: the update CLI's one call
	"speedrun.go": true, "speedcli.go": true,
	// M-02a: the verb probe.outages (root only) is declared beside the list it serves
	"outage.go": true,
	// LOGFIX: terms.note, root's CLI telling the daemon of a terms change (root only)
	"termsnote_general.go": true,
	// S-11g: the callers of the bot's verbs (the general build opens five, the router none)
	"botverbs_general.go": true, "botverbs_router.go": true}

// forbiddenCall: a socket, process or namespace call of package syscall or os.
func forbiddenCall(n ast.Node) string {
	for _, call := range []string{"Socket", "Connect", "Bind", "Listen", "Accept", "Accept4", "ForkExec", "Exec", "StartProcess", "Unshare", "Chroot", "Mount"} {
		if selects(n, "syscall", call) || selects(n, "os", call) {
			return call
		}
	}
	return ""
}

// B-R14, brief 3.1 point 5: the daemon opens no network socket and starts no process: no file
// imports net or os/exec or names a socket, process or namespace call of package syscall. Its
// one socket is the Unix control socket, made and reached by internal/ipc through the checked
// folder handle, and only the files of the status path import that package. M-01: the probe's
// ICMP echo socket is made in internal/probe/sock and reaches this package only as the Open
// function of ProbeConfig. That no other kind of socket can be made is the filter's rule
// (AF_UNIX, or AF_INET SOCK_DGRAM IPPROTO_ICMP: TestMipsStatusRules, TestMipsEchoSocketRules in
// internal/sandbox).
// RT-WEB-1: the web page's TCP listener is opened by the profile in cmd/nmbd and reaches this
// package only as the Listen function of WebDeps (a lite.Listener); the server that reads it is
// internal/web/lite. This package still names no socket call and does not import net.
func TestNoNetworkAndNoProcess(t *testing.T) {
	importers := map[string]bool{}
	for name, f := range productFiles(t) {
		checkImports(t, name, f, importers)
		ast.Inspect(f, func(n ast.Node) bool {
			if call := forbiddenCall(n); call != "" {
				t.Errorf("%s names %s", name, call)
			}
			return true
		})
	}
	if len(importers) != len(ipcFiles) {
		t.Errorf("internal/ipc is imported by %v, the reviewed files are %v", importers, ipcFiles)
	}
}

// checkImports refuses a forbidden import of one file and notes who imports internal/ipc.
func checkImports(t *testing.T, name string, f *ast.File, importers map[string]bool) {
	t.Helper()
	for _, im := range f.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		if forbiddenImport(path) {
			t.Errorf("%s imports %s", name, path)
		}
		if path != "nmb/internal/ipc" {
			continue
		}
		importers[name] = true
		if !ipcFiles[name] {
			t.Errorf("%s imports nmb/internal/ipc; only the files of the status path may", name)
		}
	}
}

// clientFile is the one file that writes the answer of "nmbd --status"; resultsFile the one of
// "nmbd --results" (SPD-1), which writes it through the writer printPages is handed.
// speedFile the one of "nmbd --speedtest" (M-04a), through the writer its functions are handed.
const (
	clientFile  = "statuscli.go"
	resultsFile = "resultscli.go"
	speedFile   = "speedcli.go"
)

// B-R06 (KF-0254: the CLI writes no log), B-R24: the status client writes its answer through
// the Out of its own StatusDeps, in one place, and nothing else of the package names that
// writer; it never names the daemon's Stdout. So the daemon's log has one writer (the test
// above), and the client's answer has one too.
func TestOnlyTheClientWritesItsAnswer(t *testing.T) {
	writes := 0
	for name, f := range productFiles(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if sel.Sel.Name == "Out" && name != clientFile && name != resultsFile && name != speedFile {
				t.Errorf("%s names the client's output", name)
			}
			if sel.Sel.Name == "Stdout" && (name == clientFile || name == resultsFile || name == speedFile) {
				t.Errorf("%s names the daemon's stdout", name)
			}
			if inner, ok := sel.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Write" && inner.Sel.Name == "Out" {
				writes++
			}
			return true
		})
	}
	if writes != 1 {
		t.Fatalf("the client's output is written in %d places, want 1", writes)
	}
}
