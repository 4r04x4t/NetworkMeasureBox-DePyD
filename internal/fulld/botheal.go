//go:build !router

package fulld

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"nmb/internal/botstat"
	"nmb/internal/ipc"
	"nmb/internal/maint"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
)

// The bot's self-heal verbs (package HEAL slice 3; internal/botstat heal.go): heal.status sums
// up the maintenance helper's status; heal.request writes one request of the fixed form for the
// helper, as the maintenance page does (owner's chat only on the bot's side; root and the bot
// here). The helper checks the request again and notes it in its history (by "bot").

// healStaleAfter: the helper's newest audit is older than this (it runs every hour).
const healStaleAfter = 2 * 3600

// botHeal are the verbs' outside parts; a seam for the tests.
type botHeal struct {
	status func() (maint.Status, error)
	write  func(b []byte) error
	random func(p []byte) error
	now    func() time.Time
}

// realBotHeal reads the helper's status and writes nmbd's request file.
func (p Places) realBotHeal(now func() time.Time) botHeal {
	dir := filepath.Join(p.StateRoot, folderName, maintFolder)
	return botHeal{status: func() (maint.Status, error) { return maint.ReadStatus(maint.StatusFile()) },
		write: func(b []byte) error { return writeWant(dir, b) }, random: kernrand.Read, now: now}
}

// verbs are heal.status and heal.request (root; routerd opens them to the bot).
func (h botHeal) verbs() []ipc.Verb {
	callers := ipc.Callers{Components: []string{routerd.RootComponent}}
	return []ipc.Verb{
		{Spec: ipc.Spec{Name: botstat.VerbHeal, Callers: callers}, Handle: func(context.Context, *ipc.Request) (any, error) {
			return h.summary(), nil
		}},
		{Spec: ipc.Spec{Name: botstat.VerbHealRequest, Callers: callers}, Handle: h.request},
	}
}

// summary is the helper's status in the bot's fixed form.
func (h botHeal) summary() botstat.Heal {
	st, err := h.status()
	if err != nil {
		return botstat.Heal{Helper: "missing", Failed: []string{}, Files: []botstat.HealFile{}, Steps: []botstat.HealStep{}}
	}
	out := botstat.Heal{Helper: "ok", Checked: st.Checked, Failed: []string{}, Files: []botstat.HealFile{}, Steps: []botstat.HealStep{}}
	if h.now().Unix()-st.Checked > healStaleAfter {
		out.Helper = "stale"
	}
	for _, s := range st.Services {
		if !maint.UnitAllowed(s.Unit) || !s.Loaded {
			continue
		}
		out.Units++
		if s.Active == "failed" {
			out.Failed = append(out.Failed, s.Unit)
		}
	}
	if st.Heal == nil {
		return out
	}
	hl := st.Heal
	out.AutoOn, out.AutoN, out.AutoMin = hl.Policy.On, hl.Policy.Failures, hl.Policy.Minutes
	out.Nmbd, out.Rollback = word(hl.Nmbd, "unknown"), word(hl.Rollback, "unknown")
	for _, f := range hl.Settings {
		if maint.SettingAllowed(f.File) {
			out.Files = append(out.Files, botstat.HealFile{File: f.File, State: word(f.State, "unknown"), Good: f.Good})
		}
	}
	for _, e := range hl.History[max(0, len(hl.History)-5):] {
		s := botstat.HealStep(e)
		if s.Check() {
			out.Steps = append(out.Steps, s)
		}
	}
	if !out.Check() { // the helper's file is read as it is; never pass on a part not of its form
		return botstat.Heal{Helper: "missing", Failed: []string{}, Files: []botstat.HealFile{}, Steps: []botstat.HealStep{}}
	}
	return out
}

// request writes the helper's request for one bot action of the fixed form.
func (h botHeal) request(_ context.Context, req *ipc.Request) (any, error) {
	var a botstat.HealArgs
	if req.Decode(&a) != nil || !a.Valid() {
		return nil, ipc.NewError(ipc.CodeInvalid, "not a heal request")
	}
	w := maint.Want{By: maint.ByBot}
	switch a.Action {
	case botstat.HealAudit:
		w.Action = maint.ActAudit
	case botstat.HealRestart:
		w.Action, w.Unit = maint.ActRestart, a.Target
	case botstat.HealRestore:
		w.Action, w.File = maint.ActSettingsRestore, a.Target
	}
	id, err := sendWant(h.random, h.write, w)
	if errors.Is(err, errWantRefused) {
		return nil, ipc.NewError(ipc.CodeRefused, "not a unit or file of the fixed lists")
	}
	if err != nil {
		return nil, ipc.NewError(ipc.CodeUnavailable, "the request cannot be written")
	}
	return botstat.HealAnswer{ID: id}, nil
}

// wantRefused: the request is not of the maintenance helper's form.
type wantRefused string

func (e wantRefused) Error() string { return string(e) }

const errWantRefused = wantRefused("fulld: not a request of the helper's form")

// sendWant is the one path of the bot's requests to the maintenance helper (heal.request and
// service.restart): it gives w a fresh id, holds it to the helper's own request form
// (maint.ParseWant) and writes it. It returns the id.
func sendWant(random, write func([]byte) error, w maint.Want) (string, error) {
	id := make([]byte, 8)
	if err := random(id); err != nil {
		return "", err
	}
	w.ID = hex.EncodeToString(id)
	b, err := json.Marshal(w)
	if err != nil {
		return "", err
	}
	if _, err := maint.ParseWant(b); err != nil {
		return "", errWantRefused
	}
	return w.ID, write(b)
}
