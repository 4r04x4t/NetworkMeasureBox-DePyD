package bot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/queue"
	"nmb/internal/bot/tg"
)

// B-R17, B-R20 and the lost outage-start message of brief 3.2 (KF candidate, Q5): while the
// line is down nothing is dialled and the start waits; when the line is back with the outage
// ended, one message with both times is sent.
func TestNoDialWhileLineDown(t *testing.T) {
	b := newBed(t)
	b.run(30 * time.Second)
	b.set("line", "down", "outage_current", openOutage(1))
	b.run(10 * time.Minute)
	if dials, _, _ := b.f.Counts(); dials != 0 || b.e.Waiting() != 1 || b.e.State() != StateWaitingLine {
		t.Fatalf("while the line is down: %d dials, %d waiting, state %s", dials, b.e.Waiting(), b.e.State())
	}
	b.set("line", "up", "outage_current", nil, "outage_last", endedOutage(1, 9*time.Minute+30*time.Second))
	b.run(time.Minute)
	want := "NMB: line was down 2026-11-30 12:01:00 to 2026-11-30 12:10:30 UTC, 9 min 30 s (no test target answered)."
	if got := b.texts(); len(got) != 1 || got[0] != want {
		t.Fatalf("messages %q, want %q", got, want)
	}
	if b.states() != "ok waiting_line ok" || b.e.Waiting() != 0 || b.e.Sent() != 1 {
		t.Errorf("states %q, %d waiting, %d sent", b.states(), b.e.Waiting(), b.e.Sent())
	}
}

// B-R17 (the same fault): a start that waited is sent when the line returns before the outage
// is ended in the record, and its end is then a message of its own.
func TestQueuedStartIsSentWhenLineReturns(t *testing.T) {
	b := newBed(t)
	b.run(30 * time.Second)
	b.set("line", "down", "outage_current", openOutage(1))
	b.run(2 * time.Minute)
	b.set("line", "losing") // answers come back; the engine has not ended the outage yet
	b.run(30 * time.Second)
	if got := b.texts(); len(got) != 1 || got[0] != "NMB: line down since 2026-11-30 12:01:00 UTC (no test target answered)." {
		t.Fatalf("the start: %q", got)
	}
	b.set("line", "up", "outage_current", nil, "outage_last", endedOutage(1, 2*time.Minute))
	b.run(30 * time.Second)
	if got := b.texts(); len(got) != 2 || !strings.HasPrefix(got[1], "NMB: line was down 2026-11-30 12:01:00 to 2026-11-30 12:03:00 UTC, 2 min 0 s") {
		t.Fatalf("the end: %q", got)
	}
}

// B-R20: nothing is sent, and nothing dialled, while the record does not call the clock
// synchronised; nor without a fresh record of nmbd's.
func TestWaitsForClock(t *testing.T) {
	b := newBed(t)
	b.set("clock_synced", nil)
	b.run(30 * time.Second)
	b.set("outage_last", endedOutage(1, time.Minute))
	b.run(10 * time.Minute)
	if dials, _, _ := b.f.Counts(); dials != 0 || b.e.Waiting() != 1 || b.e.State() != StateWaitingClock {
		t.Fatalf("with an unset clock: %d dials, %d waiting, state %s", dials, b.e.Waiting(), b.e.State())
	}
	b.noRec = true
	b.run(time.Minute)
	if dials, _, _ := b.f.Counts(); dials != 0 || b.e.State() != StateWaitingStatus {
		t.Fatalf("without a record: %d dials, state %s", dials, b.e.State())
	}
	b.noRec = false
	b.set("clock_synced", true)
	b.run(time.Minute)
	// the times of an outage seen with an unset clock are left out; the duration stays
	if got := b.texts(); len(got) != 1 || got[0] != "NMB: line was down for 1 min 0 s (no test target answered)." {
		t.Fatalf("after the clock was set: %q", got)
	}
	if b.states() != "waiting_clock waiting_status ok" {
		t.Errorf("states %q", b.states())
	}
}

// B-R18: no request while a speed test runs; the result is sent when it is over.
func TestNoRequestDuringSpeedTest(t *testing.T) {
	b := newBed(t)
	b.run(30 * time.Second)
	b.set("speed_state", "running", "outage_last", endedOutage(1, time.Minute))
	b.run(5 * time.Minute)
	if dials, _, _ := b.f.Counts(); dials != 0 || b.e.Waiting() != 1 {
		t.Fatalf("during the speed test: %d dials, %d waiting", dials, b.e.Waiting())
	}
	b.set("speed_state", "idle", "speed_last_status", "ok", "speed_last_ts", int64(1796040000000), "speed_last_down_bps", 48_300_000, "speed_last_up_bps", 9_120_000)
	b.run(time.Minute)
	got := b.texts()
	if len(got) != 2 || got[1] != "NMB: speed test: 48.3 Mbit/s down, 9.12 Mbit/s up." {
		t.Fatalf("after the speed test: %q", got)
	}
}

// B-R18: nmbd is asked at most once every 15 s, whether it answers or not.
func TestStatusPollSpacing(t *testing.T) {
	for _, noRec := range []bool{false, true} {
		b := newBed(t)
		b.noRec = noRec
		for range 3000 { // 5 ticks a second for 10 minutes
			b.e.Tick(context.Background())
			b.clk.Advance(200 * time.Millisecond)
		}
		if len(b.polls) != 40 {
			t.Fatalf("%d status calls in 10 minutes (no record: %v)", len(b.polls), noRec)
		}
		for i := 1; i < len(b.polls); i++ {
			if gap := b.polls[i] - b.polls[i-1]; gap != PollEvery {
				t.Fatalf("status calls %v apart", gap)
			}
		}
	}
}

// B-R18: one connection at most; it is kept for requests that follow each other, closed after
// 30 s without one, and the memory is then given back.
func TestOneConnection(t *testing.T) {
	b := newBed(t, bottest.ChatA, bottest.ChatB)
	b.run(15 * time.Second)
	b.set("outage_last", endedOutage(1, time.Minute))
	b.run(16 * time.Second)
	dials, open, maxOpen := b.f.Counts()
	if dials != 1 || open != 1 || maxOpen != 1 || len(b.texts()) != 2 || b.freed != 0 {
		t.Fatalf("after two sends: %d dials, %d open, %d at once, %d messages, freed %d", dials, open, maxOpen, len(b.texts()), b.freed)
	}
	b.run(IdleClose)
	if _, open, _ := b.f.Counts(); open != 0 || b.freed != 1 || b.client.Connected() {
		t.Fatalf("after 30 s without a request: %d open, freed %d", open, b.freed)
	}
	b.run(5 * time.Minute)
	if b.freed != 1 {
		t.Errorf("memory given back %d times with no connection", b.freed)
	}
	b.set("outage_last", endedOutage(2, time.Minute))
	b.run(time.Minute)
	if dials, _, maxOpen := b.f.Counts(); dials != 2 || maxOpen != 1 || len(b.texts()) != 4 {
		t.Errorf("the next message: %d dials, %d at once, %d messages", dials, maxOpen, len(b.texts()))
	}
}

// B-R15 (KF-0168): after a failed request the next waits 2 s, then times 1.5 up to 60 s; a
// success resets it; the message is not lost.
func TestBackoffGrows(t *testing.T) {
	b := newBed(t)
	b.reply(bottest.Reply{Status: 500, Body: bottest.ErrorBody(500, 0)})
	b.run(15 * time.Second)
	b.set("outage_last", endedOutage(1, time.Minute))
	b.run(8 * time.Minute)
	// the steps 2, 3, 4.5, 6.75, 10.1, 15.2, 22.8, 34.2, 51.3, 60, 60 s, each met by the next
	// tick of a second (and never under the 3 s between two requests for one chat)
	want := []time.Duration{3, 3, 5, 7, 11, 16, 23, 35, 52, 60, 60, 60}
	got := b.gaps()
	if len(got) < len(want) {
		t.Fatalf("%d requests in 8 minutes: %v", len(got)+1, got)
	}
	for i, w := range want {
		if got[i] != w*time.Second {
			t.Fatalf("gaps %v, want %v s", got[:len(want)], want)
		}
	}
	if b.e.State() != StateOffline || b.e.Waiting() != 1 {
		t.Errorf("state %s, %d waiting", b.e.State(), b.e.Waiting())
	}
	b.reply(bottest.Reply{})
	b.run(2 * time.Minute)
	if len(b.texts()) < 1 || b.e.Sent() != 1 || b.e.State() != StateOK {
		t.Fatalf("after the server is back: sent %d, state %s", b.e.Sent(), b.e.State())
	}
	// the back-off starts again at 2 s
	b.sentAt = nil
	b.reply(bottest.Reply{Status: 502, Body: "bad gateway"})
	b.set("outage_last", endedOutage(2, time.Minute))
	b.run(30 * time.Second)
	if got := b.gaps(); len(got) < 2 || got[0] != 3*time.Second || got[1] != 3*time.Second {
		t.Errorf("after a success the gaps are %v", got)
	}
}

// B-R15: Telegram's retry_after is waited for when it is longer than the back-off step, and
// the message that got the 429 is sent again, not lost.
func TestRetryAfterIsHonoured(t *testing.T) {
	b := newBed(t)
	n := 0
	b.handle(func(bottest.Request) bottest.Reply {
		if n++; n == 1 {
			return bottest.Reply{Status: 429, Body: bottest.ErrorBody(429, 90)}
		}
		if n == 2 {
			return bottest.Reply{Status: 429, Body: bottest.ErrorBody(429, 1)}
		}
		return bottest.Reply{}
	})
	b.run(15 * time.Second)
	b.set("outage_last", endedOutage(1, time.Minute))
	b.run(5 * time.Minute)
	got := b.gaps()
	// 90 s as asked; then the back-off's second step (3 s), which is longer than the 1 s asked
	if len(got) != 2 || got[0] != 90*time.Second || got[1] != 3*time.Second {
		t.Fatalf("gaps %v", got)
	}
	if b.e.Sent() != 1 || len(b.texts()) != 3 || b.texts()[0] != b.texts()[2] || b.e.Waiting() != 0 {
		t.Errorf("sent %d, requests %d", b.e.Sent(), len(b.texts()))
	}
	if b.states() != "ok rate_limited ok" {
		t.Errorf("states %q", b.states())
	}
}

// B-R15, attack test 11: ten minutes of failures of every kind, with the loop turning five
// times a second: never more than one request in 2 s, and the event still waits.
func TestNoBusyLoopOnErrors(t *testing.T) {
	failures := map[string]func(b *bed){
		"no connection":    func(b *bed) { b.dialSaid = tg.Offline },
		"untrusted":        func(b *bed) { b.dialSaid = tg.Untrusted },
		"a server error":   func(b *bed) { b.reply(bottest.Reply{Status: 500, Body: "{}"}) },
		"a bad answer":     func(b *bed) { b.reply(bottest.Reply{Raw: "garbage\r\n\r\n", Close: true}) },
		"a cut connection": func(b *bed) { b.reply(bottest.Reply{Raw: "HTTP/1.1 200 OK\r\n", Close: true}) },
		"429 without wait": func(b *bed) { b.reply(bottest.Reply{Status: 429, Body: bottest.ErrorBody(429, 0)}) },
	}
	for name, plant := range failures {
		b := newBed(t)
		plant(b)
		b.set("outage_last", endedOutage(1, time.Minute))
		b.e.Tick(context.Background())
		b.set("outage_last", endedOutage(2, time.Minute))
		for range 3000 {
			b.e.Tick(context.Background())
			b.clk.Advance(200 * time.Millisecond)
		}
		_, _, maxOpen := b.f.Counts()
		dials := b.dials
		if dials < 10 || dials > 300 || maxOpen > 1 || b.e.Waiting() != 1 || b.e.Sent() != 0 {
			t.Errorf("%s: %d dials in 10 minutes, %d open at once, %d waiting", name, dials, maxOpen, b.e.Waiting())
		}
		if dials > 20 {
			t.Errorf("%s: %d dials: the back-off does not reach a minute", name, dials)
		}
	}
}

// B-R16: at least 3 s between two messages of one chat; two chats are served one after the
// other, one request a tick.
func TestRateLimitPerChat(t *testing.T) {
	b := newBed(t)
	b.run(15 * time.Second)
	b.set("outage_current", openOutage(1), "outage_last", endedOutage(0, time.Minute), "speed_last_status", "ok", "speed_last_ts", 1, "speed_last_down_bps", 1_000_000)
	b.run(time.Minute)
	if got := b.gaps(); len(got) != 2 || got[0] != ChatGap || got[1] != ChatGap {
		t.Fatalf("one chat: gaps %v", got)
	}
	b = newBed(t, bottest.ChatA, bottest.ChatB)
	b.run(15 * time.Second)
	b.set("outage_current", openOutage(1), "outage_last", endedOutage(0, time.Minute))
	b.run(time.Minute)
	var chats []int64
	for _, r := range b.f.Sends() {
		chats = append(chats, r.ChatID)
	}
	if fmt.Sprint(chats) != "[4242 4243 4242 4243]" || fmt.Sprint(b.gaps()) != "[1s 2s 1s]" {
		t.Errorf("two chats: %v with gaps %v", chats, b.gaps())
	}
}

// B-R16, attack test 11: 100 outages in an hour give at most 20 messages; what waits for the
// bucket is told as one message with a count, and every outage is in a message, waits, or was
// counted as dropped.
func TestBucketBoundsAFlappingLine(t *testing.T) {
	b := newBed(t)
	b.run(15 * time.Second)
	for i := 1; i <= 100; i++ {
		b.set("outage_last", endedOutage(i, 10*time.Second))
		b.run(36 * time.Second)
	}
	texts := b.texts()
	if len(texts) > 20 || len(texts) < BucketSize {
		t.Fatalf("%d messages for 100 outages in an hour", len(texts))
	}
	merged, told := 0, 0
	for _, text := range texts {
		var n int
		if _, err := fmt.Sscanf(strings.TrimPrefix(text, "NMB: "), "%d outages", &n); err == nil {
			merged++
			told += n
		} else {
			told++
		}
	}
	dropped := int(b.e.Dropped(DropQueueFull) + b.e.Dropped(DropTooOld))
	if merged == 0 {
		t.Errorf("no message with a count among %q", texts)
	}
	t.Logf("%d messages (%d with a count) tell %d outages; %d dropped; %d events wait", len(texts), merged, told, dropped, b.e.Waiting())
	if told+dropped > 100 || told < 80 || dropped != 0 || b.e.Waiting() > 2 {
		t.Errorf("told %d, dropped %d, %d waiting", told, dropped, b.e.Waiting())
	}
	// the hours after: 10 messages an hour
	before := len(b.texts())
	for i := 101; i <= 300; i++ {
		b.set("outage_last", endedOutage(i, 10*time.Second))
		b.run(36 * time.Second)
	}
	if got := len(b.texts()) - before; got > 20 || got < 15 {
		t.Errorf("%d messages in the next two hours", got)
	}
}

// B-R17: an event waits through 24 hours without a network and is sent then; one that waited
// longer is dropped and counted.
func TestQueueSurvivesNoNetworkFor24h(t *testing.T) {
	b := newBed(t)
	b.run(15 * time.Second)
	b.dialSaid = tg.Offline
	b.set("outage_last", endedOutage(1, time.Minute))
	step := func(d time.Duration) {
		for end := b.since() + d; b.since() < end; b.clk.Advance(5 * time.Second) {
			b.e.Tick(context.Background())
		}
	}
	step(23*time.Hour + 59*time.Minute)
	if b.e.Waiting() != 1 || len(b.lines(EventDropped)) != 0 {
		t.Fatalf("after 23 h 59 min: %d waiting, dropped %v", b.e.Waiting(), b.lines(EventDropped))
	}
	b.dialSaid = ""
	step(2 * time.Minute)
	if len(b.texts()) != 1 || b.e.Sent() != 1 {
		t.Fatalf("not sent after the network came back: %q", b.texts())
	}
	b.dialSaid = tg.Offline
	b.set("outage_last", endedOutage(2, time.Minute))
	step(24*time.Hour + time.Minute)
	lines := b.lines(EventDropped)
	if b.e.Waiting() != 0 || len(lines) != 1 || !strings.Contains(lines[0], `"reason":"too_old","count":1`) {
		t.Fatalf("after more than 24 h: %d waiting, dropped %v", b.e.Waiting(), lines)
	}
	b.dialSaid = ""
	step(2 * time.Minute)
	if len(b.texts()) != 1 {
		t.Errorf("an event older than 24 h was sent: %q", b.texts())
	}
}

// Brief 5.3: after a 401 the bot asks once an hour only, and says unauthorized.
func TestUnauthorizedAsksOnceAnHour(t *testing.T) {
	b := newBed(t)
	b.reply(bottest.Reply{Status: 401, Body: bottest.ErrorBody(401, 0)})
	b.run(15 * time.Second)
	b.set("outage_last", endedOutage(1, time.Minute))
	b.run(3*time.Hour + 30*time.Minute)
	if n := len(b.f.Requests()); n != 4 {
		t.Fatalf("%d requests in three and a half hours", n)
	}
	for _, gap := range b.gaps() {
		if gap != UnauthorizedWait {
			t.Errorf("gap %v", gap)
		}
	}
	if b.states() != "ok unauthorized" || b.e.Waiting() != 1 {
		t.Errorf("states %q, %d waiting", b.states(), b.e.Waiting())
	}
}

// Brief 5.5: a chat that refuses the bot (403) loses its copy, counted; the other chat gets
// its own. No chat id is in a log line.
func TestChatRefusedDropsThatCopy(t *testing.T) {
	b := newBed(t, bottest.ChatA, bottest.ChatB)
	b.handle(func(r bottest.Request) bottest.Reply {
		if r.ChatID == bottest.ChatA {
			return bottest.Reply{Status: 403, Body: bottest.ErrorBody(403, 0)}
		}
		return bottest.Reply{}
	})
	b.run(15 * time.Second)
	b.set("outage_last", endedOutage(1, time.Minute))
	b.run(time.Minute)
	if len(b.f.Requests()) != 2 || b.e.Sent() != 1 || b.e.Waiting() != 0 {
		t.Fatalf("%d requests, %d sent, %d waiting", len(b.f.Requests()), b.e.Sent(), b.e.Waiting())
	}
	lines := b.lines(EventDropped)
	if len(lines) != 1 || !strings.Contains(lines[0], `"reason":"chat_refused","count":1`) {
		t.Errorf("dropped lines %v", lines)
	}
	if log := b.out.String(); strings.Contains(log, "4242") || strings.Contains(log, "4243") {
		t.Errorf("a chat id is logged: %s", log)
	}
}

// Brief 5.3: an untrusted certificate is said as tls_untrusted, and the bot stays silent.
func TestUntrustedIsSaid(t *testing.T) {
	b := newBed(t)
	b.dialSaid = tg.Untrusted
	b.run(15 * time.Second)
	b.set("outage_last", endedOutage(1, time.Minute))
	b.run(time.Minute)
	if b.states() != "ok tls_untrusted" || len(b.f.Requests()) != 0 || b.e.Waiting() != 1 {
		t.Errorf("states %q, %d requests", b.states(), len(b.f.Requests()))
	}
	lines := b.lines(EventState)
	if !strings.Contains(lines[len(lines)-1], `"level":"warn"`) {
		t.Errorf("the line is no warning: %s", lines[len(lines)-1])
	}
}

// B-R17: when the queue is full the oldest event goes, and the line says how many.
func TestFullQueueIsCounted(t *testing.T) {
	b := newBed(t)
	b.run(15 * time.Second)
	b.set("line", "down")
	for i := 1; i <= queue.Cap+3; i++ {
		b.set("outage_current", openOutage(i))
		b.run(PollEvery)
	}
	if b.e.Waiting() != queue.Cap || len(b.f.Requests()) != 0 {
		t.Fatalf("%d waiting, %d requests", b.e.Waiting(), len(b.f.Requests()))
	}
	if lines := b.lines(EventDropped); len(lines) != 3 || !strings.Contains(lines[0], `"reason":"queue_full","count":1`) ||
		!strings.Contains(lines[2], `"reason":"queue_full","count":3`) || b.e.Dropped(DropQueueFull) != 3 {
		t.Errorf("dropped lines %v", lines)
	}
}
