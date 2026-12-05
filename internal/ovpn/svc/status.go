//go:build !router

package svc

import (
	"bytes"
	"context"
	"encoding/json"

	"nmb/internal/ovpn"
	"nmb/internal/wg/ctlproto"
)

// Server states (data, never translated text).
const (
	StateNotInstalled = "not_installed"
	StateOff          = "off"
	StateRunning      = "running"
	StateFailed       = "failed"
)

// ClientStatus is a recorded client and, when OpenVPN answered, its session.
type ClientStatus struct {
	Client
	Online  *bool         `json:"online,omitempty"` // absent: the management socket did not answer
	Session *ovpn.Session `json:"session,omitempty"`
}

// Status is the server's state for the web page (REQ-RE-0122).
type Status struct {
	State      string         `json:"state"`
	Reason     string         `json:"reason,omitempty"`
	Settings   ovpn.Settings  `json:"settings"`
	Clients    []ClientStatus `json:"clients"`
	Forwarding Forwarding     `json:"forwarding"`
	DNSSource  string         `json:"dns_source"` // list: the settings' resolvers; box: the box's forwarder
}

// Status reads the state, the register and, while running, the sessions.
func (s *Service) Status(ctx context.Context) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Settings: s.Store.Settings(), Forwarding: s.fwd, DNSSource: DNSList, Clients: []ClientStatus{}}
	running := s.proc != nil && !exited(s.proc)
	switch {
	case s.Bin == "":
		st.State = StateNotInstalled
	case running:
		st.State = StateRunning
		if s.dnsSource != "" {
			st.DNSSource = s.dnsSource
		}
	case s.failed != "":
		st.State, st.Reason = StateFailed, s.failed
	default:
		st.State = StateOff
	}
	reg, err := s.Store.Register()
	if err != nil {
		st.Reason = "register_invalid"
		return st
	}
	var sess map[string]ovpn.Session
	if running && s.Mgmt != nil {
		c, cancel := s.Clock.WithTimeout(ctx, ovpn.MgmtTimeout)
		list, err := s.Mgmt.Status(c)
		cancel()
		if err == nil {
			sess = map[string]ovpn.Session{}
			for _, x := range list {
				sess[x.Name] = x
			}
		}
	}
	for _, c := range reg.Clients {
		cs := ClientStatus{Client: c}
		if sess != nil {
			x, on := sess[c.Name]
			cs.Online = &on
			if on {
				cs.Session = &x
			}
		}
		st.Clients = append(st.Clients, cs)
	}
	return st
}

// SetSettings takes new settings (the enabled switch is start/stop's); a running server is
// restarted with them, which drops its sessions.
func (s *Service) SetSettings(ctx context.Context, raw json.RawMessage) string {
	var v ovpn.Settings
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || d.More() || v.Check() != nil {
		return "invalid"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v.Enabled = s.Store.Settings().Enabled
	if s.Store.SaveSettings(v) != nil {
		return "state_write"
	}
	if s.proc == nil {
		return ""
	}
	s.stop(ctx)
	s.failed = s.start(ctx)
	return s.failed
}

// Reply is the control socket's answer.
type Reply = ctlproto.Reply

// Call runs one control request.
func (s *Service) Call(ctx context.Context, r ctlproto.Request) Reply {
	switch r.Verb {
	case "status":
		b, _ := json.Marshal(s.Status(ctx))
		return Reply{OK: true, Status: b}
	case "start":
		return codeReply(s.Start(ctx))
	case "stop":
		return codeReply(s.Stop(ctx, true))
	case "client.add":
		is, code := s.Add(r.Name, r.Endpoint)
		if code != "" {
			return codeReply(code)
		}
		b, _ := json.Marshal(is)
		return Reply{OK: true, Issued: b}
	case "client.delete":
		return codeReply(s.Delete(ctx, r.Name))
	case "settings.set":
		return codeReply(s.SetSettings(ctx, r.Settings))
	}
	return Reply{Code: "invalid"}
}

func codeReply(code string) Reply {
	t := code == ""
	return Reply{OK: t, Code: code, Applied: &t}
}
