//go:build !router

package svc

import (
	"context"
	"errors"

	"nmb/internal/ovpn"
)

// Issued is the answer of client.add: the profile, shown once.
type Issued struct {
	Name    string `json:"name"`
	Profile string `json:"profile"`
}

// Add issues a client certificate and returns its profile once (REQ-CL-0393: the name is
// recorded before any profile exists). endpoint "" takes the settings' public endpoint; with
// neither the client is refused (no placeholder address, brief N-14 3).
func (s *Service) Add(name, endpoint string) (Issued, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ovpn.CheckName(name); err != nil {
		return Issued{}, err.Error()
	}
	set := s.Store.Settings()
	if endpoint == "" {
		endpoint = set.PublicEndpoint
	}
	host, port, ok := ovpn.ParseEndpoint(endpoint, set.Port)
	if endpoint == "" || !ok {
		return Issued{}, "no_endpoint"
	}
	reg, err := s.Store.Register()
	if err != nil {
		return Issued{}, "register_invalid"
	}
	for _, c := range reg.Clients {
		if c.Name == name {
			return Issued{}, "exists"
		}
	}
	if len(reg.Clients) >= maxEntries {
		return Issued{}, "full"
	}
	now := s.Clock.Wall()
	p, err := ensurePKI(s.Store, s.Rand, now, s.log)
	if err != nil {
		return Issued{}, "pki_invalid"
	}
	is, err := p.CA.IssueClient(s.Rand, now, name)
	if err != nil {
		return Issued{}, "issue_failed"
	}
	kp, err := ovpn.KeyPEM(is.Key)
	if err != nil {
		return Issued{}, "issue_failed"
	}
	prof, err := ovpn.Profile(ovpn.ProfileIn{Name: name, Host: host, Port: port, Proto: set.Proto,
		CA: ovpn.CertPEM(p.CA.Cert), Cert: ovpn.CertPEM(is.Cert), Key: kp, TLSCrypt: p.TLSCrypt})
	if err != nil {
		return Issued{}, "profile_failed"
	}
	reg.Clients = append(reg.Clients, Client{Name: name, Serial: is.Cert.SerialNumber.Text(16),
		Created: now.Unix(), NotAfter: is.Cert.NotAfter.Unix()})
	if s.Store.SaveRegister(reg) != nil || syncCCD(s.Store, reg.Clients) != nil {
		return Issued{}, "state_write"
	}
	s.log("ovpn_client_added " + name)
	return Issued{Name: name, Profile: string(prof)}, ""
}

// Delete revokes a client: its serial goes on the CRL, its allow-list file goes and its
// session is killed; other clients stay connected (REQ-RM-1132, REQ-CL-0394).
func (s *Service) Delete(ctx context.Context, name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ovpn.CheckName(name); err != nil {
		return err.Error()
	}
	reg, err := s.Store.Register()
	if err != nil {
		return "register_invalid"
	}
	i := -1
	for j, c := range reg.Clients {
		if c.Name == name {
			i = j
		}
	}
	if i < 0 {
		return "not_found"
	}
	now := s.Clock.Wall()
	reg.Revoked = append(reg.Revoked, Revocation{Serial: reg.Clients[i].Serial, At: now.Unix()})
	reg.Clients = append(reg.Clients[:i], reg.Clients[i+1:]...)
	p, err := ensurePKI(s.Store, s.Rand, now, s.log)
	if err != nil {
		return "pki_invalid"
	}
	if syncCCD(s.Store, reg.Clients) != nil || writeCRL(s.Store, p.CA, s.Rand, now, &reg) != nil || s.Store.SaveRegister(reg) != nil {
		return "state_write"
	}
	s.log("ovpn_client_revoked " + name)
	if s.Mgmt != nil && s.proc != nil && !exited(s.proc) {
		c, cancel := s.Clock.WithTimeout(ctx, ovpn.MgmtTimeout)
		defer cancel()
		if _, err := s.Mgmt.Kill(c, name); err != nil && !errors.Is(err, context.Canceled) {
			s.log("ovpn_kill_failed " + name) // revoked anyway: the CRL refuses its next renegotiation
		}
	}
	return ""
}
