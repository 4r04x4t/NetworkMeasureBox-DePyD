//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"testing"
)

// BOT-WEB: a save keeps nmbd's bot settings in step (other keys kept) and refuses what the
// settings page refuses, writing nothing.
func TestBotKeepInStep(t *testing.T) {
	p := boxPlaces(t)
	b := botConf{p}
	if err := b.Write(map[string]string{"telegram.summary_hour": "7"}); err != nil {
		t.Fatal(err)
	}
	if err := b.keepInStep("hu", "Home box", "failed"); err != nil {
		t.Fatal(err)
	}
	m, _ := b.Read()
	if m["telegram.summary_hour"] != "7" || m["telegram.language"] != "hu" || m["telegram.name"] != "Home box" || m["telegram.notify_speed"] != "failed" {
		t.Fatalf("%v", m)
	}
	if err := b.keepInStep("hu", "<x>", "failed"); err == nil {
		t.Fatal("a bad name taken")
	}
	if m, _ := b.Read(); m["telegram.name"] != "Home box" {
		t.Fatalf("a refused save wrote: %v", m)
	}
}

// BOT-WEB: the token file is written 0600 inside the request folder and never outside it.
func TestStageTokenFile(t *testing.T) {
	dir := t.TempDir()
	if err := writeIn(dir, "token", []byte("x")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "token"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	if err := writeIn(dir, "../escape", []byte("x")); err == nil {
		t.Fatal("wrote outside the folder")
	}
}
