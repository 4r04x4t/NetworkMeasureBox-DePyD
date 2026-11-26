//go:build !linux

package netx

import "errors"

// bindToDevice: SO_BINDTODEVICE is Linux's; elsewhere a pinned socket is refused.
func bindToDevice(int, string) error { return errors.New("netx: binding to a link needs Linux") }
