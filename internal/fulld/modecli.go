//go:build !router

package fulld

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"nmb/internal/clock"
	"nmb/internal/netdsvc"
)

// The network mode from the command line (package N-03 part 3; orchestrator 2026-12-03): nmbd
// --mode MODE [--lan IF --wan IF [--dmz IF]] and --mode-confirm ID, root only, general build
// only. nmbd holds no capability: it asks nmb-netd over its socket (mode.set, mode.confirm),
// and netd undoes a change that is not confirmed in time.

// ModeArgs is one mode command.
type ModeArgs struct {
	Confirm  string // --mode-confirm ID ("" for --mode)
	Mode     string
	LAN, WAN string
	DMZ      string
}

// ModeDeps are the outside parts of the commands.
type ModeDeps struct {
	UID   int
	Dial  netdsvc.Dial
	Clock clock.Clock
	ID    func() (string, error)
}

// ModeSystem runs a command on the real machine as the calling user.
func ModeSystem(a ModeArgs, stdout, stderr io.Writer) int {
	return Mode(ModeDeps{UID: realMachine().getuid(), Dial: netdDial, Clock: clock.New(nil, nil), ID: newChangeID}, a, stdout, stderr)
}

func newChangeID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// modeLine is the printed answer.
type modeLine struct {
	Applied   bool   `json:"applied"`
	ChangeID  string `json:"change_id"`
	ConfirmBy int64  `json:"confirm_by_ts,omitempty"`
}

// Mode runs one command: 0 netd took it, 1 refused (one line on stderr, a reason code).
func Mode(d ModeDeps, a ModeArgs, stdout, stderr io.Writer) int {
	refuse := func(reason string) int {
		_, _ = fmt.Fprintf(stderr, "mode: refused: %s\n", reason)
		return 1
	}
	if d.UID != rootUID {
		return refuse("root only")
	}
	r := netdsvc.ModeRequest{Op: netdsvc.OpModeConfirm, ChangeID: a.Confirm}
	if a.Confirm == "" {
		id, err := d.ID()
		if err != nil {
			return refuse("no_change_id")
		}
		r = netdsvc.ModeRequest{Op: netdsvc.OpModeSet, Mode: a.Mode, LAN: a.LAN, WAN: a.WAN, DMZ: a.DMZ, ChangeID: id}
	}
	ans, err := netdsvc.CallMode(context.Background(), d.Dial, d.Clock, r)
	switch {
	case err != nil:
		return refuse("netd_unreachable")
	case !ans.Applied:
		return refuse(ans.Code)
	}
	b, _ := json.Marshal(modeLine{Applied: true, ChangeID: r.ChangeID, ConfirmBy: ans.ConfirmBy}) // plain types
	if _, err := fmt.Fprintf(stdout, "%s\n", b); err != nil {
		return 1
	}
	if a.Confirm == "" && ans.ConfirmBy != 0 {
		_, _ = fmt.Fprintf(stderr, "mode: keep it with: nmbd --mode-confirm %s (else it is undone)\n", r.ChangeID)
	}
	return 0
}
