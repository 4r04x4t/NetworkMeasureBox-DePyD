package migrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Limits of the uplink-trust fold (F-04a 3.5.27; F-04c 3.9.3 migrated_trust; brief 3.10).
const (
	MaxTrustEntries    = 32        // [uplink_trust] networks
	MaxMigratedEntries = 4         // netd.trust_migrated answer
	maxTrustAnswer     = 4096      // bytes of one answer
	networkIDLen       = 64        // network_id: lower-case hex (F-04d 4.6.7)
	maxMarkedTS        = 1<<53 - 1 // ms UTC, within JSON's exact integers
	maxStateIDLen      = 64        // bridge_state_id
)

// TrustEntry is one member of [uplink_trust] networks, in its written order.
type TrustEntry struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	MarkedTS int64  `json:"marked_ts"`
}

// MigratedNetwork is one network of netd's migrated trust.
type MigratedNetwork struct {
	ID       string `json:"id"`
	MarkedTS int64  `json:"marked_ts"`
}

// TrustAnswer is the answer of N-02's verb netd.trust_migrated (B18): {state_id, networks}.
type TrustAnswer struct {
	StateID  string            `json:"state_id"`
	Networks []MigratedNetwork `json:"networks"`
}

// ParseTrustAnswer reads netd's answer as outside input: one JSON object of at most 4 KiB with
// exactly the two members, at most four networks, each id a network_id, each time within
// 0..2^53-1, the state a known state whose netd entry is native (knownState says so). Member
// names are exact and appear once per object (I-JSON, F-04.md 1.3 point 1): encoding/json alone
// would match them in any case and keep the last of two.
func ParseTrustAnswer(data []byte, knownState func(string) bool) (TrustAnswer, error) {
	var a TrustAnswer
	if len(data) > maxTrustAnswer {
		return a, fmt.Errorf("trust answer: %d bytes, more than %d", len(data), maxTrustAnswer)
	}
	if err := exactMembers(data, trustMembers()); err != nil {
		return TrustAnswer{}, fmt.Errorf("trust answer: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return TrustAnswer{}, fmt.Errorf("trust answer: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return TrustAnswer{}, errors.New("trust answer: data after the JSON value")
	}
	if err := a.check(knownState); err != nil {
		return TrustAnswer{}, fmt.Errorf("trust answer: %w", err)
	}
	return a, nil
}

func (a TrustAnswer) check(knownState func(string) bool) error {
	if a.StateID == "" || len(a.StateID) > maxStateIDLen || !knownState(a.StateID) {
		return errors.New("state_id is not a known state with a native netd")
	}
	if a.Networks == nil || len(a.Networks) > MaxMigratedEntries {
		return fmt.Errorf("networks: absent or more than %d", MaxMigratedEntries)
	}
	for i, n := range a.Networks {
		if !IsNetworkID(n.ID) || n.MarkedTS < 0 || n.MarkedTS > maxMarkedTS {
			return fmt.Errorf("networks[%d]: not a network_id or marked_ts out of range", i)
		}
	}
	return nil
}

// IsNetworkID reports whether s is exactly 64 lower-case hex digits (F-04d 4.6.7).
func IsNetworkID(s string) bool {
	if len(s) != networkIDLen {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

// FoldResult is the fold of netd's migrated trust into [uplink_trust] networks.
type FoldResult struct {
	Networks []TrustEntry // the new value; equal to the current one when nothing was added
	Added    []string     // ids added, in the answer's order
	Full     bool         // nothing folded: the result would exceed 32 entries (trust_fold_full)
	Count    int          // the number of entries the fold gives, or would have given when Full
}

// FoldTrust adds each migrated id not yet present, with label "" and the file's marked_ts
// (idempotent: a second fold adds nothing). If the result would hold more than 32 entries,
// nothing is folded and Full is set; netd's file then stays its firewall input.
func FoldTrust(current []TrustEntry, a TrustAnswer) FoldResult {
	have := make(map[string]bool, len(current))
	for _, e := range current {
		have[e.ID] = true
	}
	out := append([]TrustEntry(nil), current...)
	var added []string
	for _, n := range a.Networks {
		if have[n.ID] {
			continue
		}
		have[n.ID] = true
		out = append(out, TrustEntry{ID: n.ID, MarkedTS: n.MarkedTS})
		added = append(added, n.ID)
	}
	if len(out) > MaxTrustEntries {
		return FoldResult{Networks: append([]TrustEntry(nil), current...), Full: true, Count: len(out)}
	}
	return FoldResult{Networks: out, Added: added, Count: len(out)}
}

// FullNotice is the trust_fold_full notice: it asks the owner to remove entries; count is the
// number of entries the fold would have given.
func FullNotice(count int) Notice {
	return Notice{Code: CodeTrustFoldFull, Key: "uplink_trust.networks", Params: map[string]string{"count": strconv.Itoa(count)}}
}

// EncodeTrust writes the value of [uplink_trust] networks in its written form: compact JSON,
// members in the order id, label, marked_ts (F-04a 3.5.27).
func EncodeTrust(entries []TrustEntry) (string, error) {
	if entries == nil {
		entries = []TrustEntry{}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(entries); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}
