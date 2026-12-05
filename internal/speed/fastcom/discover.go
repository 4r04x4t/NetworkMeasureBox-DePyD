//go:build !router

package fastcom

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"nmb/internal/speed"
)

// apiAnswer is the v2 API's answer (brief 3.1 P3); unknown fields are ignored.
type apiAnswer struct {
	Client struct {
		IP       string `json:"ip"`
		ASN      string `json:"asn"`
		ISP      string `json:"isp"`
		Location struct {
			City    string `json:"city"`
			Country string `json:"country"`
		} `json:"location"`
	} `json:"client"`
	Targets []struct {
		URL      string `json:"url"`
		Location struct {
			City    string `json:"city"`
			Country string `json:"country"`
		} `json:"location"`
	} `json:"targets"`
}

// target is one Open Connect server of the run.
type target struct {
	ep        endpoint
	path      string // "/speedtest..." without the query
	query     string // opaque, never logged or recorded
	city      string
	country   string
	peer      netip.Addr
	connectMs *float64
	samplesMs []float64
	mu        sync.Mutex
	errors    []string
	bytesDown uint64
	bytesUp   uint64
}

func (t *target) addError(code string) {
	t.mu.Lock()
	if len(t.errors) < maxSrvErrors {
		t.errors = append(t.errors, code)
	}
	t.mu.Unlock()
}

// latencyMs is the minimum of the timed samples; false when none.
func (t *target) latencyMs() (float64, bool) {
	if len(t.samplesMs) == 0 {
		return 0, false
	}
	m := t.samplesMs[0]
	for _, v := range t.samplesMs[1:] {
		m = min(m, v)
	}
	return m, true
}

// discover gets the token (cache, else page and script) and the API's server list. A 401 on a
// cached token fetches the token once more (brief 3.10, B11 proposal); a second 401 or a 401
// on a fresh token is a refusal.
func (r *run) discover(ctx context.Context) ([]*target, error) {
	tok, cached := r.e.cachedToken(r.req.Clock)
	r.rec.TokenSource = "cache"
	if !cached {
		var err error
		if tok, err = r.fetchToken(ctx); err != nil {
			return nil, err
		}
	}
	ans, err := r.callAPI(ctx, tok)
	if reasonOf(err) == reasonUnauthorized && cached {
		r.e.dropToken()
		if tok, err = r.fetchToken(ctx); err != nil {
			return nil, err
		}
		ans, err = r.callAPI(ctx, tok)
	}
	if reasonOf(err) == reasonUnauthorized {
		ref := &speed.Refused{Service: "fastcom:" + apiHost, Phase: "api", Code: 401}
		r.refuse(ref)
		return nil, &failure{reason: ReasonRefused, refused: ref, err: err}
	}
	if err != nil {
		return nil, err
	}
	r.e.keepToken(r.req.Clock, tok)
	r.rec.client(ans)
	ts := r.targets(ans)
	r.e.log("fastcom_discover")
	if len(ts) == 0 {
		return nil, fail(ReasonNoServers, errors.New("no usable server"))
	}
	return ts, nil
}

// fetchToken reads the page, its app script and the token in it (no built-in token, D1/D6).
func (r *run) fetchToken(ctx context.Context) (string, error) {
	r.rec.TokenSource = "page"
	ep := endpoint{host: pageHost, port: httpsPort, https: true}
	page, err := r.fetch(ctx, ep, "/", pageMax)
	if err != nil {
		return "", pageErr(err)
	}
	script, ok := findScript(page)
	if !ok {
		return "", fail(ReasonTokenMissing, errors.New("no app script on the page"))
	}
	body, err := r.fetch(ctx, ep, script, scriptMax)
	if err != nil {
		return "", pageErr(err)
	}
	tok, ok := extractToken(body)
	if !ok {
		return "", fail(ReasonTokenMissing, errors.New("no token in the script"))
	}
	return tok, nil
}

func pageErr(err error) error {
	switch reasonOf(err) {
	case ReasonRefused, speed.ReasonCancelled:
		return err
	}
	return &failure{reason: ReasonPageUnreachable, err: err}
}

func (r *run) callAPI(ctx context.Context, tok string) (apiAnswer, error) {
	var ans apiAnswer
	q := "?https=" + strconv.FormatBool(!r.e.cfg.PlainHTTP) + "&token=" + url.QueryEscape(tok) +
		"&urlCount=" + strconv.Itoa(urlCount)
	b, err := r.fetch(ctx, endpoint{host: apiHost, port: httpsPort, https: true}, apiPath+q, apiMax)
	switch reasonOf(err) {
	case "":
	case ReasonRefused, speed.ReasonCancelled, reasonUnauthorized:
		return ans, err
	default:
		return ans, &failure{reason: ReasonAPIError, err: err}
	}
	if ans, err = parseAPI(b); err != nil {
		return ans, &failure{reason: ReasonAPIError, err: err}
	}
	return ans, nil
}

// findScript is the page's app script path (`<script src="/app-<hex>.js">`).
func findScript(page []byte) (string, bool) {
	m := regexp.MustCompile(`<script[^>]*\ssrc="(/app-[0-9a-f]{1,64}\.js)"`).FindSubmatch(page)
	if m == nil {
		return "", false
	}
	return string(m[1]), true
}

// extractToken is the script's token (1-128 of [A-Za-z0-9]).
func extractToken(script []byte) (string, bool) {
	m := regexp.MustCompile(`token:"([A-Za-z0-9]{1,128})"`).FindSubmatch(script)
	if m == nil {
		return "", false
	}
	return string(m[1]), true
}

// parseAPI parses the answer.
func parseAPI(b []byte) (apiAnswer, error) {
	var a apiAnswer
	if err := json.Unmarshal(b, &a); err != nil {
		return a, err
	}
	return a, nil
}

// targets are the API's usable servers, at most urlCount (F-M07-8: the rest is dropped).
func (r *run) targets(ans apiAnswer) []*target {
	var out []*target
	for _, t := range ans.Targets {
		if len(out) == urlCount {
			break
		}
		tg, ok := validateTarget(t.URL, !r.e.cfg.PlainHTTP)
		if !ok {
			r.rec.Dropped++
			r.e.log("fastcom_target_dropped")
			continue
		}
		tg.city, tg.country = clip(t.Location.City), clip(t.Location.Country)
		out = append(out, tg)
	}
	return out
}

// validateTarget accepts only the transport's scheme on its standard port, a host, a path under
// /speedtest and a bounded query; no user info or fragment (brief 3.1 P3b). The address is
// checked when dialled (public peers only).
func validateTarget(raw string, https bool) (*target, bool) {
	if len(raw) > 2*queryMax {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" || u.Hostname() == "" {
		return nil, false
	}
	scheme, port := "http", uint16(httpPort)
	if https {
		scheme, port = "https", httpsPort
	}
	if u.Scheme != scheme || (u.Port() != "" && u.Port() != strconv.Itoa(int(port))) {
		return nil, false
	}
	if !speedtestPathQuery(u) {
		return nil, false
	}
	host := u.Hostname()
	if a, err := netip.ParseAddr(host); err == nil && a.Zone() != "" {
		return nil, false
	}
	return &target{ep: endpoint{host: host, port: port, https: https}, path: strings.TrimSuffix(u.EscapedPath(), "/"),
		query: u.RawQuery}, true
}

// speedtestPathQuery: a path under /speedtest and a bounded query without blanks.
func speedtestPathQuery(u *url.URL) bool {
	if u.EscapedPath() != "/speedtest" && !strings.HasPrefix(u.EscapedPath(), "/speedtest/") {
		return false
	}
	return len(u.RawQuery) <= queryMax && !strings.ContainsAny(u.RawQuery, " \t\r\n")
}

// request is the path of a range request with the server's query.
func (t *target) request(rng string) string {
	s := t.path + rng
	if t.query != "" {
		s += "?" + t.query
	}
	return s
}

// clip bounds a text from the answer.
func clip(s string) string {
	const maxText = 64
	if len(s) > maxText {
		return s[:maxText]
	}
	return s
}

// label is the Open Connect name's parts: site code (colo) and kind (isp, ix); "" when the name
// has another form (brief 3.3 Colo, 3.4).
func parseLabel(host string) (site, kind string) {
	first, _, _ := strings.Cut(host, ".")
	parts := strings.Split(first, "-")
	if len(parts) < 4 || !strings.HasPrefix(parts[0], "ipv") {
		return "", ""
	}
	s := parts[2]
	if len(s) < 3 || len(s) > 16 || !alnum(s) {
		return "", ""
	}
	switch parts[len(parts)-1] {
	case "isp", "ix":
		kind = parts[len(parts)-1]
	}
	return strings.ToUpper(s), kind
}

func alnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
