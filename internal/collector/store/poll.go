//go:build !router

package store

import (
	"encoding/json"
	"errors"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/collector/wire"
)

// maxResultText is how much of a command's result message is kept (brief 5.5).
const maxResultText = 2000

const (
	sqlResultDone = "UPDATE command SET state = 'done', done = ?, ok = ?, result = ? " +
		"WHERE id = ? AND box_uid = ? AND state = 'sent'"
	sqlPollSeen    = "UPDATE box SET remote_allowed = ?, last_poll = ? WHERE box_uid = ?"
	sqlRefuseQueue = "UPDATE command SET state = 'refused' WHERE box_uid = ? AND state = 'queued'"
	sqlQueued      = "SELECT id, kind, args FROM command WHERE box_uid = ? AND state = 'queued' ORDER BY id LIMIT 5"
	sqlMarkSent    = "UPDATE command SET state = 'sent', sent = ? WHERE id = ?"
	sqlMarkBad     = "UPDATE command SET state = 'refused' WHERE id = ?"
)

// Poll takes a box's command results and hands out up to five queued commands (brief S-13
// 4.4, 5.5). A box that never uploaded gets an empty list and nothing is stored, as in Python.
// With remote control off, queued commands are refused and none is handed out.
func (s *Store) Poll(w Who, p *wire.Poll) ([]wire.Command, wire.Refusal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cmds []wire.Command
	ref := wire.RefNone
	err := s.tx(func() error {
		var err error
		cmds, ref, err = s.pollTx(w, p)
		return err
	})
	if errors.Is(err, errRefused) {
		return nil, ref, nil
	}
	if err != nil {
		return nil, wire.RefInternal, err
	}
	return cmds, ref, nil
}

func (s *Store) pollTx(w Who, p *wire.Poll) ([]wire.Command, wire.Refusal, error) {
	owner, found, err := s.text(sqlBoxToken, p.BoxUID)
	if err != nil {
		return nil, wire.RefNone, err
	}
	if !found && !s.boxExists(p.BoxUID) {
		return nil, wire.RefNone, nil
	}
	if owner != w.Token {
		return nil, wire.RefOtherToken, errRefused
	}
	if err := s.results(p, w.NowMs); err != nil {
		return nil, wire.RefNone, err
	}
	if _, err := s.exec(sqlPollSeen, p.AllowRemoteControl, w.NowMs, p.BoxUID); err != nil {
		return nil, wire.RefNone, err
	}
	if !p.AllowRemoteControl {
		_, err := s.exec(sqlRefuseQueue, p.BoxUID)
		return nil, wire.RefNone, err
	}
	cmds, err := s.handOut(p.BoxUID, w.NowMs)
	return cmds, wire.RefNone, err
}

// results marks commands done; only a command that was handed out to this box takes one.
func (s *Store) results(p *wire.Poll, now int64) error {
	var r wire.Result
	it := p.Results()
	for it.Next(&r) {
		var ok any
		if r.OK.Kind == wire.Int {
			ok = r.OK.I
		}
		msg := r.Message
		if msg.Kind == wire.Text && len(msg.B) > maxResultText {
			msg.B = msg.B[:maxResultText]
		}
		if _, err := s.exec(sqlResultDone, now, ok, msg, r.ID, p.BoxUID); err != nil {
			return err
		}
	}
	if !it.Complete() {
		return errIncomplete
	}
	return nil
}

type cmdArgs struct {
	Engine   string `json:"engine"`
	ServerID int64  `json:"server_id"`
}

func (s *Store) handOut(uid string, now int64) ([]wire.Command, error) {
	st, err := s.prep(sqlQueued)
	if err != nil {
		return nil, err
	}
	if err := bindAll(st, []any{uid}); err != nil {
		return nil, err
	}
	var cmds []wire.Command
	var bad []int64
	for st.Step() {
		c, ok := commandOf(st)
		if ok {
			cmds = append(cmds, c)
		} else {
			bad = append(bad, c.ID)
		}
	}
	if err := st.Err(); err != nil {
		return nil, err
	}
	_ = st.Reset()
	return cmds, s.markHanded(cmds, bad, now)
}

// commandOf reads one queued row; a row whose kind or arguments the protocol does not allow
// is not handed out (it is refused instead).
func commandOf(st *sq.Stmt) (wire.Command, bool) {
	c := wire.Command{ID: st.ColumnInt64(0), Kind: st.ColumnText(1)}
	if c.Kind == wire.CmdSpeedtest {
		var a cmdArgs
		if json.Unmarshal([]byte(st.ColumnText(2)), &a) != nil {
			return c, false
		}
		c.Engine, c.ServerID = a.Engine, a.ServerID
	}
	if _, err := wire.AppendCommands(nil, []wire.Command{c}); err != nil {
		return c, false
	}
	return c, true
}

func (s *Store) markHanded(cmds []wire.Command, bad []int64, now int64) error {
	for _, c := range cmds {
		if _, err := s.exec(sqlMarkSent, now, c.ID); err != nil {
			return err
		}
	}
	for _, id := range bad {
		if _, err := s.exec(sqlMarkBad, id); err != nil {
			return err
		}
	}
	return nil
}
