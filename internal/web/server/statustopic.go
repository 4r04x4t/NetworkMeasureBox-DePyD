//go:build !router

package server

import (
	"context"
	"encoding/json"

	"nmb/internal/status"
)

// StatusTopic is the "status" topic (brief D7; KF-0243): the publisher's current record when a
// stream subscribes, then each record the publisher confirms. It reads the records the
// component already published and computes nothing per stream or per request; it subscribes
// only while a stream wants the topic.
func StatusTopic(p *status.Publisher) Topic {
	return Topic{Name: "status", Watch: func(ctx context.Context, emit func(json.RawMessage)) {
		sub := p.Subscribe(statusBuffer)
		defer sub.Close()
		if rec, err := p.Record(); err == nil {
			emit(rec)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case rec, ok := <-sub.C():
				if !ok {
					return
				}
				emit(rec)
			}
		}
	}}
}

// statusBuffer: a stream needs only the newest record; the hub keeps the newest waiting one.
const statusBuffer = 4
