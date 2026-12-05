//go:build !router

package fulld

import (
	"nmb/internal/maint"
	"nmb/internal/netdrivers"
	"nmb/internal/netx"
	"nmb/internal/routerd"
	"nmb/internal/web/api/drivers"
	"nmb/internal/web/server"
)

// driversArea registers /api/system/drivers (package GAPS-4 item 6): sysfs's interfaces and the
// maintenance helper's driver report.
func (p Places) driversArea() area {
	return func(srv *server.Server, _ routerd.GeneralParts) error {
		a, err := drivers.New(drivers.Deps{Ifaces: sysIfaces, Report: maintDrivers})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// sysIfaces are the hardware network interfaces of the machine.
func sysIfaces() []netdrivers.Iface { return netdrivers.Scan(netx.SystemSources().ClassNet) }

// maintDrivers is the helper's driver report; false when it cannot be read.
func maintDrivers() (maint.Drivers, bool) {
	st, err := maint.ReadStatus(maint.StatusFile())
	if err != nil {
		return maint.Drivers{}, false
	}
	return st.Drivers, true
}
