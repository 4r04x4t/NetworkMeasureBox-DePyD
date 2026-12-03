package store

import (
	"math"
	"net/netip"
)

// Column limits in bytes (F-04b 3.5).
const (
	limServerText = 256
	limResultURL  = 2048
	limError      = 1000
	limColo       = 16
	limIfname     = 16
	limTCPWindow  = 32
	limVersion    = 40
	limEngineVer  = 64
	limBoxUID     = 64
	limISPName    = 128
	limGrade      = 4
	limSource     = 32
	limKind       = 64
	limDetail     = 2000
	limCause      = 200
	limOwnDetail  = 500
	limNSDetail   = 300
	limEndpoint   = 256
	limMessage    = 1000
	limZone       = 64
	limLabel      = 64
	limAddr       = 64
)

func freeOpt(o Opt[string], limit int) Opt[string] {
	if v, ok := o.Get(); ok {
		return Some(FreeText(v, limit))
	}
	return o
}

func tokenOpt(o Opt[string], limit int) error {
	if v, ok := o.Get(); ok {
		return Token(v, limit)
	}
	return nil
}

func nonNeg(o Opt[int64], field string) error {
	if v, ok := o.Get(); ok && v < 0 {
		return Invalid(field)
	}
	return nil
}

func finite(o Opt[float64], field string) error {
	if v, ok := o.Get(); ok && (math.IsNaN(v) || math.IsInf(v, 0)) {
		return Invalid(field)
	}
	return nil
}

// addrOpt checks an IP literal of the family wanted (4, 6 or 0 for either) in canonical form.
func addrOpt(o Opt[string], family int, field string) error {
	v, ok := o.Get()
	if !ok {
		return nil
	}
	a, err := netip.ParseAddr(v)
	if err != nil || a.Zone() != "" || a.String() != v {
		return Invalid(field)
	}
	if family == 4 && !a.Is4() || family == 6 && !a.Is6() {
		return Invalid(field)
	}
	return nil
}

// CheckSetup checks the setup codes (C-11's lists).
func CheckSetup(s Setup) error {
	for _, c := range []struct {
		l CodeList
		o Opt[string]
	}{{BoxMode, s.BoxMode}, {UplinkKind, s.UplinkKind}, {ISPPath, s.ISPPath}, {SetupSource, s.SetupSource}} {
		if err := c.l.CheckOpt(c.o); err != nil {
			return err
		}
	}
	return nil
}

// NormalizeSpeedtest checks every column of a speed test row and returns it with its free text
// cut (F-04b 3.3, 3.5.5). An error names the first wrong field.
func NormalizeSpeedtest(s Speedtest) (Speedtest, error) {
	if err := checkSpeedCodes(s); err != nil {
		return s, err
	}
	if err := checkSpeedNumbers(s); err != nil {
		return s, err
	}
	if err := checkSpeedText(s); err != nil {
		return s, err
	}
	if s.RawJSON != nil {
		if err := JSONObject(s.RawJSON, MaxRawJSON); err != nil {
			return s, Invalid("raw_json")
		}
	}
	s.ServerName = freeOpt(s.ServerName, limServerText)
	s.ServerLocation = freeOpt(s.ServerLocation, limServerText)
	s.Error = freeOpt(s.Error, limError)
	s.ISPName = freeOpt(s.ISPName, limISPName)
	return s, nil
}

func checkSpeedCodes(s Speedtest) error {
	for _, c := range []struct {
		l CodeList
		v string
	}{{Trigger, s.Trigger}, {SpeedStatus, s.Status}, {Engine, s.Engine}} {
		if err := c.l.Check(c.v); err != nil {
			return err
		}
	}
	for _, c := range []struct {
		l CodeList
		o Opt[string]
	}{{ClientIPSource, s.ClientIPSource}, {ConnectionType, s.ConnectionType},
		{CTypeSource, s.ConnectionTypeSource}, {ISPNameSource, s.ISPNameSource}} {
		if err := c.l.CheckOpt(c.o); err != nil {
			return err
		}
	}
	if v, ok := s.IPVersion.Get(); ok && v != 4 && v != 6 {
		return Invalid("ip_version")
	}
	if err := tokenOpt(s.ReasonCode, limKind); err != nil {
		return Invalid("reason_code")
	}
	if err := tokenOpt(s.BufferbloatGrade, limGrade); err != nil {
		return Invalid("bufferbloat_grade")
	}
	return CheckSetup(s.Setup)
}

func checkSpeedNumbers(s Speedtest) error {
	for _, c := range []struct {
		o Opt[int64]
		f string
	}{{s.DownBps, "down_bps"}, {s.UpBps, "up_bps"}, {s.PingUs, "ping_us"}, {s.JitterUs, "jitter_us"},
		{s.Retransmits, "retransmits"}, {s.DurationMS, "duration_ms"}, {s.BytesDown, "bytes_down"},
		{s.BytesUp, "bytes_up"}, {s.GatePeakKbps, "gate_peak_kbps"}, {s.ServerID, "server_id"}} {
		if err := nonNeg(c.o, c.f); err != nil {
			return err
		}
	}
	for _, c := range []struct {
		o Opt[int64]
		f string
	}{{s.StreamsDown, "streams_down"}, {s.StreamsUp, "streams_up"}} {
		if v, ok := c.o.Get(); ok && v < 1 {
			return Invalid(c.f)
		}
	}
	for _, c := range []struct {
		o Opt[float64]
		f string
	}{{s.LossPct, "loss_pct"}, {s.DownLoadedLatMS, "down_loaded_lat_ms"}, {s.UpLoadedLatMS, "up_loaded_lat_ms"},
		{s.BufferbloatDeltaMS, "bufferbloat_delta_ms"}, {s.CPUPeakPct, "cpu_peak_pct"}} {
		if err := finite(c.o, c.f); err != nil {
			return err
		}
	}
	for _, c := range []struct {
		o Opt[float64]
		f string
	}{{s.LossPct, "loss_pct"}, {s.CPUPeakPct, "cpu_peak_pct"}} {
		if v, ok := c.o.Get(); ok && (v < 0 || v > 100) {
			return Invalid(c.f)
		}
	}
	return nil
}

func checkSpeedText(s Speedtest) error {
	checks := []struct {
		err error
		f   string
	}{
		{addrOpt(s.ClientIP, 4, "client_ip"), "client_ip"},
		{addrOpt(s.ClientIPv6, 6, "client_ipv6"), "client_ipv6"},
		{addrOpt(s.BoundIP, 0, "bound_ip"), "bound_ip"},
		{tokenOpt(s.ServerHost, limServerText), "server_host"},
		{tokenOpt(s.ServerIP, limServerText), "server_ip"},
		{tokenOpt(s.Colo, limColo), "colo"},
		{tokenOpt(s.BoundIface, limIfname), "bound_iface"},
		{tokenOpt(s.ResultURL, limResultURL), "result_url"},
		{tokenOpt(s.NMBVersion, limVersion), "nmb_version"},
		{tokenOpt(s.BoxUID, limBoxUID), "box_uid"},
		{printOpt(s.TCPWindow, limTCPWindow), "tcp_window"},
		{printOpt(s.EngineVersion, limEngineVer), "engine_version"},
	}
	for _, c := range checks {
		if c.err != nil {
			return Invalid(c.f)
		}
	}
	return nil
}

func printOpt(o Opt[string], limit int) error {
	if v, ok := o.Get(); ok {
		return Printable(v, limit)
	}
	return nil
}
