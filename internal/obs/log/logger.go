package log

import (
	"strings"
	"time"
)

// eventOK is the grammar of an event code: [a-z][a-z0-9_.]{1,63} (F-04c 3.6.1).
func eventOK(s string) bool { return grammarOK(s, 2, 64, setLower, setLower+setDigits+"_.") }

// subOK is the grammar of a sub-component: [a-z][a-z0-9_]{0,31} (F-04c 3.6.1: a code ≤ 32).
func subOK(s string) bool { return keyOK(s) }

// eventBad replaces an invalid event code; the given code goes into values.event_given.
const eventBad = "bad_event"

// eventComponentStart is the event whose lines the persistent tail keeps at any level (F-04c
// 3.6.5; C-03c writes it).
const eventComponentStart = "component_start"

// ringLevel is the lowest level the ring keeps for a component at level eff (F-04c 3.6.4): debug
// at every level, and trace only while the component is at trace.
func ringLevel(eff Level) Level {
	if eff <= LevelTrace {
		return LevelTrace
	}
	return min(eff, LevelDebug)
}

// Logger is the log of one component (and optionally one sub-component), given to it by P-10's
// wiring. Its methods never block on a sink and never fail.
type Logger struct {
	st  *compState
	sub string
}

// Component is the logger's component.
func (l *Logger) Component() Component { return l.st.comp }

// Sub returns the logger of a sub-component (F-04c 3.2: logs only). A sub outside the grammar is
// left out of the line.
func (l *Logger) Sub(sub string) *Logger { return &Logger{st: l.st, sub: sub} }

// Enabled reports whether a line of this level would be kept at all (the ring or the sinks).
func (l *Logger) Enabled(lvl Level) bool { return lvl >= ringLevel(l.st.level.effective()) }

// Trace logs per-packet detail (C03-R01); kept only while the component is at trace.
func (l *Logger) Trace(event, msg string, fs ...Field) { l.log(LevelTrace, event, msg, nil, false, fs) }

// Debug logs developer detail; the ring keeps it at every level (F-04c 3.6.4).
func (l *Logger) Debug(event, msg string, fs ...Field) { l.log(LevelDebug, event, msg, nil, false, fs) }

// Info logs a normal change of state, also an expected recovery (brief 3.1.2).
func (l *Logger) Info(event, msg string, fs ...Field) { l.log(LevelInfo, event, msg, nil, false, fs) }

// Warn logs a degraded state, a limit reached or a fallback.
func (l *Logger) Warn(event, msg string, fs ...Field) { l.log(LevelWarn, event, msg, nil, false, fs) }

// WarnErr is Warn with the error text (no stack; brief 3.1.4).
func (l *Logger) WarnErr(event, msg string, err error, fs ...Field) {
	l.log(LevelWarn, event, msg, err, false, fs)
}

// Error logs an operation that failed and was not done, with the error text and the call-site
// stack (KF-0173, REQ-CL-0304).
func (l *Logger) Error(event, msg string, err error, fs ...Field) {
	l.log(LevelError, event, msg, err, true, fs)
}

// Crit logs that the component cannot do its job or data is at risk, with error and stack.
func (l *Logger) Crit(event, msg string, err error, fs ...Field) {
	l.log(LevelCrit, event, msg, err, true, fs)
}

// callDepth is the number of frames between the caller of a Logger method and prepare.
const callDepth = 3

func (l *Logger) log(lvl Level, event, msg string, err error, stack bool, fs []Field) {
	st := l.st
	eff := st.level.effective()
	if lvl < ringLevel(eff) {
		return
	}
	p := st.prepare(lvl, l.sub, event, msg, err, stack, fs, callDepth)
	if st.core.repeat.suppress(p) {
		return
	}
	st.core.emit(p, lvl >= eff, 0)
}

// prepare scrubs and encodes the fields of one line outside every lock (brief 3.1.6), with the
// call-site stack (error and crit), src (trace and debug) and the stamp.
func (st *compState) prepare(lvl Level, sub, event, msg string, err error, stack bool, fs []Field,
	skip int) *parts {
	p := st.prepareText(lvl, sub, event, msg, err, fs)
	if stack {
		if text, ok := p.scrub.text(callerStack(skip + 1)); ok {
			p.stack.orig = escapedString(text)
		}
		p.own = p.vp.own(p.given, p.hasGiven, 0)
	}
	if lvl <= LevelDebug {
		p.src = callerSrc(skip + 1)
	}
	st.core.stamp(p)
	return p
}

// prepareText is the text part of prepare: sub, the event code, msg, values and err.
func (st *compState) prepareText(lvl Level, sub, event, msg string, err error, fs []Field) *parts {
	ts := &textScrub{s: st.core.scrub.get()}
	p := &parts{st: st, level: lvl, comp: st.comp.code, event: event, scrub: ts}
	p.vp = &valuesPrep{scrub: ts}
	if sub != "" && subOK(sub) {
		p.sub = sub
	} else if sub != "" {
		p.vp.refuse("sub")
	}
	if !eventOK(event) {
		p.event = eventBad
		p.given, p.hasGiven = ts.text(cutRaw(event, givenMax))
		st.core.count.badEvents.Add(1)
	}
	if text, ok := ts.text(msg); ok {
		p.msg.orig = escapedString(text)
	} else {
		p.msg.orig = escapedString(withheldMsg)
	}
	p.members = p.vp.members(fs, false)
	p.ev, p.hasEv = p.vp.ev, p.vp.hasEv
	if err != nil {
		if text, ok := ts.text(err.Error()); ok {
			p.err.orig, p.hasErr = escapedString(text), true
		}
	}
	p.own = p.vp.own(p.given, p.hasGiven, 0)
	return p
}

// cutRaw keeps at most n bytes of s at a rune boundary (the given event code).
func cutRaw(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

// stamp sets the line's time, boot, mono, pid and clock (F-04c 3.6.1; B24 for an unknown boot).
func (c *Core) stamp(p *parts) {
	p.time = c.clk.Wall()
	p.pid = c.pid
	bs, ok := c.clk.Boot()
	if !ok || !bootOK(bs.Boot) {
		p.boot, p.mono, p.unsynced = unknownBoot, 0, true
	} else {
		p.boot, p.mono = bs.Boot, bs.Ms
	}
	if c.synced == nil || !c.synced() {
		p.unsynced = true
	}
}

// bootOK is the boot of a line: the first 8 lower-case hex digits of the boot id.
func bootOK(s string) bool { return grammarOK(s, 8, 8, setHex, setHex) }

// emit fits a prepared line to its limits and dispatches it.
func (c *Core) emit(p *parts, toSinks bool, skip sinkSet) int64 {
	e := p.fit()
	return c.dispatch(p.st, p, e, toSinks, skip)
}

// flushRepeat writes the line of a repeat window that counted repeats (brief 3.1.5 point 2):
// the newest suppressed line with values.repeated = the count, stamped now.
func (c *Core) flushRepeat(p *parts, count int64) {
	q := *p
	own := []member{newMember(appendInt([]byte(`"`+keyRepeated+`":`), count), 0)}
	q.own = append(own, p.own...)
	c.stamp(&q)
	c.emit(&q, q.level >= q.st.level.effective(), 0)
}

// Once reports whether a "once per period" line should be written now (brief 3.1.5): true at the
// first call of a key and again only after period has passed on the monotonic clock since the
// last true; the mark is kept until the period ends and is reset only by this component's own
// calls (KF-0151).
func (l *Logger) Once(key string, period time.Duration) bool { return l.st.once.due(key, period) }
