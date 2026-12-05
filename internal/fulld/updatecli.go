//go:build !router

package fulld

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// UpdateOp is one update command of root's CLI.
type UpdateOp int

// The update commands.
const (
	UpdateCheck UpdateOp = iota + 1 // --update-check
	UpdateApply                     // --update-apply [--yes]
)

// UpdateDeps are the CLI's parts.
type UpdateDeps struct {
	UID  int
	Call func(ctx context.Context, verb string, out any) error
	In   io.Reader // the question of --update-apply without --yes
}

// UpdateSystem is the CLI on the real box: root only; call asks the daemon over its control
// socket (cmd/nmbd gives routerd.CallRoot on System().Folder(), behind the filter).
func UpdateSystem(op UpdateOp, yes bool, call func(ctx context.Context, verb string, out any) error, stdin io.Reader, stdout, stderr io.Writer) int {
	return Update(UpdateDeps{UID: realMachine().getuid(), In: stdin, Call: call}, op, yes, stdout, stderr)
}

// Update runs one command: --update-check prints the daemon's answer (one JSON line);
// --update-apply checks first, asks unless yes, then stages the release for the root helper.
// Exit 0 when the step succeeded (an up-to-date check included), 1 otherwise.
func Update(d UpdateDeps, op UpdateOp, yes bool, stdout, stderr io.Writer) int {
	if d.UID != rootUID {
		_, _ = fmt.Fprintln(stderr, "update: refused: root only")
		return 1
	}
	ctx := context.Background()
	var a UpdateAnswer
	if err := d.Call(ctx, VerbUpdateCheck, &a); err != nil {
		_, _ = fmt.Fprintf(stderr, "update: the daemon did not answer: %v\n", err)
		return 1
	}
	if op == UpdateCheck || a.Error != "" || !a.Available {
		return printUpdate(a, stdout, stderr)
	}
	if !yes {
		_, _ = fmt.Fprintf(stdout, "Install release %s (%s) over %s? Type yes: ", a.Version, a.Commit, a.Installed)
		line, _ := bufio.NewReader(io.LimitReader(d.In, 64)).ReadString('\n')
		if strings.TrimSpace(line) != "yes" {
			_, _ = fmt.Fprintln(stderr, "update: not installed")
			return 1
		}
	}
	a = UpdateAnswer{}
	if err := d.Call(ctx, VerbUpdateStage, &a); err != nil {
		_, _ = fmt.Fprintf(stderr, "update: the daemon did not answer: %v\n", err)
		return 1
	}
	code := printUpdate(a, stdout, stderr)
	if code == 0 {
		_, _ = fmt.Fprintln(stderr, "update: staged; nmb-update.service installs it and rolls back when nmbd is not healthy within 90 s (journalctl -u nmb-update)")
	}
	return code
}

func printUpdate(a UpdateAnswer, stdout, stderr io.Writer) int {
	b, err := json.Marshal(a)
	if err == nil {
		_, err = fmt.Fprintln(stdout, string(b))
	}
	if err != nil || a.Error != "" {
		if a.Error != "" {
			_, _ = fmt.Fprintf(stderr, "update: %s\n", a.Error)
		}
		return 1
	}
	return 0
}
