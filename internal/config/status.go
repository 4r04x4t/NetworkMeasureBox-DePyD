package config

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"

	"nmb/internal/config/migrate"
	"nmb/internal/config/schema"
	"nmb/internal/ipc"
)

// Status and the IPC verbs the store serves (F-04a 3.14; F-04c 3.10.1-3.10.4; brief 3.4, 7).
// Nothing here carries a value of a secret: a secret is "set" or "unset", an issue holds key,
// code and line, and the details of an issue of a key that is not plain are left out.

// IssueOut is an issue as the status shows it.
type IssueOut struct {
	Key      string         `json:"key,omitempty"`
	Code     string         `json:"code"`
	Line     int            `json:"line,omitempty"`
	Severity string         `json:"severity"`
	Details  map[string]any `json:"details,omitempty"`
}

// Status is the store's part of the status record.
type Status struct {
	State                string     `json:"state"`
	Reason               string     `json:"reason,omitempty"`
	Run                  string     `json:"run"`
	Counter              uint64     `json:"counter"`
	Issues               []IssueOut `json:"issues"`
	UserAgentModeIgnored string     `json:"user_agent_mode_ignored,omitempty"`
	PendingChange        string     `json:"pending_change,omitempty"`
	PendingKeys          []string   `json:"pending_keys,omitempty"`
	Versions             int        `json:"versions"`
	BoxUID               string     `json:"box_uid,omitempty"`
	ApplyFailed          []string   `json:"apply_failed,omitempty"`
	BootCopy             string     `json:"boot_copy"`
	BootCopyIniIgnored   bool       `json:"boot_copy_ini_ignored,omitempty"`
}

// Status returns the status of the published snapshot.
func (s *Store) Status() Status {
	snap := s.Snapshot()
	state, reason := snap.State()
	st := Status{State: string(state), Reason: reason, Run: snap.ID().Run, Counter: snap.ID().Counter,
		Issues: s.issuesOut(snap.Issues()), UserAgentModeIgnored: snap.UserAgentModeIgnored()}
	if p, ok := s.Pending(); ok {
		st.PendingChange, st.PendingKeys = p.ChangeID, p.Keys
	}
	_, st.BoxUID = s.BoxID()
	s.mu.Lock()
	st.BootCopy = s.bootCopyState()
	st.BootCopyIniIgnored = s.iniIgnored
	for _, a := range s.lastApply {
		if a.State == ApplyFailed {
			st.ApplyFailed = append(st.ApplyFailed, a.Component)
		}
	}
	s.mu.Unlock()
	if vs, err := s.Versions(); err == nil {
		st.Versions = len(vs)
	}
	return st
}

// issuesOut drops the details of issues of keys that are not plain (and of unknown keys).
func (s *Store) issuesOut(in []Issue) []IssueOut {
	out := make([]IssueOut, 0, len(in))
	for _, is := range in {
		o := IssueOut{Key: migrate.ShownText(is.Key), Code: is.Code, Line: is.Line, Severity: is.Severity}
		if k, ok := s.opts.Table.Lookup(is.Key); ok && k.Class == schema.ClassPlain {
			o.Details = is.Details
		}
		out = append(out, o)
	}
	return out
}

// Verb names and limits (F-04c 3.10.1).
const (
	VerbGet       = "config.get"
	VerbStatus    = "config.status"
	VerbImport    = "config.import"
	ImportFrame   = 1536 << 10
	componentPriv = "priv"
)

// GetAnswer is config.get's answer: every key's canonical text; a secret as "set" or "unset",
// except the keys the wiring lets the peer's component read.
type GetAnswer struct {
	Run     string            `json:"run"`
	Counter uint64            `json:"counter"`
	State   string            `json:"state"`
	Values  map[string]string `json:"values"`
}

// Verbs are the store's verbs. secretReaders names, per component, the secret keys it may read
// in clear through config.get (F-04d 4.9.2's ComponentOf decides the peer's components).
func (s *Store) Verbs(secretReaders map[string][]string) []ipc.Verb {
	return []ipc.Verb{
		{Spec: ipc.Spec{Name: VerbGet, Callers: ipc.Callers{AnyComponent: true}},
			Handle: func(_ context.Context, req *ipc.Request) (any, error) { return s.get(req.Peer, secretReaders), nil }},
		{Spec: ipc.Spec{Name: VerbStatus, Callers: ipc.Callers{AnyComponent: true}},
			Handle: func(context.Context, *ipc.Request) (any, error) { return s.Status(), nil }},
		{Spec: ipc.Spec{Name: VerbImport, Callers: ipc.Callers{Components: []string{componentPriv}}, MaxFrame: ImportFrame},
			Handle: s.handleImport},
		s.HandoverVerb(),
	}
}

func (s *Store) get(peer ipc.Peer, secretReaders map[string][]string) GetAnswer {
	snap := s.Snapshot()
	state, _ := snap.State()
	ans := GetAnswer{Run: snap.ID().Run, Counter: snap.ID().Counter, State: string(state), Values: map[string]string{}}
	for _, k := range s.opts.Table.Keys() {
		if k.Class != schema.ClassSecret {
			if v, ok := snap.Get(k.Name); ok {
				ans.Values[k.Name] = v
			}
			continue
		}
		sec := snap.Secret(k.Name)
		ans.Values[k.Name] = sec.String()
		if mayRead(peer, secretReaders, k.Name) {
			ans.Values[k.Name] = sec.Reveal()
		}
	}
	return ans
}

func mayRead(peer ipc.Peer, readers map[string][]string, key string) bool {
	for _, c := range peer.Components {
		if slices.Contains(readers[c], key) {
			return true
		}
	}
	return false
}

// ImportArgs are config.import's args (F-04c 3.10.2, B16).
type ImportArgs struct {
	Mode      string `json:"mode"`
	Channel   string `json:"channel"`
	TextB64   string `json:"text_b64"`
	RestoreID string `json:"restore_id,omitempty"`
}

// ImportAnswer names what an import did (names and codes only).
type ImportAnswer struct {
	Changed []string   `json:"changed"`
	Kept    []string   `json:"kept"`
	Refused []IssueOut `json:"refused"`
	Version string     `json:"version,omitempty"`
}

// handleImport serves config.import for the root component (O-F04-128, O-F04-176): the limits
// are checked on the encoded text before it is decoded.
func (s *Store) handleImport(ctx context.Context, req *ipc.Request) (any, error) {
	var a ImportArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	limit := MaxFileBytes
	if a.Mode == ModePartial {
		limit = MaxPartialBytes
	}
	if base64.StdEncoding.DecodedLen(len(a.TextB64)) > limit+2 {
		return nil, ipc.NewError(ipc.CodeRefused, codeTooLarge).WithReason(codeTooLarge)
	}
	text, err := base64.StdEncoding.Strict().DecodeString(a.TextB64)
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInvalid, "text_b64 is not base64")
	}
	if len(text) > limit {
		return nil, ipc.NewError(ipc.CodeRefused, codeTooLarge).WithReason(codeTooLarge)
	}
	res, err := s.Import(ctx, a.Mode, a.Channel, text, a.RestoreID)
	switch {
	case errors.Is(err, ErrInvalidPair), errors.Is(err, ErrRestoreID):
		return nil, ipc.NewError(ipc.CodeInvalid, "mode, channel or restore id not accepted")
	case err != nil:
		return nil, ipc.NewError(ipc.CodeRefused, "import refused").WithReason(firstCode(err))
	}
	return ImportAnswer{Changed: res.Changed, Kept: res.Kept, Refused: s.issuesOut(res.Refused), Version: res.Version}, nil
}

// firstCode is the code of a ValidationError ("save_failed" for any other error).
func firstCode(err error) string {
	var ve *ValidationError
	if errors.As(err, &ve) && len(ve.Issues) > 0 {
		return ve.Issues[0].Code
	}
	return codeSaveFail
}
