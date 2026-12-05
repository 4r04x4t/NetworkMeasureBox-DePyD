//go:build !router

package main

import (
	"testing"

	"nmb/internal/fulld"
	"nmb/internal/nmbcli"
)

// nmb-cli hands its settings commands to fulld.ConfigSystem by number: the numbers must agree.
func TestConfigOpsAgree(t *testing.T) {
	if fulld.ConfigOp(nmbcli.ConfigList) != fulld.ConfigList || fulld.ConfigOp(nmbcli.ConfigGet) != fulld.ConfigGet ||
		fulld.ConfigOp(nmbcli.ConfigSet) != fulld.ConfigSet {
		t.Fatal("nmbcli.ConfigOp and fulld.ConfigOp differ")
	}
}

// The web reader goes to the loopback address and the web's port only, and follows no redirect.
func TestWebIsLoopback(t *testing.T) {
	w := webAPI()
	if w.Base != "http://127.0.0.1:8080" || w.Client.CheckRedirect == nil {
		t.Fatalf("%+v", w)
	}
}
