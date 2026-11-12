// Package unitonly is analysis test data: a unit-only test package outside internal/ and cmd/
// needs no TestMain (brief F-06 5.8 names those two folders for the testmain rule).
package unitonly

import "testing"

func TestParse(t *testing.T) {}
