package librespeed

import (
	"time"

	"nmb/internal/config/speedconf"
)

// FromSettings is the engine's Config from the librespeed_* keys of [speedtest] as speedconf
// read them (brief M-17 section 6, M17-R28). The reader has checked each value against its row,
// so a value here is inside the engine's bounds; New checks again.
func FromSettings(l speedconf.LibreSpeed) Config {
	return Config{
		Server:    l.Server,
		Servers:   append([]string(nil), l.Servers...),
		Streams:   int(l.Streams),
		Window:    time.Duration(l.Duration) * time.Second,
		AllowHTTP: l.AllowHTTP,
		ListURL:   l.ListURL,
		GetIP:     l.GetIP,
	}
}
