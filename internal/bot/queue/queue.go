// Package queue is the bot's bounded queue of events that wait to be sent (package RT-BOT-1,
// brief 5.5, B-R17): 16 events in memory, never on the stick. While the line is down nothing
// can be sent, so an outage's start waits here and is sent when the line is back; when its end
// arrives first, the two become one message.
package queue

import (
	"slices"
	"time"

	"nmb/internal/bot/watch"
	"nmb/internal/clock"
)

const (
	// Cap is how many events wait at most.
	Cap = 16
	// MaxAge is how long an event may wait; an older one is dropped at the head.
	MaxAge = 24 * time.Hour
	// mergeAbove: more than this many waiting outage ends become one message.
	mergeAbove = 3
)

// Item is one waiting event.
type Item struct {
	Event watch.Event
	// At is when the event was put in (the daemon's monotonic clock).
	At clock.Mono
	// Pending are the chats that still have to get it, in order.
	Pending []int64
	// touched: at least one chat got it already, so it is not replaced or merged any more.
	touched bool
}

// Queue is the queue. It is used from one goroutine.
type Queue struct {
	items []Item
	chats []int64
}

// New makes a queue whose events go to chats.
func New(chats []int64) *Queue { return &Queue{chats: slices.Clone(chats)} }

// Len is the number of waiting events.
func (q *Queue) Len() int { return len(q.items) }

// Push puts ev in at now. It returns how many events were dropped because the queue was full
// (the oldest goes first).
//
//   - An outage end whose start is still waiting, untouched, takes the start's place: one
//     message with both times.
//   - A speed result takes the place of an older waiting, untouched speed result.
func (q *Queue) Push(ev watch.Event, now clock.Mono) (dropped int) {
	item := Item{Event: ev, At: now, Pending: slices.Clone(q.chats)}
	for i := range q.items {
		old := &q.items[i]
		if old.touched {
			continue
		}
		startOfIt := ev.Kind == watch.OutageEnd && old.Event.Kind == watch.OutageStart && old.Event.Key == ev.Key
		olderResult := ev.Kind == watch.Speed && old.Event.Kind == watch.Speed
		if startOfIt || olderResult {
			*old = item
			return 0
		}
	}
	for len(q.items) >= Cap {
		q.items = q.items[1:]
		dropped++
	}
	q.items = append(q.items, item)
	return dropped
}

// Expire drops the events at the head that waited longer than MaxAge and returns how many.
func (q *Queue) Expire(now clock.Mono) (dropped int) {
	for len(q.items) > 0 && now.Sub(q.items[0].At) > MaxAge {
		q.items = q.items[1:]
		dropped++
	}
	return dropped
}

// Head is the event to send next and the chat that gets it next; ok is false when nothing waits.
func (q *Queue) Head() (ev watch.Event, chat int64, ok bool) {
	for len(q.items) > 0 && len(q.items[0].Pending) == 0 {
		q.items = q.items[1:]
	}
	if len(q.items) == 0 {
		return watch.Event{}, 0, false
	}
	return q.items[0].Event, q.items[0].Pending[0], true
}

// Done says that the head's next chat got the event, or will not get it (a chat that refuses
// the bot): that copy leaves the queue.
func (q *Queue) Done() {
	if len(q.items) == 0 || len(q.items[0].Pending) == 0 {
		return
	}
	q.items[0].Pending = q.items[0].Pending[1:]
	q.items[0].touched = true
	if len(q.items[0].Pending) == 0 {
		q.items = q.items[1:]
	}
}

// Merge makes one event of the waiting, untouched outage ends when there are more than three
// (brief 5.5: they wait for the rate limit's bucket): how many, from the first start to the
// last, and the time down in all. It takes the place of the first of them. An event made by an
// earlier Merge that still waits takes every later end in, so a line that goes on flapping
// fills one message and not the queue. It returns whether it merged.
func (q *Queue) Merge() bool {
	var parts []int
	ends, many := 0, false
	for i, it := range q.items {
		switch {
		case it.touched:
		case it.Event.Kind == watch.OutageEnd:
			parts, ends = append(parts, i), ends+1
		case it.Event.Kind == watch.OutageMany:
			parts, many = append(parts, i), true
		}
	}
	if ends == 0 || (ends <= mergeAbove && !many) {
		return false
	}
	first := q.items[parts[0]]
	sum := watch.Event{Kind: watch.OutageMany, Key: first.Event.Key, Start: first.Event.Start, Last: first.Event.Start, TimesKnown: true}
	for _, i := range parts {
		sum = added(sum, q.items[i].Event)
	}
	kept := q.items[:0]
	for i, it := range q.items {
		switch {
		case i == parts[0]:
			kept = append(kept, Item{Event: sum, At: first.At, Pending: slices.Clone(q.chats)})
		case !slices.Contains(parts, i):
			kept = append(kept, it)
		}
	}
	q.items = kept
	return true
}

// added is sum with the outage end, or the earlier sum, e taken in.
func added(sum, e watch.Event) watch.Event {
	n, last := 1, e.Start
	if e.Kind == watch.OutageMany {
		n, last = e.Count, e.Last
	}
	sum.Count += n
	sum.Duration += e.Duration
	sum.TimesKnown = sum.TimesKnown && e.TimesKnown
	if e.Start.Before(sum.Start) {
		sum.Start = e.Start
	}
	if last.After(sum.Last) {
		sum.Last = last
	}
	return sum
}
