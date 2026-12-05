//go:build !router

package fulld

import (
	"time"

	"nmb/internal/capture"
	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/web/api/capweb"
	"nmb/internal/web/server"
)

// captureArea registers the packet capture page's routes (package G7b). nmbd writes the request
// file into the capture's own folder and reads its status and .pcap; it never captures.
func captureArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := capweb.New(capweb.Deps{F: capture.Folder{Path: capture.Dir}, Links: capture.OwnLinks,
			Random: kernrand.Read, Now: clk.Wall, Audit: gp.Audit,
			After: func(d time.Duration, f func()) func() bool { return clk.AfterFunc(d, f) }})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
