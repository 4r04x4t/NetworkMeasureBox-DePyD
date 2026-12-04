//go:build !router

// Package websrv is the web API tests' general server: a fresh owner login file with the given
// password (hashed with the given rounds) in a test folder, the general login and the UI.
package websrv

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

// General is a general web server at clk whose owner logs in with password; the process runs
// as uid 1000 and is healthy. Any setup failure ends the test.
func General(t testing.TB, clk *fake.FakeClock, password string, rounds int) *server.Server {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "web-login")
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	random := func(p []byte) error { _, err := rand.Read(p); return err }
	h, err := login.NewHash([]byte(password), rounds, random)
	if err != nil {
		t.Fatal(err)
	}
	if err := login.WriteFile(path, h.Format(), own); err != nil {
		t.Fatal(err)
	}
	l, err := login.NewGeneral(login.GeneralConfig{Config: login.Config{Clock: clk, Path: path, Owner: own, Random: random},
		OwnPath: filepath.Join(dir, "own"), OwnOwner: own})
	if err != nil {
		t.Fatal(err)
	}
	l.SetIterations(rounds)
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(server.Config{Clock: clk, UI: u, Auth: l,
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}
