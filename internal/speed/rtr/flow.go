//go:build !router

package rtr

import (
	"context"
	"encoding/json"
	"errors"

	"nmb/internal/speed"
)

// measure is steps 1-12 of brief 4.1 after the gate: settings, testRequest, the wait, the RMBT
// test, the submission and the result. One run sends one testRequest, never a second test
// (KF-0225).
func (r *run) measure(ctx context.Context, consent *ConsentRecord, rec *record) speed.Result {
	e := r.e
	cc := &controlConn{r: r, svc: e.svc}
	uuid := clientUUID(e.deps.State, e.svc)
	terms, err := cc.settings(ctx, consent, uuid)
	if err != nil {
		return r.controlFailed(ctx, rec, err)
	}
	rec.TermsVersion = consent.TermsVersion
	if terms.Version > consent.TermsVersion {
		e.log("rtr_terms_changed")
		return r.fail(rec, ReasonTermsChanged, nil)
	}
	if uuid == "" {
		if terms.UUID == "" {
			return r.fail(rec, ReasonControlError, nil)
		}
		uuid = terms.UUID
		if err := e.deps.State.Write(stateName(e.svc.ID, fileUUID), []byte(uuid+"\n")); err != nil {
			e.log("rtr_state_write_failed")
		}
	}
	body, loop := r.testBody(uuid, cc.family)
	p, err := cc.testRequest(ctx, body)
	if err != nil {
		return r.controlFailed(ctx, rec, err)
	}
	r.keepLoop(loop, p.loopUUID)
	rec.fromParams(p, cc.family, loop)
	rec.beginMs = body.Time
	if err := r.req.Clock.Sleep(ctx, p.wait); err != nil {
		return r.fail(rec, r.ctxReason(ctx), nil)
	}
	t := &test{r: r, p: p, src: nil}
	out := t.run(ctx)
	rec.fromTest(out)
	if out.reason != "" && out.reason != speed.ReasonPartial {
		return r.fail(rec, out.reason, nil)
	}
	if out.reason == "" {
		if ref := r.submit(ctx, cc, uuid, p, out, rec, terms.ShareURL); ref != nil {
			return r.fail(rec, ReasonRefused, ref)
		}
	}
	return r.result(rec, p, out)
}

// testBody is the testRequest body; a scheduled or collector run carries RTR's loop-mode fields
// (brief 4.1 step 2), a person's run none.
func (r *run) testBody(uuid string, family int) (testRequestBody, *loopState) {
	e := r.e
	b := testRequestBody{UUID: uuid, Client: serverTypeRMBT, Version: testSetVersion, Type: clientType,
		Platform: platformName, Product: productName, SoftwareVersion: e.deps.Version,
		SoftwareRevision: e.deps.Version, Language: languageEnglish, Timezone: timezoneUTC,
		Time: r.req.Clock.Wall().UnixMilli(), Capabilities: caps{RMBTHTTP: true}}
	switch family {
	case 4:
		b.ProtocolVersion = "ipv4"
	case 6:
		b.ProtocolVersion = "ipv6"
	}
	if e.cfg.ServerUUID != "" {
		b.PreferServer, b.UserServer = e.cfg.ServerUUID, true
	}
	if r.req.Trigger != speed.TriggerScheduled && r.req.Trigger != speed.TriggerCollector {
		return b, nil
	}
	l := readLoop(e.deps.State, e.svc).next(max(e.cfg.IntervalMin, 0), b.Time)
	b.UserLoopMode = true
	b.LoopInfo = &loopModeJ{MaxDelay: l.MaxDelay, TestCounter: l.Counter, LoopUUID: l.LoopUUID}
	return b, &l
}

// keepLoop stores the series with the loop UUID the answer gave.
func (r *run) keepLoop(l *loopState, loopUUID string) {
	if l == nil {
		return
	}
	if loopUUID != "" {
		l.LoopUUID = loopUUID
	}
	b, err := json.Marshal(l)
	if err == nil {
		err = r.e.deps.State.Write(stateName(r.e.svc.ID, fileLoop), b)
	}
	if err != nil {
		r.e.log("rtr_state_write_failed")
	}
}

// controlFailed maps a failed control call: a refusal carries the pause (D2), a cancel or the
// budget stop wins over the call's own error.
func (r *run) controlFailed(ctx context.Context, rec *record, err error) speed.Result {
	if ctx.Err() != nil {
		return r.fail(rec, r.ctxReason(ctx), nil)
	}
	var ce *controlError
	if !errors.As(err, &ce) {
		return r.fail(rec, ReasonControlError, nil)
	}
	r.e.log(string(ce.reason))
	if ce.text != "" {
		rec.ControlError = ce.text
	}
	if ce.reason == ReasonRefused {
		return r.fail(rec, ReasonRefused, r.refusal(rec, ce, "control"))
	}
	if ce.status != 0 {
		rec.HTTPStatus = ce.status
	}
	return r.fail(rec, ce.reason, nil)
}

// refusal is the runner's refusal record (D2, D13): Retry-After as given, with no upper cut.
func (r *run) refusal(rec *record, ce *controlError, phase string) *speed.Refused {
	ref := &speed.Refused{Service: Code + ":" + r.e.svc.ID, Phase: phase, Code: int32(ce.status)} // #nosec G115 -- an HTTP status
	rec.Refusal = &refusalRec{HTTPStatus: ce.status}
	if ce.retryAfter >= 0 {
		ref.RetryAfter = secondsDuration(ce.retryAfter)
		v := ce.retryAfter
		rec.Refusal.RetryAfterS = &v
	}
	return ref
}

// ctxReason is the reason of an ended context: the budget stop, a cancel or the deadline.
func (r *run) ctxReason(ctx context.Context) speed.Reason {
	switch {
	case r.stopped.Load():
		return speed.ReasonDataBudget
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return ReasonTimeout
	}
	return speed.ReasonCancelled
}

// Terms reads the service's current terms for the consent screen (F-04e speed.rtr.terms, brief
// B8): one settings call without a UUID and with accepted false, so RTR registers no client
// (brief 4.7). Only req.Dial and req.Clock are used.
func (e *Engine) Terms(ctx context.Context, req speed.Request) (Terms, error) {
	if req.Dial == nil || req.Clock == nil {
		return Terms{}, errors.New("rtr: Dial and Clock are required")
	}
	r := &run{e: e, req: &req}
	t, err := (&controlConn{r: r, svc: e.svc}).settings(ctx, nil, "")
	t.UUID = ""
	return t, err
}
