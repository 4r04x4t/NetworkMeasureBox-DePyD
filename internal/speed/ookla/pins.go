//go:build !router

package ookla

import (
	"encoding/hex"
	"runtime"
)

// PinnedVersion is the program version this build installs (internal/speed/ookla/testdata/pins.json).
const PinnedVersion = "1.2.0"

const archiveURL = "https://install.speedtest.net/app/cli/ookla-speedtest-" + PinnedVersion + "-linux-"

// pins are the archives' SHA-256 per Ookla architecture name (internal/speed/ookla/testdata/pins.json; read
// from the official archives on 2026-12-03, matching the brief's S-06 prefixes).
func pins() map[string]string {
	return map[string]string{
		"x86_64":  "5690596c54ff9bed63fa3732f818a05dbc2db19ad36ed68f21ca5f64d5cfeeb7",
		"aarch64": "3953d231da3783e2bf8904b6dd72767c5c6e533e163d3742fd0437affa431bd3",
		"armhf":   "e45fcdebbd8a185553535533dd032d6b10bc8c64eee4139b1147b9c09835d08d",
	}
}

// ooklaArch is Ookla's name for a Go architecture; "" where Ookla publishes none (MIPS).
func ooklaArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "arm":
		return "armhf"
	}
	return ""
}

// Pin is the archive URL and pinned hash for this machine; ok false where there is none.
func Pin() (url string, sum [32]byte, ok bool) { return pinFor(runtime.GOARCH) }

func pinFor(goarch string) (string, [32]byte, bool) {
	a := ooklaArch(goarch)
	h, err := hex.DecodeString(pins()[a])
	if a == "" || err != nil || len(h) != 32 {
		return "", [32]byte{}, false
	}
	return archiveURL + a + ".tgz", [32]byte(h), true
}
