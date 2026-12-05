//go:build !router

package dyndns

import (
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }
