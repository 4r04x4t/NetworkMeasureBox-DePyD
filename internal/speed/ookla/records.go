//go:build !router

package ookla

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"
)

// The state files of the engine in the daemon's state folder (brief B-05, B-06).
const (
	FileAcceptance = "ookla-acceptance.json"
	FileInstall    = "ookla-install.json"
	// SummaryVersion is the version of NMB's own summary of Ookla's terms (Summary).
	SummaryVersion = 1
)

// Ookla's documents the owner accepts (the CLI's summary and the web page link them).
const (
	LinkEULA    = "https://www.speedtest.net/about/eula"
	LinkTerms   = "https://www.speedtest.net/about/terms"
	LinkPrivacy = "https://www.speedtest.net/about/privacy"
)

// Summary is NMB's plain summary of what the owner accepts (brief 4.1, 6.1; not Ookla's text).
const Summary = `Ookla Speedtest CLI: you accept Ookla's End User License Agreement, Terms of Use and
Privacy Policy for this box:
  ` + LinkEULA + `
  ` + LinkTerms + `
  ` + LinkPrivacy + `
- personal, non-commercial use of this box by its owner only;
- on one personal computer; not on a router or modem; not offered to other devices over the network;
- Ookla keeps every result and may share the IP address, device identifiers and location
  with internet providers and others;
- Ookla results stay off the password-free LAN page and out of collectors run by others.`

var errRecord = errors.New("ookla: record refused")

type acceptanceJSON struct {
	PersonalUse    bool   `json:"personal_use"`
	Licence        bool   `json:"licence"`
	Privacy        bool   `json:"privacy"`
	AtUTC          string `json:"accepted_at"`
	Version        string `json:"version"`
	Archive        string `json:"archive_sha256"`
	SummaryVersion int    `json:"summary_version"`
}

type installJSON struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Archive string `json:"archive_sha256"`
	SHA256  string `json:"program_sha256"`
}

// MarshalAcceptance is the record's file form.
func MarshalAcceptance(a Acceptance) []byte {
	b, _ := json.Marshal(acceptanceJSON{PersonalUse: a.PersonalUse, Licence: a.Licence, Privacy: a.Privacy,
		AtUTC: a.At.UTC().Format(time.RFC3339), Version: a.Version, Archive: hex.EncodeToString(a.Archive[:]),
		SummaryVersion: a.SummaryVersion})
	return b
}

// ParseAcceptance reads the file form; anything malformed is no acceptance.
func ParseAcceptance(b []byte) (Acceptance, error) {
	var j acceptanceJSON
	if len(b) > 4096 || json.Unmarshal(b, &j) != nil || !validVersion(j.Version) {
		return Acceptance{}, errRecord
	}
	at, err := time.Parse(time.RFC3339, j.AtUTC)
	h, ok := hash32(j.Archive)
	if err != nil || !ok {
		return Acceptance{}, errRecord
	}
	return Acceptance{PersonalUse: j.PersonalUse, Licence: j.Licence, Privacy: j.Privacy, At: at.UTC(),
		Version: j.Version, Archive: h, SummaryVersion: j.SummaryVersion}, nil
}

// MarshalInstall is the install record's file form.
func MarshalInstall(in Install) []byte {
	b, _ := json.Marshal(installJSON{Path: in.Path, Version: in.Version, Archive: hex.EncodeToString(in.Archive[:]),
		SHA256: hex.EncodeToString(in.SHA256[:])})
	return b
}

// ParseInstall reads the install record; the path must be absolute and clean.
func ParseInstall(b []byte) (Install, error) {
	var j installJSON
	if len(b) > 4096 || json.Unmarshal(b, &j) != nil || !validVersion(j.Version) {
		return Install{}, errRecord
	}
	a, ok1 := hash32(j.Archive)
	p, ok2 := hash32(j.SHA256)
	if !ok1 || !ok2 || !filepath.IsAbs(j.Path) || filepath.Clean(j.Path) != j.Path {
		return Install{}, errRecord
	}
	return Install{Path: j.Path, Version: j.Version, Archive: a, SHA256: p}, nil
}

func hash32(s string) ([32]byte, bool) {
	h, err := hex.DecodeString(s)
	if err != nil || len(h) != 32 {
		return [32]byte{}, false
	}
	return [32]byte(h), true
}
