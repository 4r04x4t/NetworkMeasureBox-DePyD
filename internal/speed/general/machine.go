//go:build !router

package general

import (
	"context"
	"crypto/rand"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/librespeed"
)

// confFolder and confOwner: nmb.conf as the general build installs it (F-04a 3.1), root's.
const (
	confFolder = "/etc/nmb"
	confOwner  = 0
)

// Main is the general build's --speedtest: one run a person asks for, in the foreground, on the
// machine's network and clock; Ctrl-C or SIGTERM cancels it (the engine stops its transfers).
func Main(stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Once(ctx, Deps{
		Clock: clock.New(nil, nil),
		Dial:  (&net.Dialer{}).DialContext,
		Settings: func() speedconf.Settings {
			return speedconf.Read(speedconf.Source{Folder: confFolder, Owner: confOwner})
		},
		Engines: machineEngines,
		Out:     stdout,
		Stderr:  stderr,
	})
}

// machineEngines is the general build's engine set: LibreSpeed (package M-17).
func machineEngines(st speedconf.Settings) (map[string]speed.Engine, error) {
	deps := librespeed.Deps{Random: func(p []byte) error { _, err := rand.Read(p); return err }, Version: version()}
	e, err := librespeed.New(deps, librespeed.FromSettings(st.Speedtest.LibreSpeed))
	if err != nil {
		return nil, err
	}
	return map[string]speed.Engine{librespeed.Code: e}, nil
}

// version is the build's module version for the User-Agent; "native" when none is recorded.
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "native"
}
