//go:build !router

package store

import (
	"encoding/json"
	"errors"
	"net/netip"
	"strings"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/collector/wire"
)

// The rest of the box page (package GAPS-LAST; Python's render_box, render_diagnostics and the
// command form, nmb/collector/server.py): the figure cards of the last 30 days, the stored
// diagnostics reports, the command list and queueing a command.

// Bounds of the box page's reads.
const (
	FigureDays    = 30
	figureRows    = 100_000 // speed rows read for the cards at most
	MaxDiagShown  = 24
	MaxCmdShown   = 20
	maxQueued     = 20 // commands waiting for one box at most
	belowFraction = 0.8
)

// Errors of QueueCommand.
var (
	ErrRemoteOff  = errors.New("remote control is off on this box")
	ErrQueueFull  = errors.New("20 commands already wait for this box")
	ErrBadCommand = errors.New("command outside the fixed list")
)

const (
	sqlFigureRows = "SELECT status, down_bps, up_bps, ping_us, engine, server_host, client_ip_source FROM speedtest " +
		"WHERE box_uid = ? AND ts >= ? LIMIT ?"
	sqlBoxFlags  = "SELECT contract_down_mbps, contract_up_mbps, diagnostics_shared, remote_allowed FROM box WHERE box_uid = ?"
	sqlDiagTimes = "SELECT ts FROM diagnostics WHERE box_uid = ? ORDER BY ts DESC LIMIT ?"
	sqlDiagOne   = "SELECT markdown FROM diagnostics WHERE box_uid = ? AND ts = ?"
	sqlCmdList   = "SELECT created, kind, args, state, result FROM command WHERE box_uid = ? ORDER BY id DESC LIMIT ?"
	sqlCmdWait   = "SELECT count(*) FROM command WHERE box_uid = ? AND state = 'queued'"
	sqlCmdAdd    = "INSERT INTO command (box_uid, created, kind, args) VALUES (?, ?, ?, ?)"
)

// Figures are the cards: tests of the last FigureDays days against the internet (a test of
// the local network is left out, as Python's nmb_is_lan). An average of nothing is Null.
type Figures struct {
	OK, Failed           int64
	AvgDown, AvgUp, Ping Cell // bit/s, bit/s, µs
	ContractDown, Up     Cell // Mbit/s as the box sent them
	Below, MeasuredDown  int64
	BelowKnown           bool // a contract download is set, so Below means something
	DiagShared, RemoteOn bool
}

type sums struct{ down, up, ping, nDown, nUp, nPing float64 }

// BoxFigures reads the cards of uid at nowMs.
func (s *Store) BoxFigures(uid string, nowMs int64) (Figures, error) {
	var f Figures
	err := s.query(sqlBoxFlags, []any{uid}, func(st *sq.Stmt) {
		f.ContractDown, f.Up = cell(st, 0), cell(st, 1)
		f.DiagShared, f.RemoteOn = st.ColumnInt64(2) != 0, st.ColumnInt64(3) != 0
	})
	if err != nil {
		return f, err
	}
	limit := -1.0
	if !f.ContractDown.Null && f.ContractDown.Number && f.ContractDown.Num > 0 {
		f.BelowKnown, limit = true, f.ContractDown.Num*1e6*belowFraction
	}
	var t sums
	since := nowMs - FigureDays*86_400_000
	err = s.query(sqlFigureRows, []any{uid, since, int64(figureRows)}, func(st *sq.Stmt) { f.add(st, &t, limit) })
	f.AvgDown, f.AvgUp, f.Ping = avg(t.down, t.nDown), avg(t.up, t.nUp), avg(t.ping, t.nPing)
	return f, err
}

// add counts one speed row.
func (f *Figures) add(st *sq.Stmt, t *sums, limit float64) {
	switch {
	case st.ColumnType(0) == sq.NULL: // no status: neither (Python's SQL comparisons skip NULL)
		return
	case st.ColumnText(0) != "ok":
		f.Failed++
		return
	}
	if lanRow(st.ColumnText(4), st.ColumnText(5), st.ColumnText(6)) {
		return
	}
	f.OK++
	if d := cell(st, 1); d.Number {
		t.down, t.nDown, f.MeasuredDown = t.down+d.Num, t.nDown+1, f.MeasuredDown+1
		if d.Num < limit {
			f.Below++
		}
	}
	if u := cell(st, 2); u.Number {
		t.up, t.nUp = t.up+u.Num, t.nUp+1
	}
	if p := cell(st, 3); p.Number {
		t.ping, t.nPing = t.ping+p.Num, t.nPing+1
	}
}

func avg(sum, n float64) Cell {
	if n == 0 {
		return Cell{Null: true}
	}
	return Cell{Num: sum / n, Number: true, Text: "x"}
}

// lanRow is Python's speed_scope "lan": the client address source is local, or an iPerf3 test
// against a server with a private, loopback or link-local address ("host:port" split).
func lanRow(engine, host, source string) bool {
	if source == "local" {
		return true
	}
	if engine != "iperf3" {
		return false
	}
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") {
		host, _, _ = strings.Cut(host[1:], "]")
	} else if strings.Count(host, ":") == 1 {
		host, _, _ = strings.Cut(host, ":")
	}
	a, err := netip.ParseAddr(host)
	return err == nil && (a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast())
}

// DiagTimes are the times of the box's stored reports, newest first, at most MaxDiagShown.
func (s *Store) DiagTimes(uid string) ([]int64, error) {
	var out []int64
	err := s.query(sqlDiagTimes, []any{uid, int64(MaxDiagShown)}, func(st *sq.Stmt) { out = append(out, st.ColumnInt64(0)) })
	return out, err
}

// Diagnostics is one stored report; false when there is none at ts.
func (s *Store) Diagnostics(uid string, ts int64) (string, bool, error) {
	var md []string
	err := s.query(sqlDiagOne, []any{uid, ts}, func(st *sq.Stmt) { md = append(md, st.ColumnText(0)) })
	if err != nil || len(md) == 0 {
		return "", false, err
	}
	return md[0], true, nil
}

// CommandRow is one command of the box page's list.
type CommandRow struct {
	Created                   int64
	Kind, Args, State, Result string
}

// Commands are the box's newest commands, at most MaxCmdShown.
func (s *Store) Commands(uid string) ([]CommandRow, error) {
	var out []CommandRow
	err := s.query(sqlCmdList, []any{uid, int64(MaxCmdShown)}, func(st *sq.Stmt) {
		out = append(out, CommandRow{Created: st.ColumnInt64(0), Kind: st.ColumnText(1), Args: st.ColumnText(2),
			State: st.ColumnText(3), Result: st.ColumnText(4)})
	})
	return out, err
}

// QueueCommand queues c for uid (Python's queue_command): only a kind and engine of the fixed
// list, only for a box whose remote control is on, at most maxQueued waiting.
func (s *Store) QueueCommand(uid string, c wire.Command, nowMs int64) error {
	probe := c
	probe.ID = 1 // the list check wants an id; the row gets its own
	if _, err := wire.AppendCommands(nil, []wire.Command{probe}); err != nil || c.Kind == "" {
		return ErrBadCommand
	}
	args := []byte("{}")
	if c.Kind == wire.CmdSpeedtest {
		args, _ = json.Marshal(cmdArgs{Engine: c.Engine, ServerID: c.ServerID})
	}
	return s.write(func() error {
		f, found := Figures{}, false
		if err := s.queryLocked(sqlBoxFlags, []any{uid}, func(st *sq.Stmt) { found, f.RemoteOn = true, st.ColumnInt64(3) != 0 }); err != nil {
			return err
		}
		if !found || !f.RemoteOn {
			return ErrRemoteOff
		}
		n, _, err := s.one(sqlCmdWait, uid)
		switch {
		case err != nil:
			return err
		case n >= maxQueued:
			return ErrQueueFull
		}
		_, err = s.exec(sqlCmdAdd, uid, nowMs, c.Kind, string(args))
		return err
	})
}
