//go:build !router

package ooni

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

// The consent record in nmbd's state folder.
const (
	FileConsent = "ooni-consent.json"
	// SummaryVersion is the version of NMB's own summary of OONI's risks shown on the card; a
	// new summary makes an older consent invalid (asked again).
	SummaryVersion = 1
	consentMax     = 512
)

// Consent is the owner's consent: the risks read and accepted, when, and whether the results
// may be uploaded to OONI (a separate opt-in, default off).
type Consent struct {
	SummaryVersion int
	At             time.Time
	Upload         bool
}

type consentJSON struct {
	Risks          bool   `json:"risks"`
	SummaryVersion int    `json:"summary_version"`
	AtUTC          string `json:"at_utc"`
	Upload         bool   `json:"upload"`
}

var errConsent = errors.New("ooni: consent record refused")

// MarshalConsent is the record's file form.
func MarshalConsent(c Consent) []byte {
	b, _ := json.Marshal(consentJSON{Risks: true, SummaryVersion: c.SummaryVersion,
		AtUTC: c.At.UTC().Format(time.RFC3339), Upload: c.Upload})
	return b
}

// ParseConsent reads the record strictly: known members only, the risks accepted, a time.
func ParseConsent(b []byte) (Consent, error) {
	if len(b) == 0 || len(b) > consentMax {
		return Consent{}, errConsent
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var j consentJSON
	if err := dec.Decode(&j); err != nil || dec.More() || !j.Risks || j.SummaryVersion < 1 {
		return Consent{}, errConsent
	}
	at, err := time.Parse(time.RFC3339, j.AtUTC)
	if err != nil {
		return Consent{}, errConsent
	}
	return Consent{SummaryVersion: j.SummaryVersion, At: at.UTC(), Upload: j.Upload}, nil
}

// Valid reports a consent to the current summary.
func (c Consent) Valid() bool { return c.SummaryVersion == SummaryVersion && !c.At.IsZero() }
