//go:build !router

// Package ooni is OONI Probe on the general build (package M-13): the pinned miniooni program
// (version, per-machine file and SHA-256), the owner's consent record and the bounded,
// hash-checked download. OONI measures censorship; running it can be risky in some countries,
// so nothing runs before the owner's consent on the terms page, and uploading the results to
// OONI is a second, separate opt-in (default off).
package ooni

// The pinned program: miniooni of ooni/probe-cli's release PinnedVersion. The hashes are the
// release's asset digests (checked against the downloaded files on the laptop and the Pi).
const (
	PinnedVersion = "v3.31.1"
	releaseBase   = "https://github.com/ooni/probe-cli/releases/download/" + PinnedVersion + "/"
	// ProgramMax bounds the download (the largest asset is about 66 MiB).
	ProgramMax = 96 << 20
)

// Asset is one machine's program file.
type Asset struct {
	Name   string
	SHA256 string // hex
}

// URL is the asset's download address.
func (a Asset) URL() string { return releaseBase + a.Name }

var assets = map[string]Asset{
	"amd64": {"miniooni-linux-amd64", "3631d77267cdf95c5ec9b15efe799322f8182389fb44fe31f032b13f418621a6"},
	"arm64": {"miniooni-linux-arm64", "89d4cf898db0adaaaba2957f351b4f6f349690cba3264474d7275270fb35e4f7"},
	"386":   {"miniooni-linux-386", "d3fcc5220d29b099f7719566e9bc7513d029bcad8b3e5a6b92a19bb690756a4c"},
	"arm/7": {"miniooni-linux-armv7", "0941dfdaab7ed217d2f8e378ebdd6ea7d0e3c478054f8a11a73ccc4421d1bd9a"},
	"arm/6": {"miniooni-linux-armv6", "1f9f0d2b5f78c7231c7d7b1e11144a9b6a2c4d86fe830cd4e6b9b4a1105de743"},
}

// AssetFor is the program for GOARCH (and GOARM on arm); false: none for this machine.
func AssetFor(goarch, goarm string) (Asset, bool) {
	key := goarch
	if goarch == "arm" {
		key = "arm/" + goarm
	}
	a, ok := assets[key]
	return a, ok
}
