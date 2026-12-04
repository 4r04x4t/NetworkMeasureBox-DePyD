package wire

// The scanner's own bounds (brief S-13 5.2; spec/api/collector.json "limits").
const (
	maxNameBytes   = 64 // one member name, decoded
	maxNumberBytes = 40 // one number text that is converted
	maxUnknown     = 32 // unknown member names in one object
	knownDepth     = 3  // containers of the known shape: body, list or object, row
	skipDepth      = 8  // containers inside a value that is skipped
	maxLevels      = knownDepth + skipDepth + 1
	maxCodeBytes   = 32 // longer text is no code of any list
	maxIPBytes     = 64 // longer text is no address
	scratchBytes   = 6144
	headBytes      = 512
)

// The time bound in units of scanner.work: parsing a body of n bytes and reading every row of
// it takes at most workPerByte*n + workFixed.
const (
	workPerByte = 64
	workFixed   = 4096
)

// Shared value ranges (F-04e 4.20: id, ms, count, us).
const (
	maxID       = 1<<53 - 1
	maxCount    = 1<<31 - 1
	maxUs       = 60_000_000
	maxBps      = 1_000_000_000_000
	maxDuration = 86_400_000
	hourMs      = 3_600_000
)

// Sizes of the two request bodies and of the lists (brief S-13 4.3, 5.1, 5.5, 5.8).
const (
	MaxIngestBody  = 8 << 20
	MaxPollBody    = 262_144
	MaxSpeedtests  = 2000
	MaxPingHours   = 5000
	MaxCorrections = 20_000
	MaxEvents      = 2000
	MaxResults     = 100
	MaxMarkdown    = 2_000_000
	MaxCommands    = 5
	FutureMs       = 86_400_000 // a time further ahead of the server's clock is not trusted
)

// The kinds of rows a body carries; they index Limits.Rows and the members of Stats.
const (
	KindSpeed = iota
	KindPing
	KindCorrection
	KindEvent
	KindResult
	NumKinds
)

// MaxFields is the largest number of members a known object has (a speed row).
const MaxFields = 32

// Limits are the bounds a decoder is called with. The server passes its settings; the zero value
// refuses everything.
type Limits struct {
	Body int           // the body's length in bytes
	Rows [NumKinds]int // elements of each list
}

// IngestLimits are the protocol's limits of an /api/ingest body.
func IngestLimits() Limits {
	return Limits{Body: MaxIngestBody, Rows: [NumKinds]int{
		KindSpeed: MaxSpeedtests, KindPing: MaxPingHours, KindCorrection: MaxCorrections, KindEvent: MaxEvents,
	}}
}

// PollLimits are the protocol's limits of an /api/poll body.
func PollLimits() Limits {
	return Limits{Body: MaxPollBody, Rows: [NumKinds]int{KindResult: MaxResults}}
}

// The paths of the two box routes.
const (
	PathIngest = "/api/ingest"
	PathPoll   = "/api/poll"
)

// Options are what a decoder needs besides the body.
type Options struct {
	Limits Limits
	// NowMs is the server's clock, ms UTC; times more than FutureMs ahead of it are not trusted.
	// It must be above 0: a decoder called without a clock refuses with RefInternal, because
	// with a clock of 0 every real time would read as "in the future" and be lost unseen.
	NowMs int64
}
