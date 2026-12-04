package nmbdctl

import (
	"context"

	"nmb/internal/botstat"
	"nmb/internal/ipc"
)

// The status summaries (package BOTP, slice 2; internal/botstat): one call each, the answer
// held to its form before the bot shows it.

// checker is an answer of botstat that can check itself.
type checker interface{ Check() bool }

// stat calls the read-only verb and decodes its answer into out (a pointer to a botstat value).
func (l Link) stat(ctx context.Context, verb string, out checker) error {
	cl, err := l.dial(ctx, []ipc.Spec{{Name: verb, AnswerTimeout: runTimeout}})
	if err != nil {
		return err
	}
	defer func() { _ = cl.Close() }()
	if err := cl.Call(ctx, verb, nil, out); err != nil {
		return callError(err)
	}
	if !out.Check() {
		return ErrBadAnswer
	}
	return nil
}

// Wifi asks for wifi.status.
func (l Link) Wifi(ctx context.Context) (botstat.Wifi, error) {
	var v botstat.Wifi
	return v, l.stat(ctx, botstat.VerbWifi, &v)
}

// VPNStatus asks for vpn.status.
func (l Link) VPNStatus(ctx context.Context) (botstat.VPN, error) {
	var v botstat.VPN
	return v, l.stat(ctx, botstat.VerbVPN, &v)
}

// Adblock asks for adblock.status.
func (l Link) Adblock(ctx context.Context) (botstat.Adblock, error) {
	var v botstat.Adblock
	return v, l.stat(ctx, botstat.VerbAdblock, &v)
}

// Dyndns asks for dyndns.status.
func (l Link) Dyndns(ctx context.Context) (botstat.Dyndns, error) {
	var v botstat.Dyndns
	return v, l.stat(ctx, botstat.VerbDyndns, &v)
}

// Drivers asks for drivers.status.
func (l Link) Drivers(ctx context.Context) (botstat.Drivers, error) {
	var v botstat.Drivers
	return v, l.stat(ctx, botstat.VerbDrivers, &v)
}
