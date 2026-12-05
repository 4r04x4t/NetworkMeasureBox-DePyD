//go:build !router

package fulld

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ooklasvc"
	"nmb/internal/oonisvc"
	"nmb/internal/routerd"
	"nmb/internal/speed/ookla"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/sysact"
	"nmb/internal/web/api/terms"
	"nmb/internal/web/server"
)

// termsArea registers the owner's terms page (package TERMS): Ookla's acceptance is the record
// of --ookla-accept in nmbd's state folder; the install and the removal of the program go
// through the system actions helper's fixed Ookla actions (nmbd writes the request file only).
func (p Places) termsArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		st := rtrState{o: StateOpener{Open: p.openState, Rule: p.fileRule(), Root: p.StateRoot}}
		dir := filepath.Join(p.StateRoot, folderName, sysactFolder)
		a, err := terms.New(terms.Deps{
			OoklaState:    func() terms.OoklaState { return ooklaTermsState(st, ookla.Pin, ooklasvc.SocketPath) },
			OoklaAccept:   func(at time.Time) error { return ooklaWebAccept(st, ookla.Pin, at) },
			OoklaWithdraw: func() error { return removeOoklaRecords(st) },
			Result:        func(action string) (sysact.Result, error) { return sysact.ReadResult(sysact.StateDir, action) },
			Helper:        func() bool { fi, err := os.Stat(sysact.StateDir); return err == nil && fi.IsDir() },
			Write:         func(b []byte) error { return writeWant(dir, b) },
			Random:        kernrand.Read, Now: clk.Wall, Audit: gp.Audit,
			RTR: p.rtrTerms(st, clk), OONI: ooniTerms(st, oonisvc.SocketPath, clk)})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

func ooklaWebAccept(st rtrState, pin func() (string, [32]byte, bool), at time.Time) error {
	_, sum, ok := pin()
	if !ok {
		return errors.New("fulld: no Ookla program for this machine") // nothing to accept
	}
	return writeOoklaAcceptance(st, sum, at)
}

// ooklaTermsState reads the records: accepted only with a record valid for the pinned version
// and archive; installed only with both records valid for each other; running when the
// service's socket is there.
func ooklaTermsState(st rtrState, pin func() (string, [32]byte, bool), socket string) terms.OoklaState {
	var s terms.OoklaState
	_, sum, ok := pin()
	if !ok || st.o.Open == nil {
		return s
	}
	if b, ok := st.Read(ookla.FileAcceptance); ok {
		if a, err := ookla.ParseAcceptance(b); err == nil && a.ValidFor(ookla.Install{Version: ookla.PinnedVersion, Archive: sum}) {
			s.Accepted, s.AcceptedAt = true, a.At
		}
	}
	_, _, s.Installed = ooklaRecords(st)
	s.Installed = s.Installed && s.Accepted
	if fi, err := os.Stat(socket); err == nil && fi.Mode()&os.ModeSocket != 0 {
		s.Running = true
	}
	return s
}
