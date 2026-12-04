//go:build !router

package svc

import (
	"context"

	"nmb/internal/ovpn"
)

// start brings openvpn up from the folder (mu held). Every step that fails leaves the server
// off and nothing open (fail closed); success only after the link is seen and marked.
func (s *Service) start(ctx context.Context) string {
	if s.Bin == "" || s.Runner == nil {
		return "not_installed"
	}
	if s.proc != nil && !exited(s.proc) {
		return ""
	}
	s.proc = nil
	if code := s.prepare(); code != "" {
		return code
	}
	c, cancel := s.Clock.WithTimeout(ctx, callBound)
	defer cancel()
	if s.Kernel != nil {
		if ok, err := s.Kernel.LinkExists(c, ovpn.Link); err != nil || ok {
			return "link_taken" // a foreign nmbovpn0 is never adopted
		}
	}
	p, err := s.Runner.Start(s.Store.path(fileConf))
	if err != nil {
		return "exec_failed"
	}
	s.proc = p
	if code := s.adopt(c); code != "" {
		s.stop(ctx)
		return code
	}
	set := s.Store.Settings()
	s.report(ctx, &set)
	return ""
}

// prepare makes the PKI, CRL, allow-list and server.conf (mu held).
func (s *Service) prepare() string {
	set := s.Store.Settings()
	if set.Check() != nil {
		return "settings_invalid"
	}
	now := s.Clock.Wall()
	p, err := ensurePKI(s.Store, s.Rand, now, s.log)
	if err != nil {
		return "pki_invalid"
	}
	reg, err := s.Store.Register()
	if err != nil {
		return "register_invalid"
	}
	if crlDue(s.Store, now) {
		if writeCRL(s.Store, p.CA, s.Rand, now, &reg) != nil || s.Store.SaveRegister(reg) != nil {
			return "crl_write"
		}
	}
	if syncCCD(s.Store, reg.Clients) != nil {
		return "ccd_write"
	}
	dns, src := s.pushedDNS(set)
	conf, err := ovpn.ServerConf{Settings: set, Dir: s.Store.Dir, Mgmt: s.MgmtPath, User: s.User, DNS: dns}.Write()
	if err != nil {
		return "conf_invalid"
	}
	s.dnsSource = src
	if s.Store.Write(fileConf, conf) != nil {
		return "conf_write"
	}
	return ""
}

// adopt waits for OpenVPN's tun link and gives it NMB's alias, so netd trusts it.
func (s *Service) adopt(ctx context.Context) string {
	if s.Kernel == nil {
		return ""
	}
	for waited := s.Clock.Mono(); ; {
		if exited(s.proc) {
			return "exited"
		}
		if ok, err := s.Kernel.LinkExists(ctx, ovpn.Link); err == nil && ok {
			if s.Kernel.Adopt(ctx, ovpn.Link, ovpn.LinkAlias) != nil {
				return "link_alias"
			}
			return ""
		}
		if s.Clock.Mono().Sub(waited) > linkWait {
			return "no_link"
		}
		if s.Clock.Sleep(ctx, linkPoll) != nil {
			return "no_link"
		}
	}
}
