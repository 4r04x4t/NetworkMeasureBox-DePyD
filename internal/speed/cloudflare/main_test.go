//go:build !router

package cloudflare

import (
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }
