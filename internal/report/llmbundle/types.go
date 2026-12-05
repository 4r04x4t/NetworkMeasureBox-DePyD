//go:build !router

package llmbundle

import (
	"context"
	"net/netip"
	"nmb/internal/netd/geoip"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speedstore"
)

// Target is one ping target as stored.
type Target struct {
	ID          int64
	Addr, Label string
	Role        string // "Local Gateway", "ISP First Hop", or a public role
}

// Minute is one stored ping minute of one target (times in µs; nil not measured).
type Minute struct {
	Target                 int64
	TS                     int64 // wall ms
	Sent, Lost             int64
	RTTMin, RTTAvg, RTTMax *int64
}

// Span is a time span in wall ms; End 0 is still open.
type Span struct{ Start, End int64 }

// Event is one stored event.
type Event struct {
	TS                     int64
	Severity, Source, Kind string
	Detail                 string
}

// SetupRow is one row of the network state history (codes, never text).
type SetupRow struct {
	TS                                   int64
	Mode, Iface, Uplink, ISPPath, Source string
}

// History is what the bundle reads from the history database for its window.
type History struct {
	Targets []Target
	Minutes []Minute
	// Lost are the send times (wall ms) of the lost samples of each target, oldest first, read
	// only inside the minutes that lost something (bounded by the reader).
	Lost       map[int64][]int64
	Outages    []Span
	OwnActions []Span
	Events     []Event // newest first
	Setups     []SetupRow
	Speeds     []speedstore.Row // oldest first
	Wifi       []WifiSample     // the Wi-Fi sampler's rows
	ActiveMode string           // kv active_mode; "" not recorded
	Visibility string           // kv traffic_visibility; "" not recorded
}

// Link is one network link as the kernel lists it.
type Link struct {
	Name  string
	Index int
	MTU   int
	Up    bool
	Addrs []netip.Prefix
}

// Device is one LAN device (landev); the MAC goes through the scrubber's pseudonym.
type Device struct{ IP, MAC, Vendor, Name, Link string }

// Settings are the settings files' texts (root's file and the page's override over it).
type Settings struct {
	Root, Override string
	// Class is the schema class of "section.key": "plain", "personal", "secret"; false unknown.
	Class func(name string) (string, bool)
}

// Files reads the kernel's and the system's text files, each bounded.
type Files interface {
	// Read reads at most max bytes of one file.
	Read(path string, max int) ([]byte, error)
	// Glob lists the files of a pattern (thermal zones, warning logs).
	Glob(pattern string) ([]string, error)
	// Disk is the total and free bytes of the root file system.
	Disk() (total, free uint64, err error)
}

// Deps are the bundle's outside parts; a nil func makes its section "not available".
type Deps struct {
	Clock    clock.Clock
	Files    Files
	History  func(ctx context.Context, from, to int64) (History, error)
	Settings func(ctx context.Context) (Settings, error)
	Links    func() ([]Link, error)
	Services func(ctx context.Context) map[string]string
	Version  string
	Arch     string // the build's GOARCH (runtime.GOARCH)
	// Warnings are the newest warning and error log lines of the services.
	Warnings func(ctx context.Context) []string
	Devices  func(ctx context.Context) ([]Device, error)
	// Trace is the owner's latest traceroute; false: none.
	Trace  func(ctx context.Context) (TraceRun, bool)
	Probes Probes
	// Geo is the public address's country and network (nil: not asked); Reg is the kernel's
	// Wi-Fi regulatory domain (nil or an error: no iw).
	Geo func(ctx context.Context) (geoip.Info, error)
	Reg func(ctx context.Context) (geoip.Reg, error)
}

// Probes are the active measurements; each runs only for a fresh bundle.
type Probes struct {
	MTR  func(ctx context.Context, dst netip.Addr) (MTRResult, error)
	PMTU func(ctx context.Context, dst netip.Addr) (PMTUResult, error)
	STUN func(ctx context.Context) (STUNResult, error)
	DNS  func(ctx context.Context, server netip.Addr) (DNSAnswer, error)
	// Intercept asks an address where no DNS server exists; true: something answered.
	Intercept func(ctx context.Context) (bool, error)
	// Busy reports whether a speed test runs now (an MTR during one is a loaded MTR).
	Busy func() bool
}

// Options are one request's choices.
type Options struct {
	Fresh bool // run the active probes
}

// Bounds of the bundle.
const (
	Window        = 24 * time.Hour
	MaxBytes      = 512 << 10
	sectionLimit  = 5 * time.Second
	historyLimit  = 15 * time.Second
	activeLimit   = 35 * time.Second
	maxSectionLen = 64 << 10
	fileMax       = 64 << 10
)
