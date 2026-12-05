//go:build !router

package rtr

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"
)

// The identity sent to RTR (brief 4.7, D10, F-M08-09): the allow-listed client name, the server
// type, the product, RTR's own "unknown" network type (3.4 #16; the runner passes no uplink kind
// yet) and the test-set version every RTR client sends.
const (
	clientName      = "RMBT"
	serverTypeRMBT  = "RMBT"
	serverTypeHTTP  = "RMBThttp"
	productName     = "NetworkMeasureBox"
	clientType      = "DESKTOP"
	platformName    = "LINUX"
	testSetVersion  = "0.9"
	networkUnknown  = 98
	languageEnglish = "en"
	timezoneUTC     = "UTC"
)

type settingsBody struct {
	Name            string `json:"name"`
	Type            string `json:"type"`
	Platform        string `json:"platform"`
	Product         string `json:"product"`
	Language        string `json:"language"`
	Timezone        string `json:"timezone"`
	SoftwareVersion string `json:"softwareVersionName"`
	Accepted        bool   `json:"terms_and_conditions_accepted"`
	AcceptedVersion int64  `json:"terms_and_conditions_accepted_version,omitempty"`
	UUID            string `json:"uuid,omitempty"`
	Capabilities    caps   `json:"capabilities"`
}

type caps struct {
	RMBTHTTP bool `json:"RMBThttp"`
}

type settingsAnswer struct {
	Settings []struct {
		UUID  string `json:"uuid"`
		Terms struct {
			Version flexInt `json:"version"`
			URL     string  `json:"url"`
		} `json:"terms_and_conditions"`
		URLs struct {
			Share string `json:"url_share"`
		} `json:"urls"`
	} `json:"settings"`
}

// Terms is a service's current terms as its settings answer gives them.
type Terms struct {
	Version  int64
	URL      string
	ShareURL string // "" when the answer has none
	UUID     string // the client UUID the answer confirmed or issued; "" when none
}

// settings calls /settings: without consent only to read the terms (no UUID, accepted false,
// brief 4.7), with consent with the stored UUID and the accepted version.
func (c *controlConn) settings(ctx context.Context, consent *ConsentRecord, uuid string) (Terms, error) {
	body := settingsBody{Name: clientName, Type: clientType, Platform: platformName, Product: productName,
		Language: languageEnglish, Timezone: timezoneUTC, SoftwareVersion: c.r.e.deps.Version,
		Capabilities: caps{RMBTHTTP: true}}
	if consent != nil {
		body.Accepted, body.AcceptedVersion, body.UUID = true, consent.TermsVersion, uuid
	}
	var ans settingsAnswer
	errs, err := c.post(ctx, "settings", body, &ans)
	if err != nil {
		return Terms{}, err
	}
	if ce := errorsReason(errs); ce != nil {
		return Terms{}, ce
	}
	if len(ans.Settings) == 0 {
		return Terms{}, ctlFail(ReasonControlError, errors.New("no settings"))
	}
	s := ans.Settings[0]
	t := Terms{Version: s.Terms.Version.v, URL: s.Terms.URL}
	if !s.Terms.Version.set || t.Version <= 0 || !httpsURL(t.URL) {
		return Terms{}, ctlFail(ReasonControlError, errors.New("terms version or URL missing"))
	}
	if httpsURL(s.URLs.Share) && len(s.URLs.Share) <= 256 && strings.HasSuffix(s.URLs.Share, "/") {
		t.ShareURL = s.URLs.Share
	}
	if u := strings.TrimPrefix(s.UUID, "U"); isUUID(u) {
		t.UUID = u
	}
	return t, nil
}

type testRequestBody struct {
	UUID             string     `json:"uuid"`
	Client           string     `json:"client"`
	Version          string     `json:"version"`
	Type             string     `json:"type"`
	Platform         string     `json:"platform"`
	Product          string     `json:"product"`
	SoftwareVersion  string     `json:"softwareVersion"`
	SoftwareRevision string     `json:"softwareRevision"`
	Language         string     `json:"language"`
	Timezone         string     `json:"timezone"`
	Time             int64      `json:"time"`
	Capabilities     caps       `json:"capabilities"`
	ProtocolVersion  string     `json:"protocol_version,omitempty"`
	PreferServer     string     `json:"prefer_server,omitempty"`
	UserServer       bool       `json:"user_server_selection,omitempty"`
	UserLoopMode     bool       `json:"user_loop_mode,omitempty"`
	LoopInfo         *loopModeJ `json:"loopmode_info,omitempty"`
}

type loopModeJ struct {
	MaxDelay    int64  `json:"max_delay"`
	TestCounter int64  `json:"test_counter"`
	LoopUUID    string `json:"loop_uuid,omitempty"`
}

type testAnswer struct {
	Token      string   `json:"test_token"`
	TestUUID   string   `json:"test_uuid"`
	OpenUUID   string   `json:"open_test_uuid"`
	Address    string   `json:"test_server_address"`
	Port       flexInt  `json:"test_server_port"`
	Encryption flexBool `json:"test_server_encryption"`
	ServerType string   `json:"test_server_type"`
	ServerName string   `json:"test_server_name"`
	Duration   flexInt  `json:"test_duration"`
	Threads    flexInt  `json:"test_numthreads"`
	Pings      flexInt  `json:"test_numpings"`
	Wait       flexInt  `json:"test_wait"`
	RemoteIP   string   `json:"client_remote_ip"`
	Provider   string   `json:"provider"`
	LoopUUID   string   `json:"loop_uuid"`
}

// params are the checked test parameters (brief 4.2, 4.6).
type params struct {
	token, testUUID, openUUID, address, serverType, serverName, provider, loopUUID string
	port                                                                           int
	duration, wait                                                                 time.Duration
	threads, pings                                                                 int
	remoteIP                                                                       netip.Addr
}

// Bounds of the test parameters (brief 4.2): CTL's and the server's ranges.
const (
	maxDuration = 30
	maxThreads  = 9
	maxWait     = 120
	maxPingsReq = 200
	defaultPing = 10
)

// testRequest calls /testRequest and checks every field it uses.
func (c *controlConn) testRequest(ctx context.Context, body testRequestBody) (params, error) {
	var ans testAnswer
	errs, err := c.post(ctx, "testRequest", body, &ans)
	if err != nil {
		return params{}, err
	}
	if ce := errorsReason(errs); ce != nil {
		return params{}, ce
	}
	return checkParams(ans)
}

func checkParams(a testAnswer) (params, error) {
	for _, fault := range [...]func(testAnswer) string{identityFault, serverFault, runFault} {
		if what := fault(a); what != "" {
			return params{}, ctlFail(ReasonBadParameters, errors.New(what))
		}
	}
	p := params{token: a.Token, testUUID: a.TestUUID, openUUID: a.OpenUUID, address: a.Address,
		serverType: a.ServerType, serverName: a.ServerName, provider: a.Provider}
	p.port, p.threads, p.pings = int(a.Port.v), int(a.Threads.v), defaultPing
	p.duration, p.wait = time.Duration(a.Duration.v)*time.Second, time.Duration(a.Wait.v)*time.Second
	if a.Pings.set {
		p.pings = int(a.Pings.v)
	}
	p.serverName = boundText(a.ServerName, 128)
	p.provider = boundText(a.Provider, 128)
	if ip, err := netip.ParseAddr(a.RemoteIP); err == nil {
		p.remoteIP = ip.Unmap()
	}
	if isLoopUUID(a.LoopUUID) {
		p.loopUUID = a.LoopUUID
	}
	return p, nil
}

// identityFault is what is wrong with the numbers' form, the token or the test ids ("" when
// nothing); checkParams asks it first.
func identityFault(a testAnswer) string {
	switch {
	case a.Port.bad || a.Duration.bad || a.Threads.bad || a.Pings.bad || a.Wait.bad:
		return "number"
	case !printableNoSpace(a.Token) || len(a.Token) > 512:
		return "token"
	case !isUUID(a.TestUUID) || !(len(a.OpenUUID) == 37 && a.OpenUUID[0] == 'O' && isUUID(a.OpenUUID[1:])):
		return "test uuid"
	}
	return ""
}

// serverFault is what is wrong with the test server's address, port, encryption or type.
func serverFault(a testAnswer) string {
	switch {
	case !serverAddress(a.Address):
		return "server address"
	case !a.Port.set || a.Port.v < 1 || a.Port.v > 65535:
		return "server port"
	case !a.Encryption.set || !a.Encryption.v:
		return "unencrypted test server" // D9
	case a.ServerType != serverTypeHTTP && a.ServerType != serverTypeRMBT:
		return "server type"
	}
	return ""
}

// runFault is what is wrong with the run's duration, threads, wait or pings.
func runFault(a testAnswer) string {
	switch {
	case !a.Duration.set || a.Duration.v < 1 || a.Duration.v > maxDuration:
		return "duration"
	case !a.Threads.set || a.Threads.v < 1 || a.Threads.v > maxThreads:
		return "threads"
	case a.Wait.v < 0 || a.Wait.v > maxWait || (a.Pings.set && (a.Pings.v < 1 || a.Pings.v > maxPingsReq)):
		return "wait or pings"
	}
	return ""
}

// serverAddress:a host name (RFC 1123 labels, any case) or an IP literal, at most 253 bytes.
func serverAddress(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Zone() == ""
	}
	for _, l := range strings.Split(strings.ToLower(s), ".") {
		if !label(l) {
			return false
		}
	}
	return true
}

func boundText(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return printableOnly(s)
}
