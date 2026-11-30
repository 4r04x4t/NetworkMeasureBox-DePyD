package main

import (
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// moduleRoot is the repository root seen from this folder; modulePath is the module's name.
const (
	moduleRoot = "../.."
	modulePath = "nmb"
)

// routerImports walks the imports of a package of this module as the router build sees them
// (linux/mips, tag router, no cgo): every package it reaches, the module's own followed into
// their sources. It reads source files only.
func routerImports(t *testing.T, pkg string) []string {
	t.Helper()
	ctx := build.Context{GOOS: "linux", GOARCH: "mips", Compiler: "gc", BuildTags: []string{"router"}}
	seen := map[string]bool{}
	var walk func(path string)
	walk = func(path string) {
		if seen[path] {
			return
		}
		seen[path] = true
		if path != modulePath && !strings.HasPrefix(path, modulePath+"/") {
			return
		}
		dir := filepath.Join(moduleRoot, filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(path, modulePath), "/")))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			if match, err := ctx.MatchFile(dir, name); err != nil || !match {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, im := range f.Imports {
				p, _ := strconv.Unquote(im.Path.Value)
				walk(p)
			}
		}
	}
	walk(pkg)
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// B-R01 (TestNmbdLinksNoBotCode): the router build of nmbd reaches nothing of internal/bot, no
// TLS, no x509 and no net/http. tools/router/bot/build.sh deps asks the go tool the same.
func TestNmbdLinksNoBotCode(t *testing.T) {
	imports := routerImports(t, modulePath+"/cmd/nmbd")
	if len(imports) < 40 || !slices.Contains(imports, modulePath+"/internal/routerd") {
		t.Fatalf("the walk found %d packages and not nmbd's daemon", len(imports))
	}
	for _, p := range imports {
		if strings.HasPrefix(p, modulePath+"/internal/bot") || p == "crypto/tls" || p == "crypto/x509" || p == "net/http" || p == modulePath+"/cmd/nmb-bot" {
			t.Errorf("the router build of nmbd reaches %s", p)
		}
	}
}

// reviewedBotPackages are the module's packages the bot is made of. A new one is a new line
// here and needs a review of what it brings into a process that holds the token.
func reviewedBotPackages() []string {
	return []string{
		"nmb/cmd/nmb-bot",
		"nmb/internal/bot",
		"nmb/internal/bot/drop",
		"nmb/internal/bot/msg",
		"nmb/internal/bot/nmbdlink",
		"nmb/internal/bot/queue",
		"nmb/internal/bot/secret",
		"nmb/internal/bot/tg",
		"nmb/internal/bot/tlsdial",
		"nmb/internal/bot/watch",
		"nmb/internal/buildinfo",
		"nmb/internal/clock",
		"nmb/internal/config/schema",
		"nmb/internal/config/speedconf",
		"nmb/internal/ipc",
		"nmb/internal/sandbox",
		"nmb/internal/statefile",
		"nmb/internal/statefile/kernrand",
		"nmb/internal/statefile/strictjson",
		"nmb/internal/status",
	}
}

// Brief D1: the bot is made of the reviewed packages only; it links nothing of nmbd's daemon,
// its web page or its probe, no net/http, and TLS through internal/bot/tlsdial alone. The
// tests' helper package is not linked.
func TestBotLinksTheReviewedPackages(t *testing.T) {
	imports := routerImports(t, modulePath+"/cmd/nmb-bot")
	var own []string
	for _, p := range imports {
		if strings.HasPrefix(p, modulePath+"/") {
			own = append(own, p)
		}
		if p == "net/http" || strings.HasPrefix(p, "net/http/") || p == "os/exec" || p == "C" {
			t.Errorf("the bot reaches %s", p)
		}
	}
	if want := reviewedBotPackages(); !slices.Equal(own, want) {
		t.Errorf("the bot's packages of this module:\n got %v\nwant %v", own, want)
	}
	if !slices.Contains(imports, "crypto/tls") || !slices.Contains(imports, "crypto/x509") {
		t.Error("the walk does not find the bot's TLS: it reads the wrong files")
	}
}
