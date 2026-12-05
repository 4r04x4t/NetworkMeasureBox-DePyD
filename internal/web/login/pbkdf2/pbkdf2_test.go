package pbkdf2

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestSHA256Vectors: FIPS 180-4 example vectors (NIST CSRC "SHA256.pdf") and the padding edges.
func TestSHA256Vectors(t *testing.T) {
	for _, v := range []struct{ in, want string }{
		{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq", "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1"},
	} {
		got := Sum256([]byte(v.in))
		if hex.EncodeToString(got[:]) != v.want {
			t.Errorf("Sum256(%q) = %x", v.in, got)
		}
	}
}

// TestSHA256AgainstStd: every length 0..300 in one write and byte by byte equals crypto/sha256
// (used in the test binary only).
func TestSHA256AgainstStd(t *testing.T) {
	buf := make([]byte, 300)
	for i := range buf {
		buf[i] = byte(i*7 + 3)
	}
	for n := range len(buf) + 1 {
		want := sha256.Sum256(buf[:n])
		if got := Sum256(buf[:n]); got != want {
			t.Fatalf("length %d: %x, want %x", n, got, want)
		}
		d := New()
		for _, c := range buf[:n] {
			d.Write([]byte{c})
		}
		if got := d.Sum(nil); hex.EncodeToString(got) != hex.EncodeToString(want[:]) {
			t.Fatalf("length %d byte by byte: %x", n, got)
		}
	}
}

// TestHMACVectors: RFC 4231 test cases 1, 2 and 6 (a key longer than the block).
func TestHMACVectors(t *testing.T) {
	long := make([]byte, 131)
	for i := range long {
		long[i] = 0xaa
	}
	for _, v := range []struct {
		key, msg []byte
		want     string
	}{
		{unhex(t, "0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b"), []byte("Hi There"), "b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7"},
		{[]byte("Jefe"), []byte("what do ya want for nothing?"), "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"},
		{long, []byte("Test Using Larger Than Block-Size Key - Hash Key First"), "60e431591ee0b67f0d8a26aacbf5b77f8e0bc6213728c5140546040f0ee37f54"},
	} {
		got := HMAC(v.key, v.msg)
		if hex.EncodeToString(got[:]) != v.want {
			t.Errorf("HMAC(%q) = %x", v.msg, got)
		}
	}
}

// TestHashVectors (R2): PBKDF2-HMAC-SHA256 vectors of RFC 7914 section 11 and the commonly
// published ones for "password"/"salt" (RFC 6070's inputs with SHA-256).
func TestHashVectors(t *testing.T) {
	for _, v := range []struct {
		pw, salt  string
		iter, len int
		want      string
	}{
		{"passwd", "salt", 1, 64, "55ac046e56e3089fec1691c22544b605f94185216dde0465e68b9d57c20dacbc49ca9cccf179b645991664b39d77ef317c71b845b1e30bd509112041d3a19783"},
		{"Password", "NaCl", 80000, 64, "4ddcd8f60b98be21830cee5ef22701f9641a4418d04c0414aeff08876b34ab56a1d425a1225833549adb841b51c9b3176a272bdebba1d078478f62b397f33c8d"},
		{"password", "salt", 1, 32, "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"},
		{"password", "salt", 2, 32, "ae4d0c95af6b46d32d0adff928f06dd02a303f8ef3c251dfd6e2d85a95474c43"},
		{"password", "salt", 4096, 32, "c5e478d59288c841aa530db6845c4c8d962893a001ce4e11a4963873aa98134a"},
	} {
		got := Key([]byte(v.pw), []byte(v.salt), v.iter, v.len)
		if hex.EncodeToString(got) != v.want {
			t.Errorf("Key(%q, %q, %d) = %x", v.pw, v.salt, v.iter, got)
		}
	}
	if Key([]byte("x"), nil, 0, 32) != nil || Key([]byte("x"), nil, 1, 0) != nil {
		t.Error("a count below 1 must give nil")
	}
}

// TestEqual (R7): equal, different, different lengths.
func TestEqual(t *testing.T) {
	if !Equal([]byte("abc"), []byte("abc")) || Equal([]byte("abc"), []byte("abd")) || Equal([]byte("ab"), []byte("abc")) {
		t.Fatal("Equal is wrong")
	}
}

func BenchmarkBlock(b *testing.B) {
	var h [8]uint32
	p := make([]byte, BlockSize)
	for b.Loop() {
		block(&h, p)
	}
}

func BenchmarkKey40000(b *testing.B) {
	for b.Loop() {
		Key([]byte("correct horse"), make([]byte, 16), 40000, 32)
	}
}

// TestCompareIsConstantShape (R7): Equal's loop over the bytes has no return, break or branch,
// so a compare takes the same steps wherever the first difference is.
func TestCompareIsConstantShape(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "sha256.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Equal" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			loop, ok := n.(*ast.RangeStmt)
			if !ok {
				return true
			}
			found = true
			ast.Inspect(loop.Body, branchFree(t, fset))
			return false
		})
	}
	if !found {
		t.Fatal("no loop found in Equal")
	}
	for i := range 32 {
		a, b := make([]byte, 32), make([]byte, 32)
		b[i] = 1
		if Equal(a, b) {
			t.Fatalf("difference at %d not seen", i)
		}
	}
}

// branchFree is the inspector of Equal's loop body: an error for each return, branch, if or
// switch in it.
func branchFree(t *testing.T, fset *token.FileSet) func(ast.Node) bool {
	return func(m ast.Node) bool {
		switch m.(type) {
		case *ast.ReturnStmt, *ast.BranchStmt, *ast.IfStmt, *ast.SwitchStmt:
			t.Errorf("Equal's loop has a %T at %s", m, fset.Position(m.Pos()))
		}
		return true
	}
}
