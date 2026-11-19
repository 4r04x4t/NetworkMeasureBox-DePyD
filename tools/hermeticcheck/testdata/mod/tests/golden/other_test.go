package golden

import (
	"os"
	"testing"
)

// Not an allowed file: the same call is refused here.
func TestOtherFile(t *testing.T) {
	_ = os.Getenv("NMB_P0_DIR") // planted: getenv in a tests/ file that is not allowed // want:getenv
}
