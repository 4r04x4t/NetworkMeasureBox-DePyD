//go:build !router

// Package capweb is the packet capture area of the general build's web API (package G7b/G7c;
// Python /api/sniffer/{control,pcap,stats}). Owner only. nmbd holds no right to capture: it
// writes one small request file; nmb-capture (CAP_NET_RAW only) checks it again, captures and
// publishes its live status and the .pcap. The file is handed out once, by a POST with the
// password checked again, then deleted; a file not fetched is deleted after an hour.
package capweb

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	c "nmb/internal/capture"
	"nmb/internal/web/api/wg"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteGet      = "capture.get"
	RouteStart    = "capture.start"
	RouteStop     = "capture.stop"
	RouteDownload = "capture.download"
	base          = "/api/capture"
	auditEvent    = "web_capture_request"
	// liveFor: a running status not renewed for this long is a helper that ended without a word.
	liveFor     = 10 * time.Second
	maxPassword = 1024
)

// Deps are the area's outside parts.
type Deps struct {
	F      Folder
	Links  func() []string
	Random func(p []byte) error
	Now    func() time.Time
	Audit  func(event string, names []string)
	// After runs f after d (the sweep of a file not fetched); nil: only on requests.
	After func(d time.Duration, f func()) func() bool
}

// Folder is the capture folder as nmbd uses it.
type Folder interface {
	ReadStatus() (c.Status, error)
	WriteAtomic(name string, b []byte) error
	ReadSmall(name string, max int64) ([]byte, error)
	Rename(from, to string) error
	Remove(name string) error
	ModTime(name string) (time.Time, bool)
	Sweep(now time.Time) time.Duration
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the capture area.
type Area struct{ d Deps }

// New makes the area and sweeps once (a file left from before nmbd started).
func New(d Deps) (*Area, error) {
	if d.F == nil || d.Links == nil || d.Random == nil || d.Now == nil {
		return nil, errors.New("capture area: folder, links, random and clock are needed")
	}
	a := &Area{d: d}
	a.sweep()
	return a, nil
}

// sweep removes a file older than an hour and plans the next sweep while one is left.
func (a *Area) sweep() {
	if left := a.d.F.Sweep(a.d.Now()); left > 0 && a.d.After != nil {
		a.d.After(left+time.Second, a.sweep)
	}
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteStart, Method: http.MethodPost, Pattern: base + "/start", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 256,
			Body: []server.Field{
				{Name: "iface", Kind: server.KindStr, Required: true, Min: 1, Max: 15, Check: c.IfnameOK},
				{Name: "secs", Kind: server.KindInt, Required: true, Min: 1, Max: c.MaxSecs},
				{Name: "host", Kind: server.KindStr, Min: 2, Max: 45, Check: hostOK},
				{Name: "port", Kind: server.KindInt, Min: 1, Max: 65535},
				{Name: "proto", Kind: server.KindEnum, Enum: []string{c.ProtoTCP, c.ProtoUDP, c.ProtoICMP}}},
			Handler: a.serveStart},
		{ID: RouteStop, Method: http.MethodPost, Pattern: base + "/stop", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64, Handler: a.serveStop},
		{ID: RouteDownload, Method: http.MethodPost, Pattern: base + "/download", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 2048,
			Body:    []server.Field{{Name: "current_password", Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}},
			Handler: a.serveDownload},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func hostOK(s string) bool { _, err := c.NewFilter(s, 0, ""); return err == nil }

// View is the page's record: the newest capture (absent when none), the links, the limits and
// whether its file can be fetched, and until when.
type View struct {
	Capture *c.Status `json:"capture,omitempty"`
	Running bool      `json:"running"`
	File    bool      `json:"file"`
	Expires int64     `json:"expires,omitempty"`
	Links   []string  `json:"links"`
	MaxSecs int       `json:"max_secs"`
	MaxMB   int       `json:"max_mb"`
}

func (a *Area) view() View {
	now := a.d.Now()
	v := View{Links: a.d.Links(), MaxSecs: c.MaxSecs, MaxMB: c.MaxBytes / 1_000_000}
	if v.Links == nil {
		v.Links = []string{}
	}
	if st, err := a.d.F.ReadStatus(); err == nil {
		v.Capture = &st
		v.Running = running(st, now)
	}
	if mt, ok := a.d.F.ModTime(c.PcapName); ok && !v.Running && now.Sub(mt) < c.Keep {
		v.File, v.Expires = true, mt.Add(c.Keep).Unix()
	}
	return v
}

func running(st c.Status, now time.Time) bool {
	return st.State == c.StRunning && now.Sub(time.Unix(st.Updated, 0)) < liveFor
}

func (a *Area) serveGet(*server.Request) server.Answer {
	a.d.F.Sweep(a.d.Now())
	return server.Answer{Body: a.view()}
}

func (a *Area) serveStart(r *server.Request) server.Answer {
	w := c.Want{Action: c.ActStart, Iface: r.Body.Str("iface"), Secs: int(r.Body.Int("secs")), Host: r.Body.Str("host"),
		Port: int(r.Body.Int("port")), Proto: r.Body.Str("proto")}
	if !slices.Contains(a.d.Links(), w.Iface) {
		return refused("no_link", "iface", "the link is not one of the box's own")
	}
	if _, err := w.Filter(); err != nil {
		return refused("bad_filter", "port", "the filter is not valid")
	}
	if a.view().Running {
		return refused("busy", "iface", "a capture is running")
	}
	return a.request(w)
}

func (a *Area) serveStop(*server.Request) server.Answer {
	return a.request(c.Want{Action: c.ActStop})
}

func (a *Area) request(w c.Want) server.Answer {
	id := make([]byte, 8)
	if a.d.Random(id) != nil {
		return unavailable()
	}
	w.ID = hex.EncodeToString(id)
	b, _ := json.Marshal(w)
	if _, err := c.ParseWant(b); err != nil {
		return refused("bad_filter", "iface", "the request is not taken")
	}
	if a.d.F.WriteAtomic(c.WantName, b) != nil {
		return unavailable()
	}
	if a.d.Audit != nil {
		a.d.Audit(auditEvent, []string{w.Action})
	}
	if w.Action == c.ActStart && a.d.After != nil {
		a.d.After(time.Duration(w.Secs)*time.Second+c.Keep+time.Minute, a.sweep)
	}
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": w.ID, "view": a.view()}}
}

// serveDownload hands the file out once: the password checked again, the file claimed by a
// rename (a second request finds none), read, deleted.
func (a *Area) serveDownload(r *server.Request) server.Answer {
	if e := wg.LoginRefusal(r.Confirm([]byte(r.Body.Str("current_password")))); e != nil {
		return server.Answer{Err: e}
	}
	v := a.view()
	if !v.File || v.Capture == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeNotFound, Detail: "no capture file"}}
	}
	if a.d.F.Rename(c.PcapName, c.TakenName) != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeNotFound, Detail: "no capture file"}}
	}
	b, err := a.d.F.ReadSmall(c.TakenName, c.MaxBytes)
	_ = a.d.F.Remove(c.TakenName)
	if err != nil {
		return unavailable()
	}
	if a.d.Audit != nil {
		a.d.Audit(auditEvent, []string{"download"})
	}
	return server.Answer{Body: server.Document{Type: server.DocPCAP, FileName: "nmb-capture-" + v.Capture.ID + ".pcap", Bytes: b}}
}

func refused(reason, field, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: detail, Issues: []server.Issue{{Field: field, Code: reason}}}}
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the capture folder cannot be used"}}
}
