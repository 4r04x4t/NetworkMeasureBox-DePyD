//go:build !router

// Package liveqos serves GET /api/network/live-qos (owner only): live WAN throughput rates
// sampled from measuring-interface byte counter deltas (plus optional UPnP IGD WAN counters)
// and currently active LAN clients.
package liveqos

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/landev"
	"nmb/internal/netx"
	"nmb/internal/web/server"
)

// RouteGet is the route id of GET /api/network/live-qos.
const (
	RouteGet    = "network.live_qos"
	pathGet     = "/api/network/live-qos"
	minWindow   = 100 * time.Millisecond
	maxListSize = 64
)

// Deps are the live QoS endpoint's outside readers.
type Deps struct {
	Clock         clock.Clock
	MeasuringLink func(ctx context.Context) string
	Counters      func(link string) (netx.Counters, error)
	WANBytes      func(ctx context.Context) (uint64, bool)
	Clients       func(ctx context.Context) (landev.List, error)
}

// Registrar registers routes on the web server.
type Registrar interface{ Register(server.Route) error }

// Client summarizes one known LAN host for live monitoring.
type Client struct {
	IP     string `json:"ip"`
	Name   string `json:"name,omitempty"`
	Vendor string `json:"vendor,omitempty"`
	Source string `json:"name_source,omitempty"`
	Link   string `json:"link"`
	State  string `json:"state"`
}

// View is the JSON answer of GET /api/network/live-qos.
type View struct {
	Link           string   `json:"link"`
	RxBytes        *uint64  `json:"rx_bytes,omitempty"`
	TxBytes        *uint64  `json:"tx_bytes,omitempty"`
	RxBps          *float64 `json:"rx_bps,omitempty"`
	TxBps          *float64 `json:"tx_bps,omitempty"`
	TotalBps       *float64 `json:"total_bps,omitempty"`
	SampleWindowMs *int64   `json:"sample_window_ms,omitempty"`
	GatewayWANBps  *float64 `json:"gateway_wan_bps,omitempty"`
	ActiveClients  int      `json:"active_clients"`
	KnownClients   int      `json:"known_clients"`
	Clients        []Client `json:"clients"`
	ClientsState   string   `json:"clients_state,omitempty"`
	TS             int64    `json:"ts"`
}

// Area tracks previous counter samples and serves live QoS snapshots.
type Area struct {
	d         Deps
	mu        sync.Mutex
	hasPrev   bool
	prevLink  string
	prevRx    uint64
	prevTx    uint64
	prevAt    clock.Mono
	hasWAN    bool
	prevWAN   uint64
	prevWANAt clock.Mono
}

// New validates required dependencies and constructs an Area.
func New(d Deps) (*Area, error) {
	if d.Clock == nil || d.MeasuringLink == nil || d.Counters == nil {
		return nil, errors.New("liveqos area: clock, measuring link and counters are needed")
	}
	return &Area{d: d}, nil
}

// Register adds GET /api/network/live-qos (owner only).
func (a *Area) Register(r Registrar) error {
	return r.Register(server.Route{
		ID:      RouteGet,
		Method:  http.MethodGet,
		Pattern: pathGet,
		Role:    server.RoleOwner,
		Rate:    server.RateRead,
		Handler: a.serveGet,
	})
}

func (a *Area) sampleLink(link string, now clock.Mono, v *View) {
	if link == "" {
		return
	}
	cnt, err := a.d.Counters(link)
	if err != nil {
		return
	}
	rx, tx := cnt.RxBytes, cnt.TxBytes
	v.RxBytes, v.TxBytes = &rx, &tx

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hasPrev && a.prevLink == link {
		dt := now.Sub(a.prevAt)
		if dt >= minWindow && rx >= a.prevRx && tx >= a.prevTx {
			secs := dt.Seconds()
			rxBps := float64((rx-a.prevRx)*8) / secs
			txBps := float64((tx-a.prevTx)*8) / secs
			tot := rxBps + txBps
			ms := dt.Milliseconds()
			v.RxBps, v.TxBps, v.TotalBps, v.SampleWindowMs = &rxBps, &txBps, &tot, &ms
		}
	}
	a.hasPrev, a.prevLink, a.prevRx, a.prevTx, a.prevAt = true, link, rx, tx, now
}

func (a *Area) sampleWAN(ctx context.Context, now clock.Mono, v *View) {
	if a.d.WANBytes == nil {
		return
	}
	tot, ok := a.d.WANBytes(ctx)
	if !ok {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hasWAN {
		dt := now.Sub(a.prevWANAt)
		if dt >= minWindow && tot >= a.prevWAN {
			bps := float64((tot-a.prevWAN)*8) / dt.Seconds()
			v.GatewayWANBps = &bps
		}
	}
	a.hasWAN, a.prevWAN, a.prevWANAt = true, tot, now
}

func isActiveClient(state string) bool {
	return state == "reachable" || state == "delay" || state == "probe"
}

func (a *Area) readClients(ctx context.Context, v *View) {
	v.Clients = []Client{}
	if a.d.Clients == nil {
		return
	}
	list, err := a.d.Clients(ctx)
	if err != nil {
		v.ClientsState = "unavailable"
		return
	}
	v.ClientsState = list.State
	v.KnownClients = len(list.Devices)
	for _, d := range list.Devices {
		if isActiveClient(d.State) {
			v.ActiveClients++
		}
		if len(v.Clients) < maxListSize {
			v.Clients = append(v.Clients, Client{
				IP: d.IP, Name: d.Name, Vendor: d.Vendor, Source: d.Source, Link: d.Link, State: d.State,
			})
		}
	}
}

func (a *Area) serveGet(r *server.Request) server.Answer {
	now := a.d.Clock.Mono()
	link := a.d.MeasuringLink(r.Ctx)
	v := View{Link: link, TS: a.d.Clock.Wall().UnixMilli()}
	a.sampleLink(link, now, &v)
	a.sampleWAN(r.Ctx, now, &v)
	a.readClients(r.Ctx, &v)
	return server.Answer{Body: v}
}
