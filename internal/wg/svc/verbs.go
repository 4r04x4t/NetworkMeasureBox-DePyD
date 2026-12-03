//go:build !router

package svc

import (
	"context"
	"encoding/json"

	"nmb/internal/wg/ctlproto"
)

// Request is one control call (ctlproto's form).
type Request = ctlproto.Request

// Reply is ctlproto's reply.
type Reply = ctlproto.Reply

// Call runs one verb.
func (s *Service) Call(ctx context.Context, r Request) Reply {
	switch r.Verb {
	case "status":
		b, _ := json.Marshal(s.Status(ctx))
		return Reply{OK: true, Status: b}
	case "start", "stop":
		return s.toggle(ctx, r.Verb == "start")
	case "peer.add":
		out, code := s.Add(ctx, AddRequest{Name: r.Name, Endpoint: r.Endpoint, PublicKey: r.PublicKey})
		if code != "" {
			return Reply{Code: code}
		}
		b, _ := json.Marshal(out)
		return Reply{OK: true, Applied: &out.Applied, Issued: b}
	case "settings.set":
		c, ok := changeOf(r.Settings)
		if !ok {
			return Reply{Code: CodeInvalid}
		}
		applied, code := s.SetSettings(ctx, c)
		if code != "" {
			return Reply{Code: code}
		}
		return Reply{OK: true, Applied: &applied}
	case "peer.delete":
		applied, code := s.Delete(ctx, r.Name)
		if code != "" {
			return Reply{Code: code}
		}
		return Reply{OK: true, Applied: &applied}
	}
	return Reply{Code: "invalid"}
}

// toggle sets [wireguard] enabled and starts or stops the server (F-04e wg.toggle).
func (s *Service) toggle(ctx context.Context, on bool) Reply {
	s.mu.Lock()
	set := s.Store.Settings()
	set.Enabled = on
	err := s.Store.SaveSettings(set)
	s.mu.Unlock()
	if err != nil {
		return Reply{Code: "save_failed"}
	}
	code := ""
	if on {
		code = s.Start(ctx)
	} else {
		code = s.Stop(ctx)
	}
	if code != "" {
		return Reply{Code: code}
	}
	return Reply{OK: true}
}
