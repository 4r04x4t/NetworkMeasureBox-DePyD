package clock

import "time"

// BootStamp is the only boot-relative form (F-04d 4.9.5, the Boot row; 4.16): the first 8 hex
// digits of the boot id and CLOCK_BOOTTIME in milliseconds.
type BootStamp struct {
	Boot string
	Ms   int64
}

// Age is the time from then to now (F-04d 4.16): known only for the same boot id and now.Ms >=
// then.Ms; false across two boots, backwards, or for a stamp without a boot id.
func Age(then, now BootStamp) (time.Duration, bool) {
	if then.Boot == "" || then.Boot != now.Boot || now.Ms < then.Ms {
		return 0, false
	}
	return time.Duration(now.Ms-then.Ms) * time.Millisecond, true
}
