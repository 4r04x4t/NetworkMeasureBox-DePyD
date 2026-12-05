//go:build !router

package fulld

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/tailscale"
	"nmb/internal/web/api/ts"
	"nmb/internal/web/server"
)

// Tailscale of the general build (package N-15g, brief docs/briefs/N-15g.md): the system
// tailscaled's LocalAPI, read by the web area ts.* and by nmbd --status, written by the area's
// changes (with nmbd as tailscaled's operator; without it every change answers forbidden).

// tailscaleArea registers the Tailscale area over the socket at path.
func tailscaleArea(path string) area {
	return func(srv *server.Server, p routerd.GeneralParts) error {
		a, err := ts.New(ts.Deps{Clock: p.Clock, Client: tailscale.New(path, p.Clock), Audit: p.Audit, WebPort: WebPort})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// tsSummary is what nmbd --status shows of Tailscale: the state and the counts; the login link
// only to root, while tailscaled waits for a login (TS-INSTALL: a box with no display).
type tsSummary struct {
	State       string  `json:"state"`
	Online      *bool   `json:"online"`
	IPv4        *string `json:"ipv4"`
	IPv6        *string `json:"ipv6"`
	DNSName     *string `json:"dns_name"`
	PeersCount  *int    `json:"peers"`
	PeersOnline *int    `json:"peers_online"`
	ExitNode    *string `json:"exit_node"`
	AdvExit     *bool   `json:"advertise_exit_node"`
	Routes      *int    `json:"advertised_routes"`
	AcceptRts   *bool   `json:"accept_routes"`
	LoginURL    *string `json:"login_url,omitempty"`
}

// readTailscale is the summary from the socket at path, within tailscale.ReadTimeout; withLink:
// the login link too (root's --status only).
func readTailscale(path string, clk clock.Clock, withLink bool) tsSummary {
	ctx, cancel := clk.WithTimeout(context.Background(), tailscale.ReadTimeout)
	defer cancel()
	st, err := tailscale.New(path, clk).Read(ctx, clk.Wall(), withLink)
	switch {
	case errors.Is(err, tailscale.ErrNotRunning):
		return tsSummary{State: tailscale.StateNotRunning}
	case err != nil:
		return tsSummary{State: tailscale.StateError}
	}
	s := tsSummary{State: st.State, Online: st.Online, IPv4: st.IPv4, IPv6: st.IPv6, DNSName: st.DNSName,
		PeersCount: st.PeersCount, PeersOnline: st.PeersOnline, ExitNode: st.ExitNode, LoginURL: st.LoginURL}
	if p := st.Prefs; p != nil {
		n := len(p.AdvertiseRoutes)
		s.AdvExit, s.Routes, s.AcceptRts = &p.AdvertiseExitNode, &n, &p.AcceptRoutes
		if s.ExitNode == nil {
			s.ExitNode = p.ExitNodeID
		}
	}
	return s
}

// line is the plain form: "tailscale: <state> key=value ..." with the known values only.
func (s tsSummary) line() string {
	var b strings.Builder
	b.WriteString("tailscale: " + s.State)
	str := func(k string, v *string) {
		if v != nil {
			fmt.Fprintf(&b, " %s=%s", k, *v)
		}
	}
	str("ipv4", s.IPv4)
	str("ipv6", s.IPv6)
	str("name", s.DNSName)
	if s.Online != nil {
		fmt.Fprintf(&b, " online=%t", *s.Online)
	}
	if s.PeersCount != nil && s.PeersOnline != nil {
		fmt.Fprintf(&b, " peers=%d/%d", *s.PeersOnline, *s.PeersCount)
	}
	str("exit_node", s.ExitNode)
	if s.AdvExit != nil {
		fmt.Fprintf(&b, " advertise_exit_node=%t routes=%d accept_routes=%t", *s.AdvExit, *s.Routes, *s.AcceptRts)
	}
	str("login", s.LoginURL)
	return b.String() + "\n"
}

// WithMember adds one member to the status client's answer: line to the plain form, the JSON
// value under name to the object. An answer that is not one JSON object is left as it is.
func WithMember(answer []byte, name string, value any, line string, asJSON bool) []byte {
	if len(answer) == 0 {
		return answer
	}
	if !asJSON {
		return append(bytes.Clone(answer), []byte(line)...)
	}
	body := bytes.TrimRight(answer, "\n")
	if len(body) < 2 || body[0] != '{' || body[len(body)-1] != '}' {
		return answer
	}
	v, err := json.Marshal(value)
	if err != nil {
		return answer
	}
	sep := ","
	if bytes.Equal(body, []byte("{}")) {
		sep = ""
	}
	key, _ := json.Marshal(name)
	out := append(bytes.Clone(body[:len(body)-1]), []byte(sep)...)
	out = append(append(append(out, key...), ':'), v...)
	return append(append(out, '}'), answer[len(body):]...)
}

// tailscaleOut adds the Tailscale summary to each Write of the status client's answer.
type tailscaleOut struct {
	to   io.Writer
	read func() tsSummary
	json bool
}

func (w *tailscaleOut) Write(p []byte) (int, error) {
	s := w.read()
	if _, err := w.to.Write(WithMember(p, "tailscale", s, s.line(), w.json)); err != nil {
		return 0, err
	}
	return len(p), nil
}
