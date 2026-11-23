package speed

import (
	"regexp"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// The reason codes are codes (brief M-09 3.6, B3): lower-case words joined by '_', each once.
func TestReasonsAreCodes(t *testing.T) {
	code := regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)
	seen := map[Reason]bool{}
	for _, r := range Reasons() {
		if !code.MatchString(string(r)) || seen[r] {
			t.Errorf("reason %q is not a code or is listed twice", r)
		}
		seen[r] = true
	}
}
