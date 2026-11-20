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

// B-R06 (KF-0254): one writer. Only the sink of logline.go writes to stdout: the Stdout of
// Deps is read once (handed to the logger), the logger's writer is used once, and nothing in
// the package names os.Stdout, os.Stderr or a print function.
func TestOnlyTheSinkWritesStdout(t *testing.T) {
	total := stdoutUse{}
	for name, f := range productFiles(t) {
		use := stdoutUse{}
		ast.Inspect(f, use.visit)
		for _, b := range use.bad {
			t.Errorf("%s %s", name, b)
		}
		if use.sinkWrites > 0 && name != "logline.go" {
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

// B-R07: no goroutine is started in this package without the wrapper that recovers a panic,
// writes the panic line and ends the process with code 70. This package starts none at all:
// the daemon is one loop, and Run recovers for it. A go statement added later fails here until
// it goes through such a wrapper (RT-1043b2's server).
func TestNoBareGoStatement(t *testing.T) {
	for name, f := range productFiles(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			if _, ok := n.(*ast.GoStmt); ok {
				t.Errorf("%s starts a goroutine without the recovering wrapper", name)
			}
			return true
		})
	}
}

// forbiddenImport: packages the daemon body must not link by itself.
func forbiddenImport(path string) bool {
	return path == "net" || strings.HasPrefix(path, "net/") || path == "os/exec" || path == "nmb/internal/ipc"
}

// forbiddenCall: a socket, process or namespace call of package syscall or os.
func forbiddenCall(n ast.Node) string {
	for _, call := range []string{"Socket", "Connect", "Bind", "Listen", "Accept", "Accept4", "ForkExec", "Exec", "StartProcess", "Unshare", "Chroot", "Mount"} {
		if selects(n, "syscall", call) || selects(n, "os", call) {
			return call
		}
	}
	return ""
}

// B-R14, brief 3.1 point 5: the daemon body opens no network socket and starts no process: it
// imports neither net nor os/exec, and names no socket or process call of package syscall.
func TestNoNetworkAndNoProcess(t *testing.T) {
	for name, f := range productFiles(t) {
		for _, im := range f.Imports {
			if path, _ := strconv.Unquote(im.Path.Value); forbiddenImport(path) {
				t.Errorf("%s imports %s", name, path)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if call := forbiddenCall(n); call != "" {
				t.Errorf("%s names %s", name, call)
			}
			return true
		})
	}
}
