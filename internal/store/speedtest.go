package store

import "time"

// Speedtest is one engine run (F-04b 3.5.5): measured, skipped, aborted or failed. Every
// measured value is an optional, so a value that was not measured is NULL (KF-0070).
type Speedtest struct {
	ID      int64
	TS      time.Time
	Trigger string
	Status  string
	Engine  string

	ServerID       Opt[int64]
	ServerName     Opt[string]
	ServerHost     Opt[string]
	ServerLocation Opt[string]
	ServerIP       Opt[string]
	Colo           Opt[string]

	DownBps, UpBps     Opt[int64]
	PingUs, JitterUs   Opt[int64]
	LossPct            Opt[float64]
	DownLoadedLatMS    Opt[float64]
	UpLoadedLatMS      Opt[float64]
	BufferbloatGrade   Opt[string]
	BufferbloatDeltaMS Opt[float64]

	ResultURL Opt[string]
	RawJSON   []byte
	Error     Opt[string]

	ConnectionType       Opt[string]
	ConnectionTypeSource Opt[string]
	ClientIP             Opt[string]
	ClientIPv6           Opt[string]
	ClientIPSource       Opt[string]
	ClientIPCheckedTS    Opt[time.Time]
	BoundIface           Opt[string]
	BoundIP              Opt[string]
	Retransmits          Opt[int64]
	TCPWindow            Opt[string]
	CycleTS              Opt[time.Time]
	DurationMS           Opt[int64]
	NMBVersion           Opt[string]
	Setup                Setup

	ReasonCode      Opt[string]
	EngineVersion   Opt[string]
	BytesDown       Opt[int64]
	BytesUp         Opt[int64]
	StreamsDown     Opt[int64]
	StreamsUp       Opt[int64]
	IPVersion       Opt[int64]
	GateVisible     Opt[bool]
	GatePeakKbps    Opt[int64]
	CPUPeakPct      Opt[float64]
	BoxUID          Opt[string]
	ISPName         Opt[string]
	ISPNameSource   Opt[string]
	UserAgentCustom Opt[bool]
}
