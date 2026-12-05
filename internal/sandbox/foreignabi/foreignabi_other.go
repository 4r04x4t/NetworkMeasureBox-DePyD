//go:build !amd64

package foreignabi

// Available means no foreign entry a user program of this architecture can reach.
const Available = false

// Int80 does nothing here; callers look at Available first.
func Int80(uintptr) uintptr { return 0 }
