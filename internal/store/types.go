package store

import "time"

// Cursor is the opaque position of a keyset page (F-04.md b.13). "" is the first page; a page's
// Next is "" when it is the last.
type Cursor string

// MaxPage is the largest limit of one list call (brief 2.14); a larger one is ErrInvalid.
const MaxPage = 5000

// Page is one page of a list call; its read transaction has ended before it is returned.
type Page[T any] struct {
	Rows []T
	Next Cursor
}

// MS gives milliseconds since the epoch, the one stored time unit (F-04b 3.3 point 1).
func MS(t time.Time) int64 { return t.UnixMilli() }

// FromMS is the inverse of MS, in UTC.
func FromMS(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// Setup is the setup of a measurement (F-04b 3.4, C-11's lists); unset = unknown.
type Setup struct {
	BoxMode     Opt[string]
	UplinkKind  Opt[string]
	ISPPath     Opt[string]
	SetupSource Opt[string]
}

// Sample is one probe (F-04b 3.5.3): TS is the send time; RTTus unset = lost.
type Sample struct {
	TargetID int64
	TS       time.Time
	RTTus    Opt[int64]
}

// Minute is one minute summary (F-04b 3.5.4).
type Minute struct {
	TargetID                       int64
	TS                             time.Time
	Sent, Lost                     int64
	RTTMin, RTTAvg, RTTMax, RTTP95 Opt[int64]
	JitterUs                       Opt[int64]
}

// Target is one ping target (F-04b 3.5.2).
type Target struct {
	ID      int64
	Addr    string
	Label   string
	Enabled bool
	Role    string
	Created Opt[time.Time]
	Retired Opt[time.Time]
}

// EnsureResult is the answer of EnsureTarget (brief 2.3).
type EnsureResult struct {
	ID       int64
	Created  bool
	RoleKept bool
	Role     string
}

// Event is one event row (F-04b 3.5.8); Params is a JSON object of at most 2,000 bytes or nil.
type Event struct {
	ID       int64
	TS       time.Time
	Severity string
	Source   string
	Kind     string
	Detail   Opt[string]
	Params   []byte
}

// Outage is one outage row (F-04b 3.5.9).
type Outage struct {
	ID             int64
	Start          time.Time
	End            Opt[time.Time]
	Cause          Opt[string]
	CauseCode      Opt[string]
	Setup          Setup
	DurationMS     Opt[int64]
	DurationSource Opt[string]
}

// OwnAction is one window of the box's own disruption (F-04b 3.5.12).
type OwnAction struct {
	ID        int64
	Start     time.Time
	End       Opt[time.Time]
	Kind      string
	Source    string
	Detail    Opt[string]
	EndReason Opt[string]
}

// NetworkState is one row of the setup history (F-04b 3.5.13).
type NetworkState struct {
	ID         int64
	TS         time.Time
	BoxMode    Opt[string]
	Iface      Opt[string]
	UplinkKind Opt[string]
	ISPPath    Opt[string]
	Source     string
	Detail     Opt[string]
}

// PortCheck is one port check (F-04b 3.5.7).
type PortCheck struct {
	ID          int64
	TS          time.Time
	Proto       string
	Port        int64
	Endpoint    string
	Bps         Opt[int64]
	BaselineBps Opt[int64]
	Verdict     string
}

// IfaceStat is one interface rate reading (F-04b 3.5.10).
type IfaceStat struct {
	TS           time.Time
	Iface        string
	RxBps, TxBps int64
}

// Alert is one alert row (F-04b 3.5.11).
type Alert struct {
	ID      int64
	TS      time.Time
	Rule    string
	State   string
	Message Opt[string]
}

// Zone is one row of time_zone_history (F-04b 3.5.14).
type Zone struct {
	TS     time.Time
	Zone   string
	Source string
}
