package routerd

import "errors"

// PeerTable is the fixed uid table of the router profile (brief RT-1043b 3.5, B-R22): which
// component the process of a uid hosts. On the router it has two rows, the daemon's own user
// (nmbd) and root (priv: the root component of F-04d 4.10, here the owner's "nmbd --status" in
// the ssh session). Every other uid hosts nothing and may call no verb. It stands in for
// P-10's unit list (System.ComponentOf; brief 13, B-4) and is replaced, not extended, when
// that lands.
type PeerTable map[uint32]string

// Component codes of the two rows (F-04c 3.2; F-04d 4.10).
const (
	// Component is the component code of the daemon.
	Component = "nmbd"
	// RootComponent is the component code of uid 0.
	RootComponent = "priv"
)

// errNoComponent: the uid is no NMB component.
var errNoComponent = errors.New("not_found")

// ComponentOf is ipc.Resolver: the one component of the uid's row, or an error.
func (t PeerTable) ComponentOf(uid uint32) ([]string, error) {
	comp, ok := t[uid]
	if !ok || comp == "" {
		return nil, errNoComponent
	}
	return []string{comp}, nil
}
