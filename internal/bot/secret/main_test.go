package secret

import (
	"os"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// me is the test's own user and group: it owns the folder and the file.
func me() Owner {
	return Owner{UID: uint32(os.Getuid()), GID: uint32(os.Getgid())} // #nosec G115 -- ids fit uint32
}
