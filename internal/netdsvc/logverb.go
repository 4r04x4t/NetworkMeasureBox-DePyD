//go:build !router

package netdsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"nmb/internal/clock"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
)

// LogRequest is a log verb (brief C-03c): log.get, or log.level with the level, the minutes (0
// resets to the configured level), the caller's [logging] debug_ttl_min and the actor.
type LogRequest struct {
	Op         string `json:"op"`
	Level      string `json:"level,omitempty"`
	Minutes    int    `json:"minutes,omitempty"`
	MaxMinutes int    `json:"max_minutes,omitempty"`
	By         string `json:"by,omitempty"`
	// log.tail: the lowest level, a search text, the line count, the cursor of the last read.
	Q     string          `json:"q,omitempty"`
	Limit int             `json:"limit,omitempty"`
	After json.RawMessage `json:"after,omitempty"`
}

// LogReply is the level in force, tail page, purge summary, or the refusal.
type LogReply struct {
	Log     *svclog.State    `json:"log,omitempty"`
	Tail    *obslog.Page     `json:"tail,omitempty"`
	Purged  []obslog.Cleared `json:"purged,omitempty"`
	Refused string           `json:"refused,omitempty"`
}

func (s *Server) logVerb(line []byte) []byte {
	var r LogRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || d.More() || (!svclog.IsVerb(r.Op) && r.Op != svclog.VerbPurge) {
		return []byte(`{"refused":"bad_request"}`)
	}
	switch r.Op {
	case svclog.VerbTail:
		pg, code := s.Log.Tail(r.Level, r.Q, r.Limit, r.After)
		b, _ := json.Marshal(LogReply{Tail: pg, Refused: code}) // plain types
		return b
	case svclog.VerbPurge:
		cl, code := s.Log.Purge(obslog.ScopeAll)
		b, _ := json.Marshal(LogReply{Purged: cl, Refused: code}) // plain types
		return b
	}
	st, code := s.Log.Answer(r.Op, r.Level, r.Minutes, r.MaxMinutes, r.By)
	b, _ := json.Marshal(LogReply{Log: st, Refused: code}) // plain types
	return b
}

// CallLog sends one log verb to netd and gives its whole answer.
func CallLog(ctx context.Context, dial Dial, clk clock.Clock, r LogRequest) (LogReply, error) {
	c, err := dial(ctx)
	if err != nil {
		return LogReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(ioBound))
	b, _ := json.Marshal(r)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return LogReply{}, err
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return LogReply{}, err
	}
	var a LogReply
	if err := json.Unmarshal(line, &a); err != nil {
		return LogReply{}, err
	}
	if a.Refused != "" {
		return LogReply{}, errors.New("netd: log verb refused: " + a.Refused)
	}
	return a, nil
}
