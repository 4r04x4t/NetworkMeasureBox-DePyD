//go:build !router

package server

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
	obslog "nmb/internal/obs/log"
)

// Event codes of the server's log lines (no request text ever goes into one).
const (
	evRefused  = "collector_refused"
	evStored   = "collector_stored"
	evStoreErr = "collector_store_failed"
	evLockout  = "collector_lockout"
)

// call is one box request after its checks: who sent it and the body in memory.
type call struct {
	who   store.Who
	tok   settings.Token
	body  []byte
	held  int64 // bytes of the body budget this request holds
	inTok bool  // in flight under its token
}

func (s *Server) ingest(w http.ResponseWriter, r *http.Request) {
	c, ok := s.admit(w, r, s.o.MaxBody)
	if !ok {
		return
	}
	defer s.release(c)
	if s.lowSpace() {
		s.refuseSpace(w)
		return
	}
	var in wire.Ingest
	if ref := in.Parse(c.body, wire.Options{Limits: s.ingestLimits(), NowMs: c.who.NowMs}); ref != wire.RefNone {
		s.refuse(w, r, ref, false)
		return
	}
	if !s.boxRateOK(w, r, c, in.BoxUID) {
		return
	}
	added, ref, err := s.o.Store.Ingest(c.who, &in)
	if s.storeFailed(w, r, ref, err) {
		return
	}
	s.o.Log.Debug(evStored, "upload stored", obslog.Int("speedtests", added.Speedtests), obslog.Int("ping_hours", added.PingHours))
	s.answer(w, http.StatusOK, wire.AppendAdded(nil, added), "")
}

func (s *Server) poll(w http.ResponseWriter, r *http.Request) {
	c, ok := s.admit(w, r, wire.MaxPollBody)
	if !ok {
		return
	}
	defer s.release(c)
	if s.lowSpace() {
		s.refuseSpace(w)
		return
	}
	var p wire.Poll
	if ref := p.Parse(c.body, wire.Options{Limits: wire.PollLimits(), NowMs: c.who.NowMs}); ref != wire.RefNone {
		s.refuse(w, r, ref, false)
		return
	}
	if !s.boxRateOK(w, r, c, p.BoxUID) {
		return
	}
	cmds, ref, err := s.o.Store.Poll(c.who, &p)
	if s.storeFailed(w, r, ref, err) {
		return
	}
	out, err := wire.AppendCommands(nil, cmds)
	if err != nil {
		out, _ = wire.AppendCommands(nil, nil)
	}
	s.answer(w, http.StatusOK, out, "")
}

func (s *Server) ingestLimits() wire.Limits {
	l := wire.IngestLimits()
	l.Body = int(s.o.MaxBody)
	return l
}

func (s *Server) storeFailed(w http.ResponseWriter, r *http.Request, ref wire.Refusal, err error) bool {
	if err != nil {
		s.o.Log.Error(evStoreErr, "store failed", err)
		s.refuse(w, r, wire.RefBusy, false)
		return true
	}
	if ref != wire.RefNone {
		s.refuse(w, r, ref, false)
		return true
	}
	return false
}

// admit runs the checks before a body is decoded, in the order of brief 9.2: framing, method,
// encoding, token, size, rates, room for the body, the body read whole, a decode slot. Every
// refusal reads (and discards) the declared body first where brief 5.8 says so.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, maxBody int64) (*call, bool) {
	w.Header().Set("Connection", "close")
	if ref, drain := framing(r); ref != wire.RefNone {
		s.refuse(w, r, ref, drain)
		return nil, false
	}
	tok, ok := s.authenticate(w, r)
	if !ok {
		return nil, false
	}
	if r.ContentLength > maxBody {
		s.refuse(w, r, wire.RefBodyTooLarge, r.ContentLength <= DefaultDrainMax)
		return nil, false
	}
	_, source := s.peer(r)
	c := &call{tok: tok, who: store.Who{Token: tok.Name, MaxBoxes: tok.MaxBoxes, Source: source,
		NowMs: s.o.Clock.Wall().UnixMilli()}}
	if !s.tokenRateOK(w, r, c) {
		return nil, false
	}
	if !s.readBody(w, r, c) {
		s.release(c)
		return nil, false
	}
	return c, true
}

// framing refuses what protocol 1 never sends: chunked or any Transfer-Encoding (unread), a
// method other than POST, a compressed body, an empty one. The second value says whether the
// body is read before the answer.
func framing(r *http.Request) (wire.Refusal, bool) {
	switch {
	case len(r.TransferEncoding) > 0 || r.Header.Get("Transfer-Encoding") != "":
		return wire.RefTransferEncoding, false
	case r.Method != http.MethodPost:
		return wire.RefMethod, true
	case r.Header.Get("Content-Encoding") != "" && r.Header.Get("Content-Encoding") != "identity":
		return wire.RefEncoding, true
	case r.ContentLength <= 0:
		return wire.RefEmptyBody, false
	}
	return wire.RefNone, false
}

// authenticate finds the bearer token. An address that sent lockoutAfter requests without a
// valid token in lockoutWindow gets 401 at once, unread, for lockoutFor (exception b).
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (settings.Token, bool) {
	key, _ := s.peer(r)
	if key != "" && s.fails.locked(key) {
		s.refuse(w, r, wire.RefInvalidToken, false)
		return settings.Token{}, false
	}
	snap, ok := s.o.Settings.Current()
	if !ok {
		s.refuse(w, r, wire.RefSettings, true)
		return settings.Token{}, false
	}
	bearer, found := s.tokenOf(r)
	tok, valid := settings.Token{}, false
	if found {
		tok, valid = snap.Lookup(bearer)
	}
	if valid {
		return tok, true
	}
	if key != "" && s.fails.add(key) >= lockoutAfter {
		s.fails.lock(key, lockoutFor)
		s.o.Log.Warn(evLockout, "address locked out after requests without a valid token")
	}
	s.refuse(w, r, wire.RefInvalidToken, true)
	return settings.Token{}, false
}

// bearerOf takes everything after "Bearer " of the one Authorization header, untrimmed (the
// Python server's rule); two headers are no token.
func bearerOf(vals []string) (string, bool) {
	const prefix = "Bearer "
	if len(vals) != 1 || len(vals[0]) <= len(prefix) || vals[0][:len(prefix)] != prefix {
		return "", false
	}
	return vals[0][len(prefix):], true
}

// tokenOf is the bearer header's value or, when the request has no Authorization header, the
// token line at the start of the body (wire.ReadBodyToken, capped at the longest token). The
// line's bytes leave the declared length, so the size rules and the reads after it see only
// the JSON. The value is never logged.
func (s *Server) tokenOf(r *http.Request) (string, bool) {
	vals := r.Header.Values("Authorization")
	if len(vals) > 0 {
		return bearerOf(vals)
	}
	tok, used, ok := wire.ReadBodyToken(r.Body, settings.MaxTokenLen)
	r.ContentLength -= used
	if !ok || r.ContentLength <= 0 {
		return "", false
	}
	return tok, true
}

func (s *Server) tokenRateOK(w http.ResponseWriter, r *http.Request, c *call) bool {
	per, inFlight := tokenCeilings(c.tok.MaxBoxes)
	if s.tokRate.add("t\x00"+c.tok.Name) > per {
		s.refuseRetry(w, r, wire.RefRate, retryRate)
		return false
	}
	if !s.flight.enter(c.tok.Name, inFlight) {
		s.refuseRetry(w, r, wire.RefRate, retryRate)
		return false
	}
	c.inTok = true
	return true
}

// tokenCeilings are the requests a minute and in flight of a token (brief 5.3).
func tokenCeilings(maxBoxes int64) (perMinute, inFlight int64) {
	switch {
	case maxBoxes <= 0:
		return tokenCeiling, 32
	case maxBoxes == 1:
		return oneBoxPerMinute, 2
	}
	return min(perBoxPerMinute*maxBoxes, tokenCeiling), min(2+maxBoxes/50, 32)
}

func (s *Server) boxRateOK(w http.ResponseWriter, r *http.Request, c *call, uid string) bool {
	if s.boxRate.add(c.tok.Name+"\x00"+uid) > perBoxPerMinute {
		s.refuseRetry(w, r, wire.RefRate, retryRate)
		return false
	}
	return true
}

// readBody takes room in the body budget, reads the whole declared body, then a decode slot;
// the waits together end after waitBound with 503.
func (s *Server) readBody(w http.ResponseWriter, r *http.Request, c *call) bool {
	ctx, cancel := s.o.Clock.WithTimeout(r.Context(), waitBound)
	defer cancel()
	n := r.ContentLength
	if !s.bodies.take(ctx, n) {
		s.refuseRetry(w, r, wire.RefBusy, retryBusy)
		return false
	}
	c.held = n
	c.body = make([]byte, n)
	if _, err := io.ReadFull(r.Body, c.body); err != nil {
		return false // the client stopped or its deadline passed: the connection closes
	}
	if !s.decodes.take(ctx, 1) {
		s.answer(w, wire.RefBusy.Status(), wire.AppendRefusal(nil, wire.RefBusy), retryBusy)
		return false
	}
	c.held = -n // the body budget and a decode slot
	return true
}

func (s *Server) release(c *call) {
	switch {
	case c.held < 0:
		s.decodes.give(1)
		s.bodies.give(-c.held)
	case c.held > 0:
		s.bodies.give(c.held)
	}
	c.held, c.body = 0, nil
	if c.inTok {
		s.flight.leave(c.tok.Name)
		c.inTok = false
	}
}

func (s *Server) refuseRetry(w http.ResponseWriter, r *http.Request, ref wire.Refusal, after string) {
	s.drain(r)
	s.answer(w, ref.Status(), wire.AppendRefusal(nil, ref), after)
}

// refuse answers a refusal; with drain the declared body is read first (bounded by drain slots,
// so a box behind a full socket still reads the status, KF-0184).
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, ref wire.Refusal, drain bool) {
	if drain {
		s.drain(r)
	}
	s.o.Log.Debug(evRefused, "request refused", obslog.Code("refusal", ref.Code()))
	s.answer(w, ref.Status(), wire.AppendRefusal(nil, ref), "")
}

func (s *Server) drain(r *http.Request) {
	if r.ContentLength <= 0 || r.ContentLength > DefaultDrainMax {
		return
	}
	ctx, cancel := s.o.Clock.WithTimeout(context.Background(), drainWait)
	defer cancel()
	if !s.drains.take(ctx, 1) {
		return
	}
	defer s.drains.give(1)
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, r.ContentLength))
}

func (s *Server) answer(w http.ResponseWriter, status int, body []byte, retryAfter string) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Connection", "close")
	if retryAfter != "" {
		h.Set("Retry-After", retryAfter)
	}
	if status == http.StatusMethodNotAllowed {
		h.Set("Allow", http.MethodPost)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
