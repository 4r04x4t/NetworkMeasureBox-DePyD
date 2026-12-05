//go:build !router

// Package svc is nmb-iperf3.service (package G3c): it keeps the owner's on/off, runs the
// iPerf3 server of internal/iperfsrv on port 5201 while on, tells nmb-netd so (which opens the
// port on the owner's side only) and answers nmbd on its control socket. Off by default.
package svc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/iperfsrv"
	"nmb/internal/iperfsrv/ctlproto"
	"nmb/internal/netd/firewall"
	"nmb/internal/statefile/strictjson"
)

// Port is the server's port: upstream's default, the one netd's firewall knows.
const Port = firewall.PortIperf3

// reportEvery: netd is told the state again this often (it may have restarted).
const reportEvery = time.Minute

// Store keeps on/off in Dir (the unit's StateDirectory).
type Store struct{ Dir string }

const (
	stateName = "state.json"
	stateForm = "nmb-iperf3/1"
	stateMax  = 256
)

type stateFile struct {
	Format string `json:"format"`
	On     bool   `json:"on"`
}

// Load is the kept state; a missing or damaged file is off.
func (s Store) Load() bool {
	f, err := os.Open(filepath.Join(s.Dir, stateName)) // #nosec G304 -- the service's own folder
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, stateMax+1))
	var st stateFile
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err != nil || len(b) > stateMax || strictjson.Check(b, strictjson.DefaultDepth) != nil || d.Decode(&st) != nil || st.Format != stateForm {
		return false
	}
	return st.On
}

// Save writes the state atomically (0600).
func (s Store) Save(on bool) error {
	b, _ := json.Marshal(stateFile{Format: stateForm, On: on}) // plain types
	p := filepath.Join(s.Dir, stateName)
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// Netd tells nmb-netd whether the server listens; it answers a ctlproto.Firewall* state.
type Netd func(ctx context.Context, open bool) string

// Service is the unit's state.
type Service struct {
	Clock  clock.Clock
	Store  Store
	Netd   Netd
	Listen func(ctx context.Context) (net.Listener, error)
	Server *iperfsrv.Server
	Logf   func(code string)

	mu     sync.Mutex
	run    context.Context // Run's: the listener lives with it, not with a control call
	on     bool
	ln     net.Listener
	served chan struct{}
	fw     string
}

func (v *Service) log(code string) {
	if v.Logf != nil {
		v.Logf(code)
	}
}

// Start takes the kept state and puts it in force; ctx is the service's life. Call it once,
// before Run and before any control call.
func (v *Service) Start(ctx context.Context) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.run = ctx
	v.on = v.Store.Load()
	v.apply()
}

// Run tells netd the state again every minute until ctx ends; the listener closes then.
func (v *Service) Run(ctx context.Context) {
	tk := v.Clock.NewTicker(reportEvery)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			v.mu.Lock()
			v.on = false
			v.close()
			v.mu.Unlock()
			return
		case <-tk.C():
			v.mu.Lock()
			v.apply()
			v.mu.Unlock()
		}
	}
}

// netdBound bounds one report to netd.
const netdBound = 5 * time.Second

// apply opens or closes the listener as the state asks, then tells netd; mu is held and Run
// has started.
func (v *Service) apply() {
	ctx := v.run
	if v.on && v.ln == nil {
		ln, err := v.Listen(ctx)
		if err != nil {
			v.log("iperf3_listen_failed")
		} else {
			v.ln, v.served = ln, make(chan struct{})
			go func(done chan struct{}) { _ = v.Server.Serve(ctx, ln); close(done) }(v.served)
			v.log("iperf3_listening")
		}
	}
	if !v.on {
		v.close()
	}
	if v.Netd != nil {
		c, cancel := v.Clock.WithTimeout(ctx, netdBound)
		v.fw = v.Netd(c, v.ln != nil)
		cancel()
	}
}

// close ends the listener and waits for Serve (a running test ends with it).
func (v *Service) close() {
	if v.ln == nil {
		return
	}
	_ = v.ln.Close()
	<-v.served
	v.ln, v.served = nil, nil
	v.log("iperf3_stopped")
}

// Status is the state and the counts.
func (v *Service) Status() ctlproto.Status {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.status()
}

func (v *Service) status() ctlproto.Status {
	st := v.Server.Stats()
	state := ctlproto.StateOff
	if v.on {
		state = ctlproto.StateOn
	}
	return ctlproto.Status{State: state, Listening: v.ln != nil, Port: Port, Firewall: v.fw, Tests: st.Tests, Failed: st.Failed,
		Busy: st.Busy, Refused: st.Refused, Running: st.Running, LastEndTS: st.LastEndTS, LastCode: st.LastCode}
}

// Call answers one control request (after Run has started).
func (v *Service) Call(r ctlproto.Request) ctlproto.Reply {
	switch {
	case r.Verb == ctlproto.VerbStatus && r.State == "":
		st := v.Status()
		return ctlproto.Reply{OK: true, Status: &st}
	case r.Verb == ctlproto.VerbSet && (r.State == ctlproto.StateOn || r.State == ctlproto.StateOff):
		return v.set(r.State == ctlproto.StateOn)
	}
	return ctlproto.Reply{Code: "invalid"}
}

func (v *Service) set(on bool) ctlproto.Reply {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.Store.Save(on); err != nil {
		return ctlproto.Reply{Code: "store_failed"}
	}
	v.on = on
	v.apply()
	st := v.status()
	if on && v.ln == nil {
		return ctlproto.Reply{Code: "listen_failed", Status: &st}
	}
	return ctlproto.Reply{OK: true, Status: &st}
}
