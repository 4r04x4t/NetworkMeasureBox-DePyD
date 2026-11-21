package routerd

import (
	"sync"

	"nmb/internal/ipc"
)

// The notices of the status socket's server (brief RT-1043b 3.6: "ipc_* notices of
// internal/ipc, codes and uid only"). The server calls its Notice function from the goroutines
// of its connections; the logger belongs to the daemon's loop alone. So a notice is only
// counted here, by kind, and the loop writes one line per kind at its next tick. A client that
// floods the socket with refused frames therefore never wakes the loop and never makes more
// than one line per kind and tick, whatever it sends: the cost of a notice is one short lock.

// noticeKinds are the events of ipc.Notice; a name that is not here is counted as the last.
var noticeKinds = [...]string{"ipc_busy", "ipc_refused", "ipc_frame_refused", "ipc_idle_closed",
	"ipc_stream_dropped", "ipc_answer_timeout", "ipc_peer_unknown", "ipc_accept_failed", "ipc_other"}

// noticeCount is what is kept of one kind since the last tick: how many, and the uid, verb
// and code of the last one (the verb is a name of the daemon's own table, never the peer's text).
type noticeCount struct {
	count int64
	uid   uint32
	verb  string
	code  string
}

// noticeLog counts notices by kind.
type noticeLog struct {
	mu    sync.Mutex
	kinds [len(noticeKinds)]noticeCount
}

// add counts one notice. It never blocks and never fails.
func (l *noticeLog) add(n ipc.Notice) {
	i := len(noticeKinds) - 1
	for k, name := range noticeKinds {
		if name == n.Event {
			i = k
			break
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	c := &l.kinds[i]
	c.count++
	c.uid, c.verb, c.code = n.UID, n.Verb, string(n.Code)
}

// drain returns the counts since the last call and clears them.
func (l *noticeLog) drain() [len(noticeKinds)]noticeCount {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.kinds
	l.kinds = [len(noticeKinds)]noticeCount{}
	return out
}

// records are the lines of a drain: one per kind that was seen.
func noticeRecords(counts [len(noticeKinds)]noticeCount) []record {
	var out []record
	for i, c := range counts {
		if c.count == 0 {
			continue
		}
		values := []kv{{"count", c.count}, {"uid", int64(c.uid)}}
		if c.verb != "" {
			values = append(values, kv{"verb", c.verb})
		}
		if c.code != "" {
			values = append(values, kv{"code", c.code})
		}
		out = append(out, record{level: levelWarn, event: noticeKinds[i], msg: "status socket notice", values: values})
	}
	return out
}
