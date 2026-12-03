//go:build !router

package fulld

import (
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/ookla"
	"nmb/internal/speed/runner"
)

// ooklaEngine is M-10's engine in the general set. The settings hold no native acceptance
// record yet (brief M-10 4.1, B-05: three confirmations bound to the program version and hash;
// a Python ookla_terms_accepted = true is never one), and nothing installs the program (B-03),
// so Make refuses with ErrTermsRequired: the runner writes its engine_config row and nothing
// of Ookla's is downloaded, started or asked.
func ooklaEngine() runner.EngineMaker {
	return runner.EngineMaker{
		Code:    ookla.Code,
		Version: ookla.EngineVersion,
		Make: func(speedconf.Settings) (speed.Engine, error) {
			e, err := ookla.New(ookla.Deps{})
			if err != nil {
				return nil, err // no typed nil in the interface
			}
			return e, nil
		},
		Bounds: func(speedconf.Settings) (time.Duration, uint64) { return ookla.RunBound(), ookla.Overshoot() },
	}
}
