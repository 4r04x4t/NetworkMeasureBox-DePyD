//go:build !router

package config

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/config/speedconf"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Codes and keys of this area.
const (
	codeSaveFailed  = "save_failed"
	codeBusy        = "busy"
	codeFeatureOff  = "feature_off"
	keyWebActions   = "web.actions"
	issueKeyPrefix  = "config.error."
	eventChanged    = "web_settings_changed"
	eventReset      = "web_settings_reset"
	componentSpeed  = "speed"
	sourceCleared   = "" // a cleared web value: Encode leaves it out
	detailForbidden = "this key is not set from the web page on this build"
)

// setAnswer is the body of an accepted config.set (F-04e 4.9).
type setAnswer struct {
	SavedKeys []string `json:"saved_keys"`
	Warnings  []string `json:"warnings"`
	Apply     apply    `json:"apply"`
}

type apply struct {
	Reload  []string `json:"reload"`
	Restart []string `json:"restart"`
}

// plan is a checked change set: the view to encode and the API names it changes.
type plan struct {
	view           []speedconf.WebValue
	changed, reset []string
	// the bot's keys (package BOTCONF): the new stored map and the API names it changes
	bot                  map[string]string
	botChanged, botReset []string
}

// serveSet is config.set: one save at a time; the area's limit; every member checked; the
// password re-check; one write. Nothing is written before the password is right, and a refusal
// at any step writes nothing.
func (a *Area) serveSet(r *server.Request) server.Answer {
	if !a.save.TryLock() {
		return server.Answer{Err: &server.Error{Code: codeBusy, Detail: "another settings change is being saved"}}
	}
	defer a.save.Unlock()
	a.mu.Lock()
	wait := a.changes.wait(a.now())
	a.mu.Unlock()
	if wait > 0 {
		return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "the settings' limit",
			RetryAfterS: retryAfter(wait)}}
	}
	conf := a.d.Settings.Read()
	if conf.Override.State == speedconf.OverrideOff {
		// root's file does not let the page set anything ([web] actions is not all): a save would
		// be stored and never read (RT-WEB-2's switch, read fresh).
		return server.Answer{Err: &server.Error{Code: codeFeatureOff, Detail: "root's settings file does not allow settings from the web page",
			Params: map[string]any{"key": keyWebActions}}}
	}
	p, refusal := a.check(r, &conf)
	if refusal != nil {
		return server.Answer{Err: refusal}
	}
	if refusal = loginRefusal(r.Confirm([]byte(r.Body.Str(memberRecheck)))); refusal != nil {
		return server.Answer{Err: refusal}
	}
	if refusal = a.write(p); refusal != nil {
		return server.Answer{Err: refusal}
	}
	a.mu.Lock()
	a.changes.add(a.now())
	a.mu.Unlock()
	return server.Answer{Body: a.answer(p)}
}

// check runs every member's check and gathers the refusals (all or nothing): a key the web may
// not write is 403 at once, the values' and clear's issues one 400 invalid.
func (a *Area) check(r *server.Request, conf *speedconf.Settings) (plan, *server.Error) {
	if e := a.forbiddenSent(r); e != nil {
		return plan{}, e
	}
	p := plan{view: a.d.Table.View(conf)}
	var issues []server.Issue
	issue := func(field, code string) {
		issues = append(issues, server.Issue{Field: field, Code: code, Key: issueKeyPrefix + code})
	}
	cleared, botCleared, e := a.clearList(r, issue)
	if e != nil {
		return plan{}, e
	}
	for i := range a.names.web {
		n, v := &a.names.web[i], &p.view[i]
		if slices.Contains(cleared, i) {
			if r.Body.Has(n.api) {
				issue(n.api, server.CodeInvalid) // set and cleared at once
			} else if v.Source == speedconf.SourceWeb {
				v.Source = sourceCleared
				p.reset = append(p.reset, n.api)
			}
			continue
		}
		if !r.Body.Has(n.api) || strings.TrimSpace(r.Body.Str(n.api)) == keepMark {
			continue
		}
		canon, code := a.d.Table.Check(n.form, r.Body.Str(n.api))
		if code == "" && canon == v.Value {
			continue // the effective value: no change, so no lock applies (M5)
		}
		if code == "" && a.d.Table.Locked(n.form, conf) {
			code = speedconf.CodeLockedByFile
		}
		if code != "" {
			issue(n.api, code)
			continue
		}
		v.Value, v.Source = canon, speedconf.SourceWeb
		p.changed = append(p.changed, n.api)
	}
	if len(a.names.bot) > 0 {
		stored, err := a.readBot()
		if err != nil {
			return plan{}, &server.Error{Code: codeSaveFailed, Detail: "the bot settings could not be read"}
		}
		p.bot = stored
		for _, n := range a.names.bot {
			if slices.Contains(botCleared, n.key) {
				if r.Body.Has(n.api) {
					issue(n.api, server.CodeInvalid)
				} else if _, ok := p.bot[n.key]; ok {
					delete(p.bot, n.key)
					p.botReset = append(p.botReset, n.api)
				}
				continue
			}
			if !r.Body.Has(n.api) || strings.TrimSpace(r.Body.Str(n.api)) == keepMark {
				continue
			}
			canon, code := CheckBotValue(a.keys, n.key, r.Body.Str(n.api))
			if code != "" {
				issue(n.api, code)
				continue
			}
			if cur, src := botValue(a.keys, p.bot, n.key); cur == canon && src == sourceWeb {
				continue
			}
			p.bot[n.key] = canon
			p.botChanged = append(p.botChanged, n.api)
		}
	}
	if len(issues) > 0 {
		return plan{}, &server.Error{Code: server.CodeInvalid, Issues: issues,
			Detail: strconv.Itoa(len(issues)) + " refused; nothing was saved"}
	}
	return p, nil
}

// forbiddenSent is 403 for the first member (in name order) that names a key the web may not
// write here.
func (a *Area) forbiddenSent(r *server.Request) *server.Error {
	sent := make([]string, 0, len(a.names.forbidden))
	for name := range a.names.forbidden {
		if r.Body.Has(name) {
			sent = append(sent, name)
		}
	}
	if len(sent) == 0 {
		return nil
	}
	slices.Sort(sent)
	return forbidden(sent[0], a.names.forbidden[sent[0]])
}

func forbidden(member, key string) *server.Error {
	return &server.Error{Code: server.CodeForbidden, Detail: detailForbidden,
		Params: map[string]any{"key": key, "field": member}}
}

// clearList is the places of the web keys named in clear; a key the web may not write is 403, a
// name that is no key an issue (by its place in the list: no value of the request is echoed).
func (a *Area) clearList(r *server.Request, issue func(field, code string)) ([]int, []string, *server.Error) {
	var out []int
	var bot []string
	for i, name := range r.Body.List(memberClear) {
		if key, ok := a.names.forbidden[name]; ok {
			return nil, nil, forbidden(name, key)
		}
		if b := slices.IndexFunc(a.names.bot, func(e entry) bool { return e.api == name }); b >= 0 {
			bot = append(bot, a.names.bot[b].key)
			continue
		}
		at := slices.IndexFunc(a.names.web, func(e entry) bool { return e.api == name || e.alias != "" && e.alias == name })
		if at < 0 {
			issue(memberClear+"["+strconv.Itoa(i)+"]", server.CodeUnknownField)
			continue
		}
		out = append(out, at)
	}
	return out, bot, nil
}

// loginRefusal is the refusal of a password re-check that was not right (nil when it was).
func loginRefusal(ans lite.LoginAnswer) *server.Error {
	switch ans.Result {
	case lite.LoginOK:
		return nil
	case lite.LoginFailed:
		return &server.Error{Code: server.CodeBadCredentials, Detail: "the current password is wrong"}
	case lite.LoginLocked:
		return &server.Error{Code: server.CodeLoginLocked, Detail: "too many failed logins", RetryAfterS: retryAfter(ans.Retry)}
	case lite.LoginBusy:
		return &server.Error{Code: server.CodeRateLimited, Detail: "another password is being checked", RetryAfterS: retryAfter(ans.Retry)}
	case lite.LoginNoSession:
		return &server.Error{Code: server.CodeSessionExpired, Detail: "the session has ended"}
	case lite.LoginNoLogin:
		return &server.Error{Code: server.CodeNotConfigured, Detail: "no login is set on this box"}
	}
	return &server.Error{Code: server.CodeUnavailable, Detail: "the password could not be checked"}
}

// write stores the plan: nothing when it changes nothing, the override file when web values
// remain, else the file removed (clear of every key = the old reset).
func (a *Area) write(p plan) *server.Error {
	if len(p.botChanged)+len(p.botReset) > 0 {
		if err := a.d.Bot.Write(p.bot); err != nil {
			return &server.Error{Code: codeSaveFailed, Detail: "the bot settings could not be saved"}
		}
		if a.d.Audit != nil {
			a.d.Audit(eventChanged, slices.Concat(p.botChanged, p.botReset))
		}
	}
	if len(p.changed)+len(p.reset) == 0 {
		return nil
	}
	var err error
	if data := a.d.Table.Encode(p.view); len(data) > 0 {
		err = a.d.Settings.Write(data)
	} else {
		err = a.d.Settings.Remove()
	}
	switch {
	case errors.Is(err, speedconf.ErrNoStick):
		return &server.Error{Code: server.CodeUnavailable, Detail: "the data stick is not mounted; nothing was saved"}
	case err != nil:
		return &server.Error{Code: codeSaveFailed, Detail: "the settings could not be saved"}
	}
	if a.d.Audit != nil {
		if len(p.changed) > 0 {
			a.d.Audit(eventChanged, slices.Concat(p.changed, p.reset))
		} else {
			a.d.Audit(eventReset, slices.Clone(p.reset))
		}
	}
	return nil
}

// answer is the body of an accepted save.
func (a *Area) answer(p plan) setAnswer {
	ans := setAnswer{SavedKeys: slices.Concat(p.changed, p.reset, p.botChanged, p.botReset), Warnings: []string{},
		Apply: apply{Reload: []string{}, Restart: []string{}}}
	if ans.SavedKeys == nil {
		ans.SavedKeys = []string{}
	}
	if len(p.changed)+len(p.reset) > 0 {
		ans.Apply.Reload = []string{componentSpeed}
	}
	if len(p.botChanged)+len(p.botReset) > 0 {
		ans.Apply.Restart = []string{componentBot}
	}
	return ans
}
