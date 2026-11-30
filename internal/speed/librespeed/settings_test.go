package librespeed

import (
	"reflect"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
)

// M17-R28: the defaults of the key rows are the engine's own defaults, and each key reaches
// its Config field.
func TestFromSettings(t *testing.T) {
	def := speedconf.Read(speedconf.Source{Folder: t.TempDir() + "/none"}).Speedtest.LibreSpeed
	if got := FromSettings(def); !reflect.DeepEqual(got, DefaultConfig()) {
		t.Errorf("defaults %+v, want %+v", got, DefaultConfig())
	}
	l := speedconf.LibreSpeed{Server: "7", Servers: []string{"https://speed.example/"}, Streams: 2, Duration: 6,
		ListURL: "", GetIP: true}
	want := Config{Server: "7", Servers: []string{"https://speed.example/"}, Streams: 2, Window: 6 * time.Second, GetIP: true}
	if got := FromSettings(l); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
