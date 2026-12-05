package speedconf

import "nmb/internal/config/schema"

// field is one key this reader takes: its name and how a checked value is set. apply returns
// how many list items it dropped, or the refusal; it changes nothing when it refuses.
type field struct {
	name  string
	apply func(s *Settings, text string, k schema.Key) (int, error)
}

func wantedSections() map[string]bool {
	return map[string]bool{"iperf": true, "speedtest": true, "data_cap": true, "isp": true}
}

// fieldTable is every key of brief SPD-1 R5, as a table (no switch over names).
//
//nmb:allow-long one line per key
func fieldTable(connectionTypes []string) []field {
	return append([]field{
		boolField("iperf.enabled", func(s *Settings) *bool { return &s.Iperf.Enabled }),
		boolField("iperf.automated_enabled", func(s *Settings) *bool { return &s.Iperf.AutomatedEnabled }),
		boolField("iperf.reverse", func(s *Settings) *bool { return &s.Iperf.Reverse }),
		boolField("iperf.bidir", func(s *Settings) *bool { return &s.Iperf.Bidir }),
		boolField("iperf.server_enabled", func(s *Settings) *bool { return &s.Iperf.ServerEnabled }),
		hostField("iperf.target_host", func(s *Settings) *string { return &s.Iperf.TargetHost }),
		portField("iperf.target_port", func(s *Settings) *int64 { return &s.Iperf.TargetPort }),
		portField("iperf.server_port", func(s *Settings) *int64 { return &s.Iperf.ServerPort }),
		intField("iperf.duration", func(s *Settings) *int64 { return &s.Iperf.Duration }),
		intField("iperf.parallel", func(s *Settings) *int64 { return &s.Iperf.Parallel }),
		enumField("iperf.protocol", func(s *Settings, w string) { s.Iperf.Protocol = schema.IperfProtocol(w) }),
		enumField("iperf.auto_direction", func(s *Settings, w string) { s.Iperf.AutoDirection = schema.IperfAutoDirection(w) }),
		{name: "iperf.extra_servers", apply: applyServers},
		intField("speedtest.iperf3_interval_min", func(s *Settings) *int64 { return &s.Speedtest.Iperf3IntervalMin }),
		intField("speedtest.ookla_interval_min", func(s *Settings) *int64 { return &s.Speedtest.OoklaIntervalMin }),
		intField("speedtest.cloudflare_interval_min", func(s *Settings) *int64 { return &s.Speedtest.CloudflareIntervalMin }),
		intField("speedtest.fastcom_interval_min", func(s *Settings) *int64 { return &s.Speedtest.FastcomIntervalMin }),
		intField("speedtest.rtr_interval_min", func(s *Settings) *int64 { return &s.Speedtest.RTRIntervalMin }),
		{name: "speedtest.daily_data_limit_mb", apply: applyDailyLimit},
		enumField("speedtest.schedule_mode", func(s *Settings, w string) { s.Speedtest.ScheduleMode = schema.SpeedtestScheduleMode(w) }),
		{name: "speedtest.schedule_quiet", apply: applyQuiet},
		intField("speedtest.schedule_jitter_pct", func(s *Settings) *int64 { return &s.Speedtest.ScheduleJitterPct }),
		enumField("data_cap.period", func(s *Settings, w string) { s.DataCap.Period = schema.DataCapPeriod(w) }),
		intField("data_cap.reset_day", func(s *Settings) *int64 { return &s.DataCap.ResetDay }),
		optField("data_cap.wired_mb", func(s *Settings) *schema.OptInt { return &s.DataCap.WiredMB }),
		optField("data_cap.wifi_mb", func(s *Settings) *schema.OptInt { return &s.DataCap.WifiMB }),
		optField("data_cap.usb_mb", func(s *Settings) *schema.OptInt { return &s.DataCap.USBMB }),
		optField("data_cap.lag_mb", func(s *Settings) *schema.OptInt { return &s.DataCap.LAGMB }),
		enumField("data_cap.decision_wired", func(s *Settings, w string) { s.DataCap.DecisionWired = w }),
		enumField("data_cap.decision_wifi", func(s *Settings, w string) { s.DataCap.DecisionWifi = w }),
		enumField("data_cap.decision_usb", func(s *Settings, w string) { s.DataCap.DecisionUSB = w }),
		enumField("data_cap.decision_lag", func(s *Settings, w string) { s.DataCap.DecisionLAG = w }),
		{name: "data_cap.by_type", apply: byTypeApply(connectionTypes)},
		enumField("isp.connection_type", func(s *Settings, w string) { s.ISP.ConnectionType = w }),
	}, libreSpeedFields()...)
}

func boolField(name string, at func(*Settings) *bool) field {
	return field{name: name, apply: func(s *Settings, text string, _ schema.Key) (int, error) {
		v, err := parseBool(text)
		if err == nil {
			*at(s) = v
		}
		return 0, err
	}}
}

func intField(name string, at func(*Settings) *int64) field {
	return field{name: name, apply: func(s *Settings, text string, k schema.Key) (int, error) {
		v, err := parseInt(text, k)
		if err == nil {
			*at(s) = v
		}
		return 0, err
	}}
}

func portField(name string, at func(*Settings) *int64) field {
	return field{name: name, apply: func(s *Settings, text string, k schema.Key) (int, error) {
		v, err := parsePort(text, k)
		if err == nil {
			*at(s) = v
		}
		return 0, err
	}}
}

// optField: an int or "" (and the row's alternative words that mean "") for "no number".
func optField(name string, at func(*Settings) *schema.OptInt) field {
	return field{name: name, apply: func(s *Settings, text string, k schema.Key) (int, error) {
		if text == "" && k.EmptyAllowed || alternativeMeansUnset(text, k) {
			*at(s) = schema.OptInt{}
			return 0, nil
		}
		v, err := parseInt(text, k)
		if err == nil {
			*at(s) = schema.OptInt{Value: v, Set: true}
		}
		return 0, err
	}}
}

func alternativeMeansUnset(text string, k schema.Key) bool {
	for _, a := range k.Alternatives {
		if a.Word == text && a.Means == "" {
			return true
		}
	}
	return false
}

func enumField(name string, set func(*Settings, string)) field {
	return field{name: name, apply: func(s *Settings, text string, k schema.Key) (int, error) {
		w, err := parseEnum(text, k)
		if err == nil {
			set(s, w)
		}
		return 0, err
	}}
}

func hostField(name string, at func(*Settings) *string) field {
	return field{name: name, apply: func(s *Settings, text string, k schema.Key) (int, error) {
		if text == "" && k.EmptyAllowed {
			*at(s) = ""
			return 0, nil
		}
		h, err := parseHost(text)
		if err == nil {
			*at(s) = h
		}
		return 0, err
	}}
}

func applyServers(s *Settings, text string, k schema.Key) (int, error) {
	list, dropped, err := parseList(text, k, parseHostPort)
	if err == nil {
		s.Iperf.ExtraServers = list
	}
	return dropped, err
}

func applyDailyLimit(s *Settings, text string, k schema.Key) (int, error) {
	v, err := parseFloat(text, k)
	if err == nil {
		s.Speedtest.DailyDataLimitMB = v
	}
	return 0, err
}

// applyQuiet takes the quiet window of the schedule (brief M-04b R1, R9); "" is no window.
func applyQuiet(s *Settings, text string, k schema.Key) (int, error) {
	if k.MaxLen > 0 && len(text) > k.MaxLen {
		return 0, codeLong
	}
	w, err := ParseWindow(text)
	if err == nil {
		s.Speedtest.ScheduleQuiet = w
	}
	return 0, err
}
