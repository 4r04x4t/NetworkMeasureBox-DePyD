package routerd

import (
	"context"
	"sync"
	"time"

	"nmb/internal/buildinfo"
	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// The status path of the daemon (package RT-1043b2; brief RT-1043b 3.5, B-R21, B-R22): the
// status record of F-04c 3.10.4 as internal/status builds it, served by the verb status.get on
// the control socket ctl.sock (0660) in the daemon's own run folder, through internal/ipc.
// status.watch is not served. The peer's uid comes from the kernel (SO_PEERCRED) and is looked
// up in the profile's fixed table (peers.go); a uid outside it may call nothing.
//
// What a client can and cannot do to the daemon: the server's goroutines (one accept loop, one
// per connection, at most 32 and 8 per uid) never touch the logger and never hold anything the
// loop waits for. The loop reads the record's parts and publishes them (a pointer swap behind
// a short lock); the server's notices are only counted (notices.go). At the stop the server is
// closed on a goroutine of its own and waited for for serverCloseBound at most, after the clean
// run marker is written. So a client that stalls, floods or never reads can neither hold up a
// tick nor the stop.

const (
	// statusMaxAge is the record's max_age_ms: three tick periods (brief 3.5).
	statusMaxAge = 3 * TickPeriod
	// publishEveryTicks: every third tick the record is published with fresh figures; the
	// ticks between only touch it (brief 3.1 point 5).
	publishEveryTicks = 3
	// listenRetry is the time between two tries to make the socket (brief 3.7).
	listenRetry = 60 * time.Second
	// serverCloseBound is how long the stop waits for the server to close.
	serverCloseBound = 500 * time.Millisecond
	// seccompDefaultErrno: the filter answers a call outside its list with an errno. It is
	// set only after sandbox.Proof.Check saw the kernel give that answer.
	seccompDefaultErrno = "errno"
	// revisionLen is how much of the build's revision the record shows.
	revisionLen = 12
)

// Error codes of the record (brief 3.7) and events of the status path.
const (
	errRunWrite     = "run_write_failed"
	errStatusListen = "status_listen_failed"
)

// statusPath is the daemon's publisher and server. Its fields belong to the daemon's loop,
// except notices and broken, which the server's goroutines reach.
type statusPath struct {
	pub       *status.Publisher
	srv       *ipc.Server
	listening bool
	// nextListen is when the socket is tried again (monotonic).
	nextListen clock.Mono
	// The wall time since when an error holds (ms); 0: it does not.
	listenFailedTS, writeFailedTS int64
	// dirty: the errors changed since the last publish.
	dirty        bool
	closeTimeout bool
	notices      noticeLog
	// broken is closed when a goroutine of the status path panicked: the loop then ends the
	// daemon with the fixed panic line.
	broken chan struct{}
	once   sync.Once
}

// fail reports a panic of a server goroutine to the loop. It never blocks.
func (st *statusPath) fail() { st.once.Do(func() { close(st.broken) }) }

// guarded wraps a verb's handler: the server runs it on a goroutine of its own, so a panic
// there would reach the runtime's printer, past the scrubber. It is answered as an internal
// error instead and ends the daemon through broken.
func (st *statusPath) guarded(h ipc.Handler) ipc.Handler {
	return func(ctx context.Context, req *ipc.Request) (res any, err error) {
		defer func() {
			if recover() != nil {
				st.fail()
				res, err = nil, ipc.NewError(ipc.CodeInternal, "internal error")
			}
		}()
		return h(ctx, req)
	}
}

// logLevel is the level source of the record: this sink has no run-time level (brief 3.6).
func logLevel() (level string, untilTS int64, hasUntil bool) { return levelInfo, 0, false }

// startStatus makes the publisher (state starting) and the server, tries the socket once and
// publishes the first record: ok, or degraded when a marker or the socket failed.
func (dm *daemon) startStatus() {
	st := &dm.status
	pub, err := status.NewPublisher(status.Options{Clock: dm.clock, Component: Component, MaxAge: statusMaxAge,
		LastRestart: status.Restart{Reason: dm.reason, TS: max(dm.marker.StartedTS, 0)}, Level: logLevel})
	if err != nil {
		dm.statusUnavailable()
		return
	}
	// F-04c 3.10.2: status.get may be called by any NMB component. status.watch has no row
	// here: its only caller is the API, which this build does not have.
	verb := pub.GetVerb(ipc.Spec{Callers: ipc.Callers{AnyComponent: true}})
	verb.Handle = st.guarded(verb.Handle)
	srv, err := ipc.NewServer(ipc.Config{Clock: dm.clock, Self: []string{Component}, Verbs: append(append(append([]ipc.Verb{verb}, dm.speedVerbs()...), dm.outageVerbs()...), append(dm.historyVerbs(), dm.termsVerbs()...)...),
		Peers: dm.peers, Notice: st.notices.add})
	if err != nil {
		dm.statusUnavailable()
		return
	}
	st.pub, st.srv = pub, srv
	// the first record with details is published before the socket serves, so no client reads
	// the bare starting record after the start line (round 3 of RT-WEB-1); a failed socket marks
	// the record dirty and it is published again, degraded
	dm.publish("")
	dm.listen()
	if st.dirty {
		dm.publish("")
	}
}

// statusUnavailable: the publisher or the server could not be made (their inputs are
// constants; a wall clock before 1970 is the one way). The daemon stays up without a status.
func (dm *daemon) statusUnavailable() {
	dm.log.emit(record{level: levelWarn, event: errStatusListen, msg: "status socket not made",
		values: []kv{{"reason", "internal"}}})
}

// listen makes the control socket and starts serving it. A failure is one line and the error
// status_listen_failed; the next try is listenRetry later (onTick). The daemon goes on.
func (dm *daemon) listen() {
	st := &dm.status
	if st.srv == nil || st.listening {
		return
	}
	ln, err := ipc.Listen(dm.dir, ipc.SocketName, statefile.AnyGroup)
	if err != nil {
		if st.listenFailedTS == 0 {
			st.listenFailedTS, st.dirty = dm.wallMs(), true
		}
		st.nextListen = dm.clock.Mono().Add(listenRetry)
		dm.log.emit(record{level: levelWarn, event: errStatusListen, msg: "status socket not made",
			values: []kv{{"reason", string(statefile.ReasonOf(err))}}})
		return
	}
	st.listening = true
	if st.listenFailedTS != 0 {
		st.listenFailedTS, st.dirty = 0, true
	}
	srv := st.srv
	spawn(func() { _ = srv.Serve(ln) }, st.fail)
	dm.log.emit(record{level: levelInfo, event: "status_listen_ok", msg: "status socket listening"})
}

// wallMs is the wall time as a since_ts: never 0, which means "no error" here.
func (dm *daemon) wallMs() int64 { return max(dm.clock.Wall().UnixMilli(), 1) }

// onTick is the status part of a tick: a due retry of the socket, the notices counted since
// the last tick, and the record: published with fresh figures every third tick and when its
// errors changed, touched otherwise.
func (dm *daemon) onTick() {
	st := &dm.status
	if st.srv != nil && !st.listening && !dm.clock.Mono().Before(st.nextListen) {
		dm.listen()
	}
	dm.flushNotices()
	dm.measureTick()
	if st.pub == nil {
		return
	}
	if st.dirty || dm.ticks%publishEveryTicks == 0 {
		dm.publish("")
		return
	}
	st.pub.Touch()
}

// flushNotices writes the lines of the server's notices counted since the last call: at every
// tick, and once more at the stop, after the server is closed.
func (dm *daemon) flushNotices() {
	for _, r := range noticeRecords(dm.status.notices.drain()) {
		dm.log.emit(r)
	}
}

// publish confirms the record with fresh details. state "" is ok, or degraded while an error
// holds.
func (dm *daemon) publish(state status.State) {
	st := &dm.status
	if st.pub == nil {
		return
	}
	errs := dm.statusErrors()
	if state == "" {
		state = status.StateOK
		if len(errs) > 0 {
			state = status.StateDegraded
		}
	}
	st.dirty = false
	if err := st.pub.Publish(status.Update{State: state, Errors: errs, Details: dm.details()}); err != nil {
		dm.log.emit(record{level: levelWarn, event: "status_publish_failed", msg: "status record not published"})
	}
}

// statusErrors are the record's current errors (brief 3.7).
func (dm *daemon) statusErrors() []status.ErrorItem {
	var out []status.ErrorItem
	if ts := dm.status.writeFailedTS; ts != 0 {
		out = append(out, status.ErrorItem{Code: errRunWrite, SinceTS: ts})
	}
	if ts := dm.status.listenFailedTS; ts != 0 {
		out = append(out, status.ErrorItem{Code: errStatusListen, SinceTS: ts})
	}
	return append(append(out, dm.measureErrors()...), dm.durableErrors()...)
}

// details are the members of the record's details, in the order of brief 3.5: codes and
// numbers only, no address, host name or path. A value that is not known is left out.
func (dm *daemon) details() []status.Member {
	var m []status.Member
	add := func(name string, v any) { m = append(m, status.Member{Name: name, Value: v}) }
	text := func(name, v string) {
		if v != "" {
			add(name, v)
		}
	}
	num := func(name string, f figure) {
		if f.ok {
			add(name, f.n)
		}
	}
	var mem Memory
	if dm.memory != nil {
		mem = dm.memory()
	}
	text("profile", dm.profile)
	add("pid", int64(dm.pid))
	add("uptime_s", int64(dm.clock.Mono().Sub(dm.started)/time.Second))
	if dm.counted {
		add("starts", dm.counts.Starts)
		add("unclean", dm.counts.Unclean)
	}
	text("sandbox", dm.sandbox)
	text("seccomp_default", dm.seccompDefault)
	num("gomaxprocs", mem.maxProcs)
	num("mem_limit_bytes", mem.memLimitB)
	num("gc_percent", mem.gcPercent)
	num("rss_kb", mem.rssKB)
	num("vm_data_kb", mem.vmDataKB)
	num("go_sys_kb", mem.goSysKB)
	num("go_heap_kb", mem.goHeapKB)
	if dm.synced != nil {
		if synced, ok := dm.synced(); ok {
			add("clock_synced", synced)
		}
	}
	if dm.syncSource != nil {
		text("clock_sync_source", dm.syncSource())
	}
	add("log_write_errors", dm.log.writeErrors())
	text("revision", dm.revision)
	text("commit_time", dm.commitTime)
	m = append(m, dm.measureMembers()...)
	m = append(m, dm.outageMembers()...)
	m = append(m, dm.speedDetails()...)
	m = append(m, dm.geoMembers()...)
	return append(append(m, dm.webMembers()...), dm.webLoginMember()...)
}

// closeServer closes the status server at the stop: every connection is closed and the
// server's goroutines end. It is waited for for d at most (serverCloseBound or what is left of
// the stop), on a goroutine of its own, so that nothing a client does can hold the stop.
func (dm *daemon) closeServer(d time.Duration) {
	srv := dm.status.srv
	if srv == nil {
		return
	}
	dm.status.srv = nil
	if !dm.bounded(func() { _ = srv.Close() }, d) {
		dm.status.closeTimeout = true
	}
}

// abandonServer closes the server of a run that ends without a stop (a panic) and does not
// wait for it: the process is about to exit.
func (dm *daemon) abandonServer() {
	if srv := dm.status.srv; srv != nil {
		dm.status.srv = nil
		spawn(func() { _ = srv.Close() }, func() {})
	}
}

// buildFacts are the revision (its first revisionLen digits) and the commit time the
// toolchain recorded; "" for one it did not record or that is not of its form.
func buildFacts(read buildinfo.ReadFunc) (revision, commitTime string) {
	if read == nil {
		return "", ""
	}
	fields, err := buildinfo.Read(read)
	if err != nil {
		return "", ""
	}
	for _, f := range fields {
		switch f.Key {
		case "revision":
			if len(f.Value) >= revisionLen && allLowerHex(f.Value) {
				revision = f.Value[:revisionLen]
			}
		case "commit-time":
			if _, err := time.Parse(time.RFC3339, f.Value); err == nil {
				commitTime = f.Value
			}
		}
	}
	return revision, commitTime
}

func allLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return s != ""
}
