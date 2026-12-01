package config

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"

	"nmb/internal/config/ini"
	"nmb/internal/config/migrate"
	"nmb/internal/config/schema"
	"nmb/internal/config/value"
	"nmb/internal/ipc"
	"nmb/internal/pwhash"
)

// The migration writes of brief 3.10 (F-04a 3.11.1, 3.11.4, 3.5.27, 3.5.8): the admin password
// hash, the schedule shorthand conversion and the uplink-trust fold in one save with channel and
// reason migration at the start-up step of a writing store; and the bridge form of the agent
// lines that config.bridge_handover asks for (O-F04-188).

const (
	channelMigration = "migration"
	keyTrust         = "uplink_trust.networks"
	keyUserAgent     = "speedtest.user_agent"
	keyUserAgentMode = "speedtest.user_agent_mode"
	typeCron         = "cron"
	// VerbBridgeHandover is the root component's request before a switch back to Python writes.
	VerbBridgeHandover = "config.bridge_handover"
)

// TrustSource is N-02's netd.trust_migrated as the wiring calls it: the answer bytes and
// whether the socket's owner is netd's user (F-04d 4.9.2; checked by the caller through the
// root handle). KnownState says whether a state id is a known state with a native netd.
type TrustSource struct {
	Call       func(context.Context) (answer []byte, ownerIsNetd bool, err error)
	KnownState func(string) bool
}

// errTrustPeer refuses an answer from a socket netd does not own.
var errTrustPeer = errors.New("config: the trust answer did not come from netd")

// rawValues are the texts of the file as the reader found them.
func rawValues(doc *ini.Doc) migrate.Values {
	v := migrate.Values{}
	for _, sec := range doc.Sections() {
		for _, o := range doc.Options(sec) {
			v[sec+"."+o.Key] = o.Value
		}
	}
	return v
}

// migrationSave runs the migration writes once at start-up; nothing to do writes nothing.
func (s *Store) migrationSave(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.read()
	if cur.state != StateOK {
		return
	}
	doc := ini.Parse(cur.text)
	edits := s.adminEdits(rawValues(doc))
	edits = append(edits, s.scheduleEdits(doc)...)
	edits = append(edits, s.trustEdits(ctx, doc)...)
	if len(edits) == 0 {
		return
	}
	if _, err := s.writeLocked(ctx, channelMigration, channelMigration, linePlan(edits)); err != nil {
		s.emit("config_invalid", channelMigration, nil)
	}
}

// adminEdits: a plain admin password the reader accepts and no hash gets its pwhash hash.
func (s *Store) adminEdits(v migrate.Values) []ini.Edit {
	if !migrate.AdminHashNeeded(v) {
		return nil
	}
	plain, _ := v.Get(migrate.KeyAdminPlain)
	h, err := pwhash.Hash(plain, rand.Reader)
	if err != nil {
		return nil
	}
	return []ini.Edit{{Section: "web", Key: "admin_password_hash", Value: h}}
}

// scheduleEdits converts schedule shorthand the cron type refuses (brief 3.6).
func (s *Store) scheduleEdits(doc *ini.Doc) []ini.Edit {
	var out []ini.Edit
	words := migrate.DefaultScheduleWords()
	for _, k := range s.opts.Table.Keys() {
		if k.Type != typeCron {
			continue
		}
		o, ok := doc.Get(k.Section, k.Key)
		if !ok || o.Value == "" || checkOK(k, o.Value) {
			continue
		}
		if c := words.ConvertSchedule(o.Value); c.Converted {
			out = append(out, ini.Edit{Section: k.Section, Key: k.Key, Value: c.New})
			s.emit("config_migrated", channelMigration, []string{k.Name})
		}
	}
	return out
}

func checkOK(k schema.Key, v string) bool {
	r := value.Check(k, v)
	return r.OK && len(r.Problems) == 0
}

// trustEdits folds netd's migrated trust into [uplink_trust] networks (3.5.27, O-F04-159).
func (s *Store) trustEdits(ctx context.Context, doc *ini.Doc) []ini.Edit {
	if s.opts.Trust.Call == nil {
		return nil
	}
	data, owner, err := s.opts.Trust.Call(ctx)
	if err == nil && !owner {
		err = errTrustPeer
	}
	var ans migrate.TrustAnswer
	if err == nil {
		ans, err = migrate.ParseTrustAnswer(data, s.opts.Trust.KnownState)
	}
	if err != nil {
		s.emit("config_trust_fold_refused", channelMigration, nil)
		return nil
	}
	var current []migrate.TrustEntry
	if o, ok := doc.Get("uplink_trust", "networks"); ok && o.Value != "" {
		if json.Unmarshal([]byte(o.Value), &current) != nil {
			return nil
		}
	}
	fold := migrate.FoldTrust(current, ans)
	if fold.Full {
		s.emit("config_trust_fold_full", channelMigration, []string{keyTrust})
		return nil
	}
	if len(fold.Added) == 0 {
		return nil
	}
	text, err := migrate.EncodeTrust(fold.Networks)
	if err != nil {
		return nil
	}
	return []ini.Edit{{Section: "uplink_trust", Key: "networks", Value: strings.TrimSpace(text)}}
}

// linePlan applies line edits and checks that each line reads back as written (keys the
// value table does not hold, like the removed user_agent_mode, are checked on the lines).
func linePlan(edits []ini.Edit) plan {
	return func(cur reading) ([]byte, []string, bool, error) {
		text, normalised := ini.Parse(cur.text).Apply(edits)
		doc := ini.Parse(text)
		for _, e := range edits {
			o, ok := doc.Get(e.Section, e.Key)
			if ok == e.Remove || (!e.Remove && o.Value != e.Value) {
				return nil, nil, false, errors.New("config: a migration line did not read back")
			}
		}
		return text, changedNames(edits), normalised, nil
	}
}

// BridgeHandover writes the bridge form of the agent lines before a switch back to a state in
// which Python writes nmb.conf (brief 3.9): a custom value set → user_agent_mode = custom and
// the value; else nmb_identity and the own identity text for Python. Channel and reason
// migration, through the normal save.
func (s *Store) BridgeHandover(ctx context.Context) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(ctx, channelMigration, channelMigration, func(cur reading) ([]byte, []string, bool, error) {
		doc := ini.Parse(cur.text)
		custom := ""
		m, hasMode := doc.Get("speedtest", "user_agent_mode")
		if o, ok := doc.Get("speedtest", "user_agent"); ok && (!hasMode || strings.EqualFold(strings.TrimSpace(m.Value), migrate.ModeCustom)) {
			custom = o.Value // the native form: a set user_agent is the custom value
		}
		lines := migrate.LinesForSet(custom, false, true, "NetworkMeasureBox/"+s.opts.Version+" (python)")
		edits := []ini.Edit{
			{Section: "speedtest", Key: "user_agent_mode", Value: lines.Mode},
			{Section: "speedtest", Key: "user_agent", Value: lines.Value},
		}
		return linePlan(edits)(cur)
	})
}

// HandoverVerb serves config.bridge_handover for the root component only.
func (s *Store) HandoverVerb() ipc.Verb {
	return ipc.Verb{Spec: ipc.Spec{Name: VerbBridgeHandover, Callers: ipc.Callers{Components: []string{componentPriv}}},
		Handle: func(ctx context.Context, _ *ipc.Request) (any, error) {
			if _, err := s.BridgeHandover(ctx); err != nil {
				return nil, ipc.NewError(ipc.CodeUnavailable, "handover not written").WithReason(firstCode(err))
			}
			return map[string]string{"result": "ok"}, nil
		}}
}

// agentForward rewrites the bridge form of the agent lines to the native form at the start-up
// step of a writing store without a Python reader (brief 3.9): the mode line goes, user_agent
// stays only as a custom value. Its own save with channel and reason migration (O-F04-188).
func (s *Store) agentForward(ctx context.Context) {
	if !s.Mode().Writes || s.Mode().PythonReader {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.read()
	if cur.state != StateOK {
		return
	}
	doc := ini.Parse(cur.text)
	m, ok := doc.Get("speedtest", "user_agent_mode")
	word := strings.ToLower(strings.TrimSpace(m.Value))
	if !ok || (word != migrate.ModeNMBIdentity && word != migrate.ModeCustom) {
		return
	}
	edits := []ini.Edit{{Section: "speedtest", Key: "user_agent_mode", Remove: true}}
	if word == migrate.ModeNMBIdentity {
		edits = append(edits, ini.Edit{Section: "speedtest", Key: "user_agent", Remove: true})
	}
	if _, err := s.writeLocked(ctx, channelMigration, channelMigration, linePlan(edits)); err != nil {
		s.emit("config_invalid", channelMigration, nil)
	}
}
