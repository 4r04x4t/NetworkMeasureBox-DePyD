package golden

import (
	"os"
	"testing"
	"time"
)

// An allowed file (AllowedFiles): os.Getenv passes, a call it does not name does not.
func TestAllowedFile(t *testing.T) {
	_ = os.Getenv("NMB_P0_DIR")
	_ = time.Now() // planted: realclock outside the allowance // want:realclock
}
