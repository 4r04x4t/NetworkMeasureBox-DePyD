//go:build !router

package ooklasvc

import (
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }
