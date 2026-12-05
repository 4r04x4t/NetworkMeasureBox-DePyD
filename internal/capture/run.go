//go:build !router

package capture

import (
	"errors"
	"io"
	"slices"
	"time"
)

// States and end codes of a capture (data; the page translates them).
const (
	StRunning = "running"
	StDone    = "done"
	StFailed  = "failed"
	StRefused = "refused"

	EndTime    = "time_limit"
	EndSize    = "size_limit"
	EndStopped = "stopped"

	ReasonBadRequest = "bad_request"
	ReasonNoLink     = "no_link"
	ReasonOpen       = "open_failed"
	ReasonRead       = "read_failed"
	ReasonWrite      = "write_failed"

	publishEvery = time.Second
)

// Count is the packets and bytes (on the wire) of one class.
type Count struct {
	Packets uint64 `json:"packets"`
	Bytes   uint64 `json:"bytes"`
}

// Status is what the helper publishes for nmbd: the newest capture, live while it runs.
type Status struct {
	ID      string           `json:"id"`
	State   string           `json:"state"`
	End     string           `json:"end,omitempty"`
	Reason  string           `json:"reason,omitempty"`
	Iface   string           `json:"iface,omitempty"`
	Host    string           `json:"host,omitempty"`
	Port    int              `json:"port,omitempty"`
	Proto   string           `json:"proto,omitempty"`
	Secs    int              `json:"secs,omitempty"`
	Started int64            `json:"started,omitempty"` // Unix seconds
	Updated int64            `json:"updated"`           // Unix seconds of this status
	Ended   int64            `json:"ended,omitempty"`
	Packets uint64           `json:"packets"`
	Bytes   uint64           `json:"bytes"`
	Classes map[string]Count `json:"classes"`
	Size    int64            `json:"size"` // the .pcap's bytes
}

// ErrTimeout is a Source's read that found nothing within its short wait.
var ErrTimeout = errors.New("capture: no packet yet")

// Source is the packet socket bound to one link (a fake in tests).
type Source interface {
	Read(buf []byte) (int, Meta, error)
	Close() error
}

// Deps are the helper's outside parts.
type Deps struct {
	Links   func() []string // the box's own links (not loopback)
	Open    func(iface string) (Source, error)
	Create  func() (io.WriteCloser, error) // the .pcap, replacing an old one
	Remove  func()                         // the .pcap removed (a capture that failed after it was made)
	Publish func(Status) error
	Stopped func(id string) bool // a stop request newer than id
	Now     func() time.Time
}

// Run handles one start request and publishes its status while it runs and at its end.
func Run(d Deps, w Want) Status {
	st := Status{ID: w.ID, State: StRunning, Iface: w.Iface, Host: w.Host, Port: w.Port, Proto: w.Proto, Secs: w.Secs,
		Classes: map[string]Count{}}
	f, err := w.Filter()
	switch {
	case err != nil || w.Action != ActStart:
		return d.finish(st, StRefused, ReasonBadRequest)
	case !slices.Contains(d.Links(), w.Iface):
		return d.finish(st, StRefused, ReasonNoLink)
	}
	src, err := d.Open(w.Iface)
	if err != nil {
		return d.finish(st, StFailed, ReasonOpen)
	}
	defer func() { _ = src.Close() }()
	out, err := d.Create()
	if err != nil {
		return d.finish(st, StFailed, ReasonWrite)
	}
	pw, err := NewPcapWriter(out, MaxBytes)
	if err != nil {
		_ = out.Close()
		d.Remove()
		return d.finish(st, StFailed, ReasonWrite)
	}
	start := d.Now()
	st.Started = start.Unix()
	st.Size = pw.Size()
	_ = d.publish(&st)
	end, reason := d.loop(src, pw, f, &st, start.Add(time.Duration(w.Secs)*time.Second))
	if cerr := out.Close(); cerr != nil && reason == "" {
		reason = ReasonWrite
	}
	if reason != "" {
		d.Remove()
		return d.finish(st, StFailed, reason)
	}
	st.End = end
	return d.finish(st, StDone, "")
}

// loop reads until the deadline, the size limit, a stop request or an error.
func (d Deps) loop(src Source, pw *PcapWriter, f Filter, st *Status, deadline time.Time) (end, reason string) {
	buf := make([]byte, pcapSnap)
	next := d.Now().Add(publishEvery)
	for {
		now := d.Now()
		if !now.Before(deadline) {
			return EndTime, ""
		}
		if !now.Before(next) {
			if d.Stopped(st.ID) {
				return EndStopped, ""
			}
			_ = d.publish(st)
			next = now.Add(publishEvery)
		}
		n, m, err := src.Read(buf)
		if errors.Is(err, ErrTimeout) {
			continue
		}
		if err != nil {
			return "", ReasonRead
		}
		data := buf[:min(n, len(buf))]
		p := Parse(m.Ether, data)
		if !f.Match(p) {
			continue
		}
		if err := pw.Write(now, m, data); errors.Is(err, ErrFull) {
			return EndSize, ""
		} else if err != nil {
			return "", ReasonWrite
		}
		st.add(p.Class, uint64(max(m.Orig, n, 0)))
		st.Size = pw.Size()
	}
}

func (st *Status) add(class string, bytes uint64) {
	c := st.Classes[class]
	c.Packets++
	c.Bytes += bytes
	st.Classes[class] = c
	st.Packets++
	st.Bytes += bytes
}

func (d Deps) publish(st *Status) error {
	st.Updated = d.Now().Unix()
	return d.Publish(*st)
}

func (d Deps) finish(st Status, state, reason string) Status {
	st.State, st.Reason = state, reason
	st.Ended = d.Now().Unix()
	if state != StDone {
		st.End, st.Size = "", 0
	}
	_ = d.publish(&st)
	return st
}
