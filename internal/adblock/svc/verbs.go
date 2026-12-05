//go:build !router

package svc

import (
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"slices"
	"time"

	"nmb/internal/adblock/ctlproto"
	"nmb/internal/adblock/lists"
	"nmb/internal/adblock/serve"
	"nmb/internal/adblock/upstream"
)

// Request is one control call (ctlproto's form).
type Request = ctlproto.Request

// Reply is the real outcome (KF-0237).
type Reply struct {
	OK     bool          `json:"ok"`
	Code   string        `json:"code,omitempty"` // invalid, not_found, busy
	Status *Status       `json:"status,omitempty"`
	Log    *svclog.State `json:"log,omitempty"`
	Tail   *obslog.Page  `json:"tail,omitempty"`
	Stats  *serve.Report `json:"stats,omitempty"` // "stats" (G4b)
	// QueryLog is "querylog"'s page of entries (ADB-LISTS), newest first.
	QueryLog []serve.LogEntry `json:"querylog,omitempty"`
}

// Today is the day's counts; Share is null without queries (never 0).
type Today struct {
	serve.Counts
	Share *float64 `json:"blocked_share"`
	Since int64    `json:"counted_since_ts"`
}

// ListView is one preset with its terms and state.
type ListView struct {
	lists.Preset
	Enabled      bool   `json:"enabled"`
	Result       string `json:"result,omitempty"`
	Names        int    `json:"names"`
	LastOK       int64  `json:"last_ok_ts,omitempty"`
	RefusedUntil int64  `json:"refused_until_ts,omitempty"`
	Active       bool   `json:"active"` // enabled and not switched off (G4c)
}

// Status is the status record (brief N-12 4.8, the parts this slice has).
type Status struct {
	State     string           `json:"state"` // on, off, paused
	PausedTo  int64            `json:"paused_until_ts,omitempty"`
	Listening *LAN             `json:"listening"` // null: no trusted LAN (not router mode)
	Code      string           `json:"code,omitempty"`
	Upstreams []upstream.State `json:"upstreams"`
	Today     Today            `json:"today"`
	SetSize   int              `json:"set_size"`
	Lists     []ListView       `json:"lists"`
	Allow     []string         `json:"allow"`
	Deny      []string         `json:"deny"`
	Cache     int              `json:"cache_entries"`
	Updating  bool             `json:"updating"`
	ClientQPS int              `json:"client_qps"`
	Records   []Record         `json:"records"`
	AllowRx   []string         `json:"allow_regex"`
	DenyRx    []string         `json:"deny_regex"`
	QueryLog  bool             `json:"query_log"` // the query log keeps queries
}

// Call runs one verb.
func (s *Service) Call(r Request) Reply {
	if r.Verb == svclog.VerbTail {
		pg, code := s.LogSvc.Tail(r.Level, r.Q, r.Limit, r.After)
		if code != "" {
			return Reply{Code: code}
		}
		return Reply{OK: true, Tail: pg}
	}
	if svclog.IsVerb(r.Verb) {
		st, code := s.LogSvc.Answer(r.Verb, r.Level, r.Minutes, r.MaxMinutes, r.By)
		if code != "" {
			return Reply{Code: code}
		}
		return Reply{OK: true, Log: st}
	}
	return s.callVerb(r)
}

// callVerb runs one verb that is not a log verb.
func (s *Service) callVerb(r Request) Reply {
	switch r.Verb {
	case "status":
		st := s.Status()
		return Reply{OK: true, Status: &st}
	case "set_state":
		return s.setState(r.State)
	case "pause":
		return s.pause(r.Seconds)
	case "update":
		if !s.Update() {
			return Reply{Code: "busy"}
		}
		return Reply{OK: true}
	case "querylog":
		return Reply{OK: true, QueryLog: s.h.Log.Find(serve.Filter{Client: r.Addr, Name: r.Q, Limit: r.Limit})}
	case "querylog.set":
		return s.setQueryLog(r.Enabled)
	case "stats":
		st := s.h.Query.Report(s.Clock.Wall())
		return Reply{OK: true, Stats: &st}
	}
	return s.callSet(r)
}

// callSet runs one of the list, rule and record setters.
func (s *Service) callSet(r Request) Reply {
	switch r.Verb {
	case "lists.set":
		return s.setPreset(r.Preset, r.Enabled)
	case "rules.set":
		return s.setRule(r.Kind, r.Name, r.Enabled)
	case "client_qps.set":
		return s.setQPS(r.QPS)
	case "records.set":
		return s.setRecord(r.Name, r.Addr, r.Enabled)
	case "lists.active":
		return s.setActive(r.Preset, r.Enabled)
	}
	return Reply{Code: "invalid"}
}

func (s *Service) setState(v string) Reply {
	if v != "on" && v != "off" {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	s.st.Blocking, s.st.PausedTo = v == "on", 0
	s.mu.Unlock()
	s.rebuild()
	s.saveDay()
	return Reply{OK: true}
}

func (s *Service) pause(sec int) Reply {
	if sec < 1 || sec > MaxPause {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	s.st.Blocking, s.st.PausedTo = true, s.Clock.Wall().Add(time.Duration(sec)*time.Second).Unix()
	s.mu.Unlock()
	s.rebuild()
	s.saveDay()
	return Reply{OK: true}
}

func (s *Service) setPreset(id string, on *bool) Reply {
	if _, ok := lists.PresetByID(id); !ok || on == nil {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	i := slices.IndexFunc(s.st.Lists, func(l ListState) bool { return l.ID == id })
	switch {
	case *on && i < 0:
		s.st.Lists = append(s.st.Lists, ListState{ID: id})
	case !*on && i >= 0:
		s.st.Lists = slices.Delete(s.st.Lists, i, i+1)
	}
	s.mu.Unlock()
	if !*on {
		s.Store.DropNames(id)
	}
	s.rebuild()
	s.saveDay()
	if *on {
		s.Update()
	}
	return Reply{OK: true}
}

// MaxRules bounds each of the owner's allow and deny lists.
const MaxRules = maxRules

// setRule adds or removes one of the owner's names (brief N-12 4.3: allow before deny before the
// lists, a name covers the names below it) or patterns (ADB-LISTS). A name is read by
// lists.RuleName ("*.example.com" is example.com and below), a pattern by match.Regex.
func (s *Service) setRule(kind, name string, on *bool) Reply {
	if on != nil && (kind == kindAllowRegex || kind == kindDenyRegex) {
		return s.setRegex(kind, name, *on)
	}
	name, ok := lists.RuleName(name)
	if (kind != kindAllow && kind != kindDeny) || on == nil || !ok {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	rules := &s.st.Allow
	if kind == kindDeny {
		rules = &s.st.Deny
	}
	full := !setName(rules, name, *on)
	s.mu.Unlock()
	if full {
		return Reply{Code: "full"}
	}
	s.rebuild()
	s.saveDay()
	return Reply{OK: true}
}

// setName adds (sorted) or removes name in rules; false when it would be added to a full list.
func setName(rules *[]string, name string, on bool) bool {
	i := slices.Index(*rules, name)
	switch {
	case on && i < 0 && len(*rules) >= MaxRules:
		return false
	case on && i < 0:
		*rules = append(*rules, name)
		slices.Sort(*rules)
	case !on && i >= 0:
		*rules = slices.Delete(*rules, i, i+1)
	}
	return true
}

// Status is the newest status.
func (s *Service) Status() Status {
	s.mu.Lock()
	st, since, busy := s.st, s.since, s.busy
	s.mu.Unlock()
	c := s.h.Stats.Snapshot()
	out := Status{State: "off", Upstreams: s.pool.States(), Today: Today{Counts: c, Since: since.Unix()}, Cache: s.h.Cache.Len(), Updating: busy}
	if c.Queries > 0 {
		v := float64(c.Blocked) / float64(c.Queries)
		out.Today.Share = &v
	}
	if p := s.h.Policy.Load(); p != nil && p.Rules != nil {
		out.SetSize = p.Rules.List.Len()
	}
	s.stateOf(&out, st)
	out.ClientQPS = clientQPS(st)
	out.Lists = views(st.Lists)
	out.Allow, out.Deny = append([]string{}, st.Allow...), append([]string{}, st.Deny...)
	out.Records = append([]Record{}, st.Records...)
	out.AllowRx, out.DenyRx = append([]string{}, st.AllowRegex...), append([]string{}, st.DenyRegex...)
	out.QueryLog = s.h.Log.On()
	if l, failed := s.ls.where(); l.Link != "" {
		out.Listening = &l
	} else if failed {
		out.Code = "listener_error"
	}
	if out.Code == "" && !slices.ContainsFunc(out.Upstreams, func(u upstream.State) bool { return u.State != "skipped" }) {
		out.Code = "no_upstream"
	}
	return out
}

func (s *Service) stateOf(out *Status, st State) {
	switch {
	case !st.Blocking:
		out.State = "off"
	case st.PausedTo > s.Clock.Wall().Unix():
		out.State, out.PausedTo = "paused", st.PausedTo
	default:
		out.State = "on"
	}
}

func views(on []ListState) []ListView {
	out := make([]ListView, 0, len(lists.Presets))
	for _, p := range lists.Presets {
		v := ListView{Preset: p}
		if i := slices.IndexFunc(on, func(l ListState) bool { return l.ID == p.ID }); i >= 0 {
			l := on[i]
			v.Enabled, v.Result, v.Names, v.LastOK, v.RefusedUntil = true, l.Result, l.Names, l.LastOK, l.RefusedUntil
			v.Active = !l.Off
		}
		out = append(out, v)
	}
	return out
}
