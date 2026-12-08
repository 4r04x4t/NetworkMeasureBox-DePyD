package lite

import (
	"bufio"
	"errors"
)

// The ping history of the history page (package RTDONE): the probe's minute files of a span of
// UTC hours summed over the targets into buckets of step minutes. One request reads at most
// MaxHistoryHours hour files; a week is seven requests of the page, so no request reads more
// than one day and the server never holds more than one day's buckets.

// History bounds (the query's from, hours and step).
const (
	MaxHistoryHours = 24
	MaxHistoryStep  = 60
	hourSec         = 3600
)

// HistoryPoint is one bucket: its start (unix seconds), the requests sent and lost in it and
// the mean round trip of the answered ones in µs (-1: none answered).
type HistoryPoint [4]int64

// HistoryPage is the answer of /api/history: the buckets that have minutes, oldest first.
type HistoryPage struct {
	From   int64          `json:"from"`
	Hours  int            `json:"hours"`
	Step   int            `json:"step"`
	Points []HistoryPoint `json:"points"`
}

// historyQuery reads from (a whole UTC hour, unix seconds), hours (1..MaxHistoryHours) and
// step (1..MaxHistoryStep minutes; the buckets are counted from from).
func historyQuery(q map[string]string) (from int64, hours, step int, err error) {
	errQuery := errors.New("lite: bad history query")
	f, ok := count(q["from"])
	if !ok || f%hourSec != 0 {
		return 0, 0, 0, errQuery
	}
	h, ok := count(q["hours"])
	if !ok || h < 1 || h > MaxHistoryHours {
		return 0, 0, 0, errQuery
	}
	s, ok := count(q["step"])
	if !ok || s < 1 || s > MaxHistoryStep {
		return 0, 0, 0, errQuery
	}
	return f, int(h), int(s), nil
}

func (s *Server) history(w *bufio.Writer, req request) {
	from, hours, step, err := historyQuery(req.query)
	if err != nil {
		writeError(w, req, errBadReq)
		return
	}
	if s.cfg.Source.History == nil {
		writeError(w, req, errUnavailable)
		return
	}
	page, err := s.cfg.Source.History(from, hours, step)
	switch {
	case errors.Is(err, ErrBusy):
		writeError(w, req, errBusy)
		return
	case err != nil:
		writeError(w, req, errUnavailable)
		return
	}
	if page.Points == nil {
		page.Points = []HistoryPoint{}
	}
	writeJSON(w, req, page)
}
