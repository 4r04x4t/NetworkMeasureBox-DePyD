package routerd

import (
	"bytes"
	"encoding/json"
	"errors"

	"nmb/internal/speed/runner"
	"nmb/internal/statefile"
)

// The request file of a person's speed test (package RTFIX2, fault 5): on the 25 MB router a
// second Go process (nmbd --speedtest, --status) cannot start in time, so root asks the running
// daemon through a file instead of the control socket, and no new Go process runs. Root (the
// busybox client /usr/sbin/nmb-speedtest) writes askName into the daemon's run folder: two lines
// "id=ID" (1-16 of [a-z0-9]) and "verb=run" or "verb=stop". The daemon reads it at a tick, only
// as a regular file of one link that belongs to uid 0 (the daemon's own user, which the broker
// shares, cannot make such a file), removes it, and does what speed.run or speed.stop does with
// the same runner: the same origin (a person's), queue and refusals. The answer is answerName,
// the daemon's own file (0640): the id, a code, and the job as speed.job shows it, rewritten at
// each tick until the job is done.
const (
	askName     = "speed.ask"
	answerName  = "speed.ans"
	askMaxBytes = 64
	// answerMax stays below the daemon's per-file limit (fsize 16 KiB, /etc/init.d/nmbd).
	answerMax = 8 << 10
	maxAskID  = 16
)

// Codes of the answer file.
const (
	askAccepted      = "accepted"
	askStopped       = "stopped"
	askBadRequest    = "bad_request"
	askNotConfigured = "not_configured"
	askBusy          = "busy"
	askUnavailable   = "unavailable"
	askTooLong       = "answer_too_long"
)

// askAnswer is the content of answerName.
type askAnswer struct {
	ID      string          `json:"id"`
	Code    string          `json:"code"`
	Stopped []int64         `json:"stopped,omitempty"`
	Job     *runner.JobView `json:"job,omitempty"`
}

// askPart is the state of the request file between ticks: the job of the last request until it
// is done.
type askPart struct {
	id    string
	job   int64
	state string
	// owner is the uid a request file must have: 0 (root) in the daemon, a test's own uid.
	owner uint32
}

// askRunner is what the request file uses of the runner.
type askRunner interface {
	Submit() (int64, bool, error)
	Job(id int64) (runner.JobView, bool)
	Stop(id int64) []int64
}

// askTick reads a new request, or follows the job of the last one.
func (dm *daemon) askTick() {
	if dm.speed.run == nil || dm.dir == nil {
		return
	}
	dm.askStep(dm.speed.run)
}

func (dm *daemon) askStep(run askRunner) {
	data, err := dm.dir.Read(askName, statefile.FileRule{UID: dm.ask.owner, GID: statefile.AnyGroup, MaxBytes: askMaxBytes})
	if err == nil || statefile.ReasonOf(err) != statefile.ReasonMissing {
		// read or refused: either way the name is taken away, so a bad file is not read again
		_ = dm.dir.Remove(askName)
		dm.askNew(run, data, err)
		return
	}
	a := &dm.ask
	if a.job == 0 || a.state == jobStateDone {
		return
	}
	v, ok := run.Job(a.job)
	if !ok {
		v = runner.JobView{ID: a.job, State: jobStateDone}
	}
	if v.State != a.state {
		a.state = v.State
		dm.askWrite(askAnswer{ID: a.id, Code: askAccepted, Job: &v})
	}
}

// askNew handles one request file (err: the strict read refused it).
func (dm *daemon) askNew(run askRunner, data []byte, err error) {
	id, verb, ok := parseAsk(data)
	dm.ask.id, dm.ask.job, dm.ask.state = id, 0, ""
	if err != nil || !ok {
		dm.log.emit(record{level: levelWarn, event: "speed_ask_refused", msg: "speed-test request file refused"})
		dm.askWrite(askAnswer{ID: id, Code: askBadRequest})
		return
	}
	if verb == "stop" {
		ids := run.Stop(0)
		dm.log.emit(record{level: levelInfo, event: "speed_ask_stop", msg: "speed tests stopped from the request file", values: []kv{{"jobs", int64(len(ids))}}})
		dm.askWrite(askAnswer{ID: id, Code: askStopped, Stopped: ids})
		return
	}
	job, _, err := run.Submit()
	code := askAccepted
	switch {
	case errors.Is(err, runner.ErrNotConfigured):
		code = askNotConfigured
	case errors.Is(err, runner.ErrQueueFull):
		code = askBusy
	case err != nil:
		code = askUnavailable
	}
	if code != askAccepted {
		dm.askWrite(askAnswer{ID: id, Code: code})
		return
	}
	dm.log.emit(record{level: levelInfo, event: "speed_ask_run", msg: "speed test started from the request file", values: []kv{{"job_id", job}}})
	v, ok := run.Job(job)
	if !ok {
		v = runner.JobView{ID: job, State: jobStateQueued}
	}
	dm.ask.job, dm.ask.state = job, v.State
	dm.askWrite(askAnswer{ID: id, Code: askAccepted, Job: &v})
}

// askWrite writes the answer; a job too long for answerMax is written without its rows.
func (dm *daemon) askWrite(ans askAnswer) {
	data, err := json.Marshal(ans)
	if err == nil && len(data) >= answerMax && ans.Job != nil {
		short := *ans.Job
		short.Rows = nil
		ans.Code, ans.Job = askTooLong, &short
		data, err = json.Marshal(ans)
	}
	if err == nil {
		rule := statefile.FileRule{UID: dm.rule.UID, GID: statefile.AnyGroup, Mode: markerMode, MaxBytes: answerMax}
		err = dm.dir.WriteAtomic(answerName, append(data, '\n'), rule)
	}
	if err != nil {
		dm.log.emit(record{level: levelWarn, event: "speed_ask_answer_failed", msg: "speed-test answer file not written",
			values: []kv{{"reason", string(statefile.ReasonOf(err))}}})
	}
}

// parseAsk reads "id=ID\nverb=VERB\n"; an id that does not fit is "" (the answer names none).
func parseAsk(data []byte) (id, verb string, ok bool) {
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	if len(lines) != 2 {
		return "", "", false
	}
	rawID, okID := bytes.CutPrefix(lines[0], []byte("id="))
	rawVerb, okVerb := bytes.CutPrefix(lines[1], []byte("verb="))
	if !okID || !okVerb || !askIDOK(rawID) {
		return "", "", false
	}
	id, verb = string(rawID), string(rawVerb)
	return id, verb, verb == "run" || verb == "stop"
}

// askIDOK: 1-16 of [a-z0-9].
func askIDOK(b []byte) bool {
	if len(b) < 1 || len(b) > maxAskID {
		return false
	}
	for _, c := range b {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
