//go:build !router

package fulld

import (
	"context"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/routerd"
	"nmb/internal/update"
	"nmb/internal/web/api/swupdate"
	"nmb/internal/web/server"
)

// The software update (package P-02): nmbd's side is the stager in its own state folder's
// update/; the root helper (nmb-update.path, cmd/nmb-update-apply) installs. Web page and CLI
// (root, over the control socket) go through the same folder.

// Verbs of the update for root's CLI.
const (
	VerbUpdateCheck  = "update.check"
	VerbUpdateStage  = "update.stage"
	VerbUpdateStatus = "update.status"
	updateFolder     = "update"
	updateTimeout    = 10 * time.Minute
)

// stager is a stager on the daemon's update folder (the web area and the CLI verbs each hold
// one; every file is written whole through a rename, so two owner actions at once cannot leave a
// half-written staging: the last one wins).
func (p Places) stager(clk clock.Clock) *update.Stager {
	return &update.Stager{Dir: filepath.Join(p.StateRoot, folderName, updateFolder), Keys: update.Keys(),
		Get: update.NewHTTPGetter(nil), Base: update.ReleaseBase, Arch: runtime.GOARCH,
		Installed: installedBuild(debug.ReadBuildInfo), Now: clk.Wall}
}

// installedBuild is the running build's commit and commit time (zero when not recorded: every
// update is then refused as "installed version unknown").
func installedBuild(read func() (*debug.BuildInfo, bool)) update.Installed {
	var in update.Installed
	info, ok := read()
	if !ok || info == nil {
		return in
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			in.Commit = s.Value
		case "vcs.time":
			in.Time, _ = time.Parse(time.RFC3339, s.Value)
		}
	}
	return in
}

// updateArea registers update.* on the web server (owner only).
func (p Places) updateArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		s := p.stager(clk)
		a, err := swupdate.New(swupdate.Deps{
			Status: func() update.Status { return update.ReadStatus(s.Dir) },
			Check:  s.Check, Stage: s.Stage, Audit: gp.Audit})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// UpdateAnswer is the update verbs' answer.
type UpdateAnswer struct {
	State     string `json:"state"`
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Installed string `json:"installed,omitempty"`
	Error     string `json:"error,omitempty"`
}

// updateVerbs are root's update verbs.
func (p Places) updateVerbs(clk clock.Clock) []ipc.Verb {
	callers := ipc.Callers{Components: []string{routerd.RootComponent}}
	spec := func(n string) ipc.Spec { return ipc.Spec{Name: n, Callers: callers, AnswerTimeout: updateTimeout} }
	run := func(f func(context.Context) (update.Offered, error), ok string) ipc.Handler {
		return func(ctx context.Context, _ *ipc.Request) (any, error) {
			o, err := f(ctx)
			a := UpdateAnswer{State: ok, Available: o.Available, Version: o.Version, Commit: o.Commit, Installed: o.Installed}
			switch {
			case err != nil:
				a.State, a.Error = update.StateFailed, err.Error()
			case !o.Available:
				a.State = update.StateUpToDate
			}
			return a, nil
		}
	}
	s := p.stager(clk)
	return []ipc.Verb{
		{Spec: spec(VerbUpdateCheck), Handle: run(s.Check, update.StateAvailable)},
		{Spec: spec(VerbUpdateStage), Handle: run(s.Stage, update.StateStaged)},
		{Spec: spec(VerbUpdateStatus), Handle: func(context.Context, *ipc.Request) (any, error) {
			st := update.ReadStatus(s.Dir)
			return UpdateAnswer{State: st.State, Version: st.Version, Commit: st.Commit, Installed: st.Installed, Error: st.Error}, nil
		}},
	}
}
