//go:build !router

package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"nmb/internal/collector/server"
	"nmb/internal/collector/settings"
)

// runTokenAdd makes a device key. The key is printed once, here; the file keeps its digest only.
func runTokenAdd(e env, args []string) int {
	fs := newFlags(e)
	maxBoxes := fs.Int64("max-boxes", 1, "boxes this key may upload for")
	name, ok := oneName(fs, args)
	if !ok {
		return usage(e.stderr)
	}
	if err := checkAdmin(e.data); err != nil {
		return fail(e, "%v", err)
	}
	value, err := settings.NewTokenValue()
	if err != nil {
		return fail(e, "random source: %v", err)
	}
	err = settings.Update(e.data, func(s *settings.Snapshot) (*settings.Snapshot, error) {
		return s.WithToken(name, settings.Digest(value), time.Now().Unix(), *maxBoxes)
	})
	if err != nil {
		return fail(e, "%v", err)
	}
	_, _ = fmt.Fprintln(e.stdout, value)
	return exitOK
}

func runTokenRevoke(e env, args []string) int {
	name, ok := oneName(newFlags(e), args)
	if !ok {
		return usage(e.stderr)
	}
	if err := checkAdmin(e.data); err != nil {
		return fail(e, "%v", err)
	}
	if err := settings.Update(e.data, func(s *settings.Snapshot) (*settings.Snapshot, error) { return s.WithRevoked(name) }); err != nil {
		return fail(e, "%v", err)
	}
	_, _ = fmt.Fprintln(e.stdout, "revoked; its boxes are refused until a new key is bound")
	return exitOK
}

func runTokenList(e env, args []string) int {
	if len(args) != 0 {
		return usage(e.stderr)
	}
	s, err := settings.Load(e.data)
	if err != nil {
		return fail(e, "%v", err)
	}
	for _, t := range s.Tokens {
		state, limit := "current", "no limit"
		if t.Revoked {
			state = "revoked"
		}
		if t.MaxBoxes > 0 {
			limit = strconv.FormatInt(t.MaxBoxes, 10)
		}
		_, _ = fmt.Fprintf(e.stdout, "%s\t%s\t%s\tboxes: %s\n", strconv.Quote(t.Name), state,
			time.Unix(t.Created, 0).UTC().Format(time.RFC3339), limit)
	}
	return exitOK
}

func runTLSSet(e env, args []string) int {
	if len(args) != 2 {
		return usage(e.stderr)
	}
	if err := checkAdmin(e.data); err != nil {
		return fail(e, "%v", err)
	}
	if _, err := server.LoadPair(args[0], args[1]); err != nil {
		return fail(e, "%v", err)
	}
	if err := settings.Update(e.data, func(s *settings.Snapshot) (*settings.Snapshot, error) { return s.WithTLS(args[0], args[1]), nil }); err != nil {
		return fail(e, "%v", err)
	}
	return exitOK
}

func runTLSClear(e env, args []string) int {
	if len(args) != 0 {
		return usage(e.stderr)
	}
	if err := checkAdmin(e.data); err != nil {
		return fail(e, "%v", err)
	}
	if err := settings.Update(e.data, func(s *settings.Snapshot) (*settings.Snapshot, error) { return s.WithTLS("", ""), nil }); err != nil {
		return fail(e, "%v", err)
	}
	return exitOK
}

// runFingerprint shows the certificate serve would use: the configured pair or the folder's
// self-signed one (made when there is none yet, so it can be handed out before the first start).
func runFingerprint(e env, args []string) int {
	if len(args) != 0 {
		return usage(e.stderr)
	}
	s, err := settings.Load(e.data)
	if err != nil {
		return fail(e, "%v", err)
	}
	var cert tls.Certificate
	if s.TLSCert != "" {
		cert, err = server.LoadPair(s.TLSCert, s.TLSKey)
	} else {
		cert, err = selfSignedFor(e)
	}
	if err != nil {
		return fail(e, "%v", err)
	}
	_, _ = fmt.Fprintln(e.stdout, "SHA-256 "+server.Fingerprint(cert))
	return exitOK
}

// selfSignedFor reads the folder's self-signed pair; only the folder's owner (the service user)
// makes one, so root never leaves a key file the service cannot read.
func selfSignedFor(e env) (tls.Certificate, error) {
	if err := checkServeFolder(e.data); err == nil {
		return server.SelfSigned(e.data, nil, time.Now())
	}
	if err := checkAdmin(e.data); err != nil {
		return tls.Certificate{}, err
	}
	return server.LoadPair(filepath.Join(e.data, server.SelfSignedCert), filepath.Join(e.data, server.SelfSignedKey))
}

func newFlags(e env) *flag.FlagSet {
	fs := flag.NewFlagSet("nmb-collector", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	return fs
}

// oneName parses NAME [flags] or [flags] NAME.
func oneName(fs *flag.FlagSet, args []string) (string, bool) {
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
			return "", false
		}
		return args[0], true
	}
	if fs.Parse(args) != nil || fs.NArg() != 1 {
		return "", false
	}
	return fs.Arg(0), true
}
