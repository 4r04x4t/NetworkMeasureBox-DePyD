//go:build !router

// Command nmb-collector is the speed-test results collector server (brief S-13): a program of
// its own, not part of nmbd, that takes uploads from boxes running the Python version (protocol
// 1, unchanged) and from native boxes (the S-12 client), over HTTPS. It never runs on the router.
//
//	nmb-collector [--data DIR] serve [--port 8600] [--host ADDR] [--cert FILE --key FILE] [--plain] ...
//	nmb-collector [--data DIR] token-add NAME [--max-boxes N]
//	nmb-collector [--data DIR] token-list | token-revoke NAME
//	nmb-collector [--data DIR] tls-set CERT KEY | tls-clear | fingerprint
//	nmb-collector --version
//
// Exit codes: 0 done, 1 refused or failed, 2 usage.
package main

import (
	"fmt"
	"io"
	"nmb/internal/clock"
	"os"
	"runtime/debug"
	"time"

	"nmb/internal/buildinfo"
)

// Exit codes.
const (
	exitOK      = 0
	exitRefused = 1
	exitUsage   = 2
)

// DefaultData is the data folder of the packaged service (the Python server's, kept).
const DefaultData = "/var/lib/nmb-collector"

// env holds what every command gets: the folder and the output streams.
type env struct {
	data   string
	stdout io.Writer
	stderr io.Writer
	stdin  io.Reader
	clk    clock.Clock // the command's clock (tests give a fake one)
}

// now is the command's wall time.
func (e env) now() time.Time { return e.clk.Wall() }

type command struct {
	name string
	run  func(env, []string) int
	help string
}

func commands() []command {
	return []command{
		{"serve", runServe, "serve [--port 8600] [--host ADDR] [--cert FILE --key FILE] [--plain] [--name HOST] [--trust-proxy ADDR] [--max-body BYTES] [--keep-days N] [--quiet-hours N]"},
		{"set-password", runSetPassword, "set-password   (asks twice without echo, or reads one line from a pipe)"},
		{"token-add", runTokenAdd, "token-add NAME [--max-boxes N]   (prints the new device key once)"},
		{"token-list", runTokenList, "token-list"},
		{"token-revoke", runTokenRevoke, "token-revoke NAME"},
		{"box-rebind", runBoxRebind, "box-rebind UID TOKEN-NAME --yes   (binds an orphaned or other box to a current key)"},
		{"upload-remove", runUploadRemove, "upload-remove UID (--upload ID[,ID...] | [--from-address ADDR] [--since TIME [--until TIME]]) [--dry-run] --yes"},
		{"row-swap", runRowSwap, "row-swap UID (speedtest | event) ID --yes   (exchanges a stored row with the row that arrived under its id)"},
		{"audit-rotate", runAuditRotate, "audit-rotate UID --yes   (closes the box's audit streams after an audit conflict; nothing is deleted)"},
		{"box-delete", runBoxDelete, "box-delete UID --yes [--no-vacuum] | box-delete --row N --yes"},
		{"backup", runBackup, "backup FILE   (a checked copy of collector.db; FILE must not exist)"},
		{"check", runCheck, "check   (settings, keys, orphaned and foreign boxes, quiet boxes, free space)"},
		{"tls-set", runTLSSet, "tls-set CERT KEY"},
		{"tls-clear", runTLSClear, "tls-clear   (back to the self-signed certificate)"},
		{"fingerprint", runFingerprint, "fingerprint   (SHA-256 of the certificate the server shows)"},
	}
}

func main() {
	os.Exit(run(os.Args[1:], env{stdout: os.Stdout, stderr: os.Stderr, stdin: os.Stdin, clk: clock.New(nil, nil),
		data: os.Getenv("NMB_COLLECTOR_DATA")}))
}

func run(args []string, e env) int {
	if e.data == "" {
		e.data = DefaultData
	}
	if len(args) >= 2 && args[0] == "--data" {
		e.data, args = args[1], args[2:]
	}
	if len(args) == 0 {
		return usage(e.stderr)
	}
	if args[0] == "--version" {
		return printVersion(e)
	}
	for _, c := range commands() {
		if c.name == args[0] {
			return c.run(e, args[1:])
		}
	}
	return usage(e.stderr)
}

func usage(w io.Writer) int {
	_, _ = fmt.Fprintln(w, "usage: nmb-collector [--data DIR] COMMAND")
	for _, c := range commands() {
		_, _ = fmt.Fprintln(w, "  "+c.help)
	}
	_, _ = fmt.Fprintln(w, "  --version")
	return exitUsage
}

// fail prints one line and gives the refused exit code.
func fail(e env, format string, a ...any) int {
	_, _ = fmt.Fprintf(e.stderr, "nmb-collector: "+format+"\n", a...)
	return exitRefused
}

func printVersion(e env) int {
	fields, err := buildinfo.Read(debug.ReadBuildInfo)
	if err != nil {
		return fail(e, "%v", err)
	}
	for _, f := range fields {
		_, _ = fmt.Fprintf(e.stdout, "%s: %s\n", f.Key, f.Value)
	}
	return exitOK
}
