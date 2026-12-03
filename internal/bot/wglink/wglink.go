//go:build !router

// Package wglink is the general bot's link to nmb-wg's control socket (brief N-13 4.10):
// nmb-wg admits nmb-bot's uid for status, peer.add and peer.delete only. The profile of a
// new device is passed on as its QR image and never kept.
package wglink

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"nmb/internal/bot/chat"
	"nmb/internal/wg/ctlproto"
)

// callFor bounds one call (a change may take a few seconds).
const callFor = 10 * time.Second

// Link calls the socket at Path (ctlproto.SocketPath in the product).
type Link struct {
	Path string
	Now  func() time.Time
}

var errAnswer = errors.New("wglink: bad answer")

func (l Link) call(ctx context.Context, r ctlproto.Request) (ctlproto.Reply, error) {
	return ctlproto.Call(ctx, l.Path, r, l.Now().Add(callFor))
}

// Status is the server's state in short.
func (l Link) Status(ctx context.Context) (chat.VPNStatus, error) {
	rep, err := l.call(ctx, ctlproto.Request{Verb: "status"})
	if err != nil || !rep.OK {
		return chat.VPNStatus{}, errors.Join(err, errAnswer)
	}
	var s struct {
		Supported  bool   `json:"supported"`
		State      string `json:"state"`
		Port       int    `json:"port"`
		Total      int    `json:"peers_total"`
		Online     *int   `json:"peers_online"`
		Forwarding struct {
			On bool `json:"forwarding"`
		} `json:"forwarding"`
	}
	if json.Unmarshal(rep.Status, &s) != nil {
		return chat.VPNStatus{}, errAnswer
	}
	out := chat.VPNStatus{Supported: s.Supported, State: s.State, Port: s.Port, Total: s.Total, Forwarding: s.Forwarding.On}
	if s.Online != nil {
		out.Online = *s.Online
	}
	return out, nil
}

// Add makes the device; only the QR image is returned, the profile text is dropped.
func (l Link) Add(ctx context.Context, name string) ([]byte, bool, string, error) {
	rep, err := l.call(ctx, ctlproto.Request{Verb: "peer.add", Name: name})
	if err != nil {
		return nil, false, "", err
	}
	defer clear(rep.Issued)
	if !rep.OK {
		return nil, false, rep.Code, nil
	}
	var is struct {
		QR      []byte `json:"qr_png"`
		Applied bool   `json:"applied"`
	}
	if json.Unmarshal(rep.Issued, &is) != nil || len(is.QR) == 0 {
		return nil, false, "", errAnswer
	}
	return is.QR, is.Applied, "", nil
}

// Delete revokes the device.
func (l Link) Delete(ctx context.Context, name string) (string, error) {
	rep, err := l.call(ctx, ctlproto.Request{Verb: "peer.delete", Name: name})
	if err != nil {
		return "", err
	}
	if !rep.OK {
		return rep.Code, nil
	}
	return "", nil
}

var _ chat.VPN = Link{}
