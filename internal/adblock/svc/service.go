//go:build !router

package svc

import (
	"context"
	"fmt"
	"net/netip"
	"nmb/internal/obs/svclog"
	"sync"
	"time"

	"nmb/internal/adblock/cache"
	"nmb/internal/adblock/lists"
	"nmb/internal/adblock/match"
	"nmb/internal/adblock/serve"
	"nmb/internal/adblock/upstream"
	"nmb/internal/adblock/wire"
	"nmb/internal/clock"
)

// Ticks of the service.
const (
	followEvery   = 2 * time.Second
	upstreamEvery = 30 * time.Second
	saveEvery     = 15 * time.Minute
	CacheTTLMax   = 300 * time.Second
	MaxPause      = 86400
)

// Service is the blocker.
type Service struct {
	Clock    clock.Clock
	Store    Store
	LANPath  string
	Resolver func() []netip.Addr // the line's resolvers ("auto")
	Own      func() []netip.Addr // the box's own addresses
	Fetcher  *lists.Fetcher
	Logf     func(code string)
	LogSvc   *svclog.Svc // the structured log and its run-time level (brief C-03c); nil: none

	h      *serve.Handler
	pool   *upstream.Pool
	ls     listeners
	segs   [MaxSegments]listeners // the other LAN segments (the access point)
	mu     sync.Mutex
	st     State
	update chan struct{}
	busy   bool
	since  time.Time
	upKey  string // the LAN file's upstream lists last seen
	srv    served // the served segments' prefixes (SEC-FLOOD)
	own    owners // the owner's segments' prefixes (G4a: local records)
}

// New makes the service; Run starts it.
func New(clk clock.Clock, store Store) *Service {
	pool := &upstream.Pool{Clock: clk, Exchange: upstream.Exchange}
	s := &Service{Clock: clk, Store: store, LANPath: LANFile, pool: pool, update: make(chan struct{}, 1)}
	s.h = &serve.Handler{Clock: clk, Cache: &cache.Cache{Clock: clk, MaxTTL: CacheTTLMax}, Up: pool, Stats: &serve.Stats{},
		Limit: serve.NewClientLimit(serve.DefaultQPS), Allowed: s.srv.allowed, Owner: s.own.owner,
		Query: serve.NewQueryStats()}
	s.h.Log = &serve.QueryLog{Code: s.h.Query.ClientCode} // the log keeps the statistics' anonymous codes
	return s
}

// Handler is the query pipeline (for tests).
func (s *Service) Handler() *serve.Handler { return s.h }

// Run serves until ctx ends; the state is saved at the end.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.st = s.Store.Load()
	s.restoreDay()
	s.h.Log.SetOn(!s.st.QueryLogOff)
	s.mu.Unlock()
	s.rebuild()
	s.refreshUpstreams()
	go s.updater(ctx)
	follow, ups, save := s.Clock.NewTicker(followEvery), s.Clock.NewTicker(upstreamEvery), s.Clock.NewTicker(saveEvery)
	defer func() {
		follow.Stop()
		ups.Stop()
		save.Stop()
		s.ls.close()
		s.closeSegs()
		s.saveDay()
	}()
	s.followLAN(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-follow.C():
			s.followLAN(ctx)
		case <-ups.C():
			s.refreshUpstreams()
		case <-save.C():
			s.saveDay()
		}
	}
}

func (s *Service) closeSegs() {
	for i := range s.segs {
		s.segs[i].close()
	}
}

func (s *Service) followLAN(ctx context.Context) {
	l, ok := ReadLAN(s.LANPath)
	s.srv.set(l, ok)
	s.own.set(l, ok)
	s.ls.follow(ctx, l, ok, s.h)
	extra := l.ExtraSegments()
	for i := range s.segs {
		if ok && i < len(extra) {
			s.segs[i].follow(ctx, extra[i], true, s.h)
		} else {
			s.segs[i].follow(ctx, LAN{}, false, s.h)
		}
	}
	if key := fmt.Sprint(l.Upstreams, l.Fallback); key != s.upKey {
		s.upKey = key
		s.refreshUpstreams() // the owner's choice changed: at once, not at the next 30 s
	}
	s.rollDay()
}

// refreshUpstreams: the owner's custom upstreams from the LAN file, else the line's resolvers;
// when none of them is usable, the fallback list.
func (s *Service) refreshUpstreams() {
	var cands, own []netip.Addr
	l, _ := ReadLAN(s.LANPath)
	cands = l.UpstreamAddrs()
	if len(cands) == 0 && s.Resolver != nil {
		cands = s.Resolver()
	}
	if s.Own != nil {
		own = s.Own()
	}
	use, skip := upstream.Usable(cands, own)
	if len(use) == 0 {
		if fb := l.FallbackAddrs(); len(fb) > 0 {
			var more []upstream.State
			use, more = upstream.Usable(fb, own)
			skip = append(skip, more...)
		}
	}
	s.pool.Set(use, skip)
}

// rebuild makes the policy from the state and the saved list names.
func (s *Service) rebuild() {
	s.mu.Lock()
	st := s.st
	s.mu.Unlock()
	var names []string
	for _, l := range st.Lists {
		if l.Off {
			continue
		}
		names = append(names, s.Store.LoadNames(l.ID)...)
		if len(names) > lists.MaxNames {
			names = names[:lists.MaxNames]
			break
		}
	}
	allowRx, used := match.Regexes(st.AllowRegex, match.MaxRegexCost)
	denyRx, _ := match.Regexes(st.DenyRegex, match.MaxRegexCost-used)
	p := &serve.Policy{Blocking: st.Blocking, Rules: &match.Rules{List: match.Build(names), Allow: match.Build(st.Allow), Deny: match.Build(st.Deny),
		AllowRegex: allowRx, DenyRegex: denyRx},
		Special: wire.SpecialRules{PlainNames: true}, Records: recordMap(st.Records)}
	if st.PausedTo > 0 {
		if left := time.Unix(st.PausedTo, 0).Sub(s.Clock.Wall()); left > 0 {
			p.PausedTo = s.Clock.Mono().Add(left)
		}
	}
	s.h.Policy.Store(p)
	s.h.Limit.SetRate(clientQPS(st))
}
