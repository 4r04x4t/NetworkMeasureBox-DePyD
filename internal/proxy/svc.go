//go:build !router

package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Settings are the proxy's own stored settings (its state folder; set by nmbd over the socket).
type Settings struct {
	Enabled bool     `json:"enabled"`
	Port    uint16   `json:"port"`
	User    string   `json:"user"`
	Hash    string   `json:"hash"` // PHC; nmbd hashes, the proxy never sees the password
	Ports   []uint16 `json:"ports"`
}

// Bounds of the settings.
const (
	UserMax  = 64
	PortsMax = 8
)

// Check validates the settings (a running proxy needs a user and a hash: brief N-11p R-PROXY).
func (s Settings) Check() bool {
	if s.Port < 1024 || len(s.User) > UserMax || len(s.Hash) > 256 || len(s.Ports) == 0 || len(s.Ports) > PortsMax {
		return false
	}
	for _, p := range s.Ports {
		if p == 0 {
			return false
		}
	}
	for i := range len(s.User) {
		if c := s.User[i]; c <= 0x20 || c == ':' || c >= 0x7f {
			return false
		}
	}
	return !s.Enabled || (s.User != "" && s.Hash != "")
}

// DefaultSettings returns the defaults: off, port 8443, 443 only.
func DefaultSettings() Settings {
	return Settings{Port: DefaultPort, Ports: slices.Clone(DefaultPorts)}
}

// Store keeps the settings in a folder of the service (0700).
type Store struct{ Dir string }

// Load reads the settings; missing or bad is the default.
func (st Store) Load() Settings {
	f, err := os.OpenFile(filepath.Join(st.Dir, "settings.json"), os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- the service's own folder
	if err != nil {
		return DefaultSettings()
	}
	defer func() { _ = f.Close() }()
	var s Settings
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &s) != nil || !s.Check() {
		return DefaultSettings()
	}
	return s
}

// Save writes them atomically (0600).
func (st Store) Save(s Settings) error {
	b, _ := json.Marshal(s)
	p := filepath.Join(st.Dir, "settings.json")
	tmp := p + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- the service's own folder
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Segment is one owner network the proxy listens on: a link and the box's address there.
type Segment struct {
	Link string
	Addr netip.Addr
}

// Service runs the proxy on the owner segments while it is on.
type Service struct {
	Server   *Server
	Store    Store
	Segments func() []Segment // the owner networks now (lan.json)
	Bind     func(ctx context.Context, sg Segment, port uint16) (net.Listener, error)
	Tick     func() <-chan time.Time

	mu   sync.Mutex
	set  Settings
	lns  map[string]live
	open []string
}

// live is one open listener: closed at once when it goes (the port is free on return).
type live struct {
	cancel context.CancelFunc
	ln     net.Listener
}

func (l live) close() { l.cancel(); _ = l.ln.Close() }

// Load takes the stored settings.
func (v *Service) Load() {
	v.mu.Lock()
	v.set = v.Store.Load()
	v.mu.Unlock()
}

// Settings gives the settings in force.
func (v *Service) Settings() Settings {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.set
}

// Run follows the segments and the settings until ctx ends.
func (v *Service) Run(ctx context.Context) {
	v.follow(ctx)
	for {
		select {
		case <-ctx.Done():
			v.mu.Lock()
			for _, l := range v.lns {
				l.close()
			}
			v.lns, v.open = nil, nil
			v.mu.Unlock()
			return
		case <-v.Tick():
			v.follow(ctx)
		}
	}
}

func key(sg Segment, port uint16) string {
	return sg.Link + "|" + netip.AddrPortFrom(sg.Addr, port).String()
}

func (v *Service) follow(ctx context.Context) {
	v.mu.Lock()
	defer v.mu.Unlock()
	want := map[string]Segment{}
	if v.set.Enabled && v.set.User != "" && v.set.Hash != "" {
		for _, sg := range v.Segments() {
			want[key(sg, v.set.Port)] = sg
		}
	}
	if v.lns == nil {
		v.lns = map[string]live{}
	}
	for k, l := range v.lns {
		if _, ok := want[k]; !ok {
			l.close()
			delete(v.lns, k)
		}
	}
	for k, sg := range want {
		if _, ok := v.lns[k]; ok {
			continue
		}
		ln, err := v.Bind(ctx, sg, v.set.Port)
		if err != nil {
			v.Server.log("proxy_bind_failed")
			continue
		}
		lctx, cancel := context.WithCancel(ctx)
		v.lns[k] = live{cancel: cancel, ln: ln}
		go func() { _ = v.Server.Serve(lctx, ln) }()
	}
	v.open = v.open[:0]
	for k := range v.lns {
		v.open = append(v.open, k)
	}
	slices.Sort(v.open)
}

// Status is the record of the status verb.
type Status struct {
	Enabled    bool     `json:"enabled"`
	Configured bool     `json:"configured"`
	User       string   `json:"user"`
	Port       uint16   `json:"port"`
	Ports      []uint16 `json:"ports"`
	Listening  int      `json:"listening"` // the number of owner networks it listens on
	TLS        bool     `json:"tls"`       // never in this slice (owner Q4: a warning instead)
	Counters
}

// Status gives the status.
func (v *Service) Status() Status {
	v.mu.Lock()
	defer v.mu.Unlock()
	return Status{Enabled: v.set.Enabled, Configured: v.set.User != "" && v.set.Hash != "", User: v.set.User, Port: v.set.Port,
		Ports: slices.Clone(v.set.Ports), Listening: len(v.lns), Counters: v.Server.Stats()}
}

// Apply stores new settings; an empty hash keeps the stored one. It answers a code.
func (v *Service) Apply(ctx context.Context, s Settings) string {
	v.mu.Lock()
	if s.Hash == "" && s.User == v.set.User {
		s.Hash = v.set.Hash
	}
	if !s.Check() {
		v.mu.Unlock()
		return "invalid"
	}
	if err := v.Store.Save(s); err != nil {
		v.mu.Unlock()
		return "store_failed"
	}
	v.set = s
	v.mu.Unlock()
	v.follow(ctx)
	return ""
}

// BindTo listens on the segment's address, bound to its link (never the wildcard address).
func BindTo(ctx context.Context, sg Segment, port uint16) (net.Listener, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = unix.BindToDevice(int(fd), sg.Link) }); err != nil { // #nosec G115 -- a descriptor
			return err
		}
		return serr
	}}
	return lc.Listen(ctx, "tcp", netip.AddrPortFrom(sg.Addr, port).String())
}

// CtlRequest is the control socket's request (CtlReply its reply).
type CtlRequest struct {
	Verb     string    `json:"verb"` // status, settings.set
	Settings *Settings `json:"settings,omitempty"`
}

// CtlReply is the answer.
type CtlReply struct {
	OK     bool    `json:"ok"`
	Code   string  `json:"code,omitempty"`
	Status *Status `json:"status,omitempty"`
}

// CtlMax bounds a request line.
const CtlMax = 2048

// DecodeCtl reads one request strictly.
func DecodeCtl(line []byte) (CtlRequest, bool) {
	d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(line)))
	d.DisallowUnknownFields()
	var r CtlRequest
	if len(line) > CtlMax || d.Decode(&r) != nil || d.More() {
		return CtlRequest{}, false
	}
	return r, true
}

// Call runs one verb.
func (v *Service) Call(ctx context.Context, r CtlRequest) CtlReply {
	switch r.Verb {
	case "status":
		st := v.Status()
		return CtlReply{OK: true, Status: &st}
	case "settings.set":
		if r.Settings == nil {
			return CtlReply{Code: "invalid"}
		}
		if code := v.Apply(ctx, *r.Settings); code != "" {
			return CtlReply{Code: code}
		}
		st := v.Status()
		return CtlReply{OK: true, Status: &st}
	}
	return CtlReply{Code: "invalid"}
}

// CallCtl is nmbd's client.
func CallCtl(ctx context.Context, path string, r CtlRequest, deadline time.Time) (CtlReply, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return CtlReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(deadline)
	b, _ := json.Marshal(r)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return CtlReply{}, err
	}
	line, err := bufio.NewReaderSize(c, 64<<10).ReadSlice('\n')
	if err != nil {
		return CtlReply{}, err
	}
	var rep CtlReply
	if err := json.Unmarshal(line, &rep); err != nil {
		return CtlReply{}, err
	}
	if !rep.OK && rep.Code == "" {
		return rep, errors.New("proxy: refused")
	}
	return rep, nil
}
