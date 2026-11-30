package speedconf

import (
	"net/url"
	"slices"

	"nmb/internal/config/schema"
)

// LibreSpeed is the librespeed_* keys of [speedtest] (brief M-17 section 6).
type LibreSpeed struct {
	IntervalMin, Streams, Duration int64
	Server                         string   // a list id or host; "" = nearest
	Servers                        []string // the owner's server URLs
	AllowHTTP, GetIP               bool
	ListURL                        string // "" = the built-in table only
}

// maxURLItem is the longest item of librespeed_servers (brief M-17 section 6).
const maxURLItem = 512

func libreSpeedFields() []field {
	at := func(f func(*LibreSpeed) *int64) func(*Settings) *int64 {
		return func(s *Settings) *int64 { return f(&s.Speedtest.LibreSpeed) }
	}
	bat := func(f func(*LibreSpeed) *bool) func(*Settings) *bool {
		return func(s *Settings) *bool { return f(&s.Speedtest.LibreSpeed) }
	}
	return []field{
		enumField("speedtest.automated_engine", func(s *Settings, w string) {
			s.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngine(w)
		}),
		{name: "speedtest.mixed_engines", apply: applyMixed},
		intField("speedtest.librespeed_interval_min", at(func(l *LibreSpeed) *int64 { return &l.IntervalMin })),
		intField("speedtest.librespeed_streams", at(func(l *LibreSpeed) *int64 { return &l.Streams })),
		intField("speedtest.librespeed_duration", at(func(l *LibreSpeed) *int64 { return &l.Duration })),
		boolField("speedtest.librespeed_allow_http", bat(func(l *LibreSpeed) *bool { return &l.AllowHTTP })),
		boolField("speedtest.librespeed_getip", bat(func(l *LibreSpeed) *bool { return &l.GetIP })),
		{name: "speedtest.librespeed_server", apply: applyLibreServer},
		{name: "speedtest.librespeed_servers", apply: applyLibreServers},
		{name: "speedtest.librespeed_list_url", apply: applyLibreListURL},
	}
}

// applyMixed: unknown words dropped (the row says drop), the order as written, no word twice.
func applyMixed(s *Settings, text string, k schema.Key) (int, error) {
	var seen []string
	list, dropped, err := parseList(text, k, func(w string) (string, error) {
		v, err := parseEnum(w, k)
		if err == nil && slices.Contains(seen, v) {
			return "", codeEnum
		}
		seen = append(seen, v)
		return v, err
	})
	if err == nil {
		s.Speedtest.MixedEngines = list
	}
	return dropped, err
}

func applyLibreServer(s *Settings, text string, k schema.Key) (int, error) {
	v, err := parseText(text, k)
	if err == nil {
		s.Speedtest.LibreSpeed.Server = v
	}
	return 0, err
}

func applyLibreServers(s *Settings, text string, k schema.Key) (int, error) {
	list, dropped, err := parseList(text, k, func(item string) (string, error) { return parseURL(item, k, maxURLItem) })
	if err == nil {
		s.Speedtest.LibreSpeed.Servers = list
	}
	return dropped, err
}

func applyLibreListURL(s *Settings, text string, k schema.Key) (int, error) {
	if text == "" && k.EmptyAllowed {
		s.Speedtest.LibreSpeed.ListURL = ""
		return 0, nil
	}
	v, err := parseURL(text, k, k.MaxLen)
	if err == nil {
		s.Speedtest.LibreSpeed.ListURL = v
	}
	return 0, err
}

// parseText: a str value: no control character, at most the row's bytes.
func parseText(s string, k schema.Key) (string, error) {
	if k.MaxLen > 0 && len(s) > k.MaxLen {
		return "", codeLong
	}
	if !noControl(s) || s == "" && !k.EmptyAllowed {
		return "", codeType
	}
	return s, nil
}

// parseURL: an absolute URL of one of the row's schemes with a host, at most limit bytes, no
// control character and no space. The engine checks its own rules again (ParseServerURL).
func parseURL(s string, k schema.Key, limit int) (string, error) {
	if limit > 0 && len(s) > limit {
		return "", codeLong
	}
	if !noControl(s) || slices.Contains([]byte(s), ' ') {
		return "", codeType
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || !slices.Contains(k.Schemes, u.Scheme) {
		return "", codeType
	}
	return s, nil
}
