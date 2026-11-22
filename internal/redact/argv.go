package redact

import "nmb/platform"

// CheckArgv refuses an argument vector that holds a registered needle of the kinds secret, chat,
// circuit or email, a secret token shape, or a needle of the kinds personal, ddns or site that
// the tool's entry does not allow (4.9, 5.7). The error names only the tool id and the index.
func (s *Scrubber) CheckArgv(tool platform.ToolID, argv []string) error {
	sc, _ := s.pool.Get().(*scratch)
	defer s.pool.Put(sc)
	e := stream{s: s, profile: ProfileLLM, spans: sc.spans, macs: &sc.macs}
	for i, a := range argv {
		sc.in, _ = sanitize(sc.in[:0], []byte(a), true)
		e.find(sc.in, true, nil)
		if reason := s.argvHit(tool, e.spans); reason != "" {
			sc.spans = e.spans[:0]
			return &Error{Code: CodeArgvSecret, Reason: reason, Tool: tool, Index: i}
		}
	}
	sc.spans = e.spans[:0]
	return nil
}

func (s *Scrubber) argvHit(tool platform.ToolID, spans []span) string {
	for _, sp := range spans {
		switch sp.kind {
		case KindSecret, KindChat, KindCircuit, KindEmail, KindLong:
			if sp.needle > 0 {
				return ReasonNeedle
			}
			return ReasonShape
		case KindPersonal, KindDDNS, KindSite:
			if sp.needle > 0 && !s.allow(tool, s.set.keys[sp.needle-1]) {
				return ReasonNeedle
			}
		}
	}
	return ""
}
