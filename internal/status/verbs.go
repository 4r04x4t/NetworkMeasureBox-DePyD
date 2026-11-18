package status

import (
	"context"
	"encoding/json"
	"errors"

	"nmb/internal/ipc"
)

// Verb names (F-04c 3.10.2).
const (
	VerbGet   = "status.get"
	VerbWatch = "status.watch"
)

// watchBuffer is how many records a status.watch stream keeps for its client.
const watchBuffer = 8

// GetVerb serves status.get with the table's row: the current record as it is.
func (p *Publisher) GetVerb(spec ipc.Spec) ipc.Verb {
	spec.Name, spec.Stream = VerbGet, false
	return ipc.Verb{Spec: spec, Handle: func(context.Context, *ipc.Request) (any, error) {
		b, err := p.answer()
		if err != nil {
			return nil, err
		}
		return json.RawMessage(b), nil
	}}
}

// answer is the current record, or the error body a reader turns into unknown.
func (p *Publisher) answer() ([]byte, error) {
	b, err := p.Record()
	switch {
	case errors.Is(err, ErrBootUnknown):
		return nil, ipc.NewError(ipc.CodeUnavailable, "the boot stamp is not known").WithReason(string(ReasonBootUnknown))
	case err != nil:
		return nil, ipc.NewError(ipc.CodeInternal, "the status record cannot be encoded")
	}
	return b, nil
}

// WatchVerb serves status.watch with the table's row: the current record, then each new one.
func (p *Publisher) WatchVerb(spec ipc.Spec) ipc.Verb {
	spec.Name, spec.Stream = VerbWatch, true
	return ipc.Verb{Spec: spec, HandleStream: p.watch}
}

func (p *Publisher) watch(ctx context.Context, _ *ipc.Request, s *ipc.Stream) error {
	sub := p.Subscribe(watchBuffer)
	defer sub.Close()
	b, err := p.answer()
	if err != nil {
		return err
	}
	if err := s.Open(json.RawMessage(b)); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case rec, ok := <-sub.C():
			if !ok {
				return errors.New("status: the subscription ended")
			}
			if err := s.Send(json.RawMessage(rec)); err != nil {
				return err
			}
		}
	}
}
