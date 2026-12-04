//go:build !router

package speed

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"nmb/internal/speed/runner"
	"nmb/internal/web/server"
)

// The stream topic speed (A2, S02-R11): {job, latest, paused}. job is the running job, else the
// newest job the page started within the last hour, else null; latest is the newest row of
// any status, else null; paused is the engines in a refusal pause, each {engine, until_ms,
// reason}, in run order (an empty list: none). Watch runs only while a stream subscribes (the hub's rule), reads the
// runner's state and the store's newest id once a second, reads a row only when that id moved,
// and gives a value only when it changed.

const (
	TopicName = "speed"
	pollEvery = time.Second
	jobShown  = time.Hour
)

type topicValue struct {
	Job    *server.Job          `json:"job"`
	Latest json.RawMessage      `json:"latest"`
	Paused []runner.EnginePause `json:"paused"`
}

func (a *Area) topic() server.Topic {
	return server.Topic{Name: TopicName, Watch: a.watch}
}

// watch is the topic's source.
func (a *Area) watch(ctx context.Context, emit func(json.RawMessage)) {
	t := a.d.Clock.NewTicker(pollEvery)
	defer t.Stop()
	w := watcher{a: a, lastID: -1}
	for {
		if v, changed := w.value(); changed {
			emit(v)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
	}
}

// watcher keeps the last value and the newest row of one Watch.
type watcher struct {
	a      *Area
	lastID int64
	latest json.RawMessage
	sent   []byte
}

// value is the topic's value now and whether it differs from the last one given.
// The job is read before the rows: the runner stores a job's rows before it marks the job done,
// so a value that shows a job done also shows its row (never "done" with an older latest).
func (w *watcher) value() (json.RawMessage, bool) {
	job := w.a.shownJob()
	if id := w.a.d.Rows.LastID(); id != w.lastID {
		w.latest = w.a.newestRow(id)
		w.lastID = id
	}
	v := topicValue{Job: job, Latest: w.latest, Paused: w.a.d.Runner.Paused()}
	if v.Paused == nil {
		v.Paused = []runner.EnginePause{}
	}
	if v.Latest == nil {
		v.Latest = json.RawMessage("null")
	}
	b, err := json.Marshal(v)
	if err != nil || bytes.Equal(b, w.sent) {
		return nil, false
	}
	w.sent = b
	return b, true
}

// newestRow is the row id as the answers show it (nil: none or not readable now).
func (a *Area) newestRow(id int64) json.RawMessage {
	if id <= 0 {
		return nil
	}
	p, err := a.d.Rows.Rows(id-1, 1)
	if err != nil || len(p.Rows) == 0 || p.Rows[0].ID != id {
		return nil
	}
	return publicRow(&p.Rows[0])
}

// shownJob is the job the topic shows (nil: none).
func (a *Area) shownJob() *server.Job {
	if st := a.d.Runner.Status(); st.Running && st.JobID > 0 {
		if j, ok := a.Job(jobID(st.JobID)); ok {
			return &j
		}
	}
	a.mu.Lock()
	id, at := a.own[0], a.ownAt
	a.mu.Unlock()
	if id == 0 || a.d.Clock.Mono().Sub(at) > jobShown {
		return nil
	}
	if j, ok := a.Job(jobID(id)); ok {
		return &j
	}
	return nil
}
