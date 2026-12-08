package lite

import (
	"bufio"
	"errors"
	"io"
	"net/netip"
	"strings"
)

// The request reader: HTTP/1.0 and 1.1, GET and HEAD without a body, and POST with a small
// form body (the login's two addresses only, package S-01r). It keeps what the routes use and
// nothing else. Everything is bounded: a line by the reader's buffer, the header by its count
// and its bytes. Nothing is percent-decoded: no address of this server needs it, so a "%" is
// refused like every other byte outside the allowed set.

const (
	readBuffer     = 2048 // the longest line: the request line or one header
	maxHeaderLines = 48
	maxHeaderBytes = 8192
	maxQueryParams = 4
	// maxBody bounds the login form (brief S-01r 4.4); every POST route has its own limit
	// (routes.go), and maxLengthDigits bounds the digits of a Content-Length before it is a number
	maxBody         = 256
	maxLengthDigits = 4
	typeForm        = "application/x-www-form-urlencoded"
	// a streamed body (package RTUI2: the firmware image) is not read here: its route reads it
	// from the connection as it comes; maxStreamDigits bounds its Content-Length's digits
	maxStreamDigits = 8
	typeOctets      = "application/octet-stream"
)

var (
	errBadRequest = errors.New("bad request")
	errTooLarge   = errors.New("request header too large")
	errMethod     = errors.New("method not allowed")
)

type request struct {
	head       bool // HEAD: the answer without its body
	path       string
	query      map[string]string
	host       string
	hostSeen   bool // a Host header was read (also an empty one)
	gzip       bool
	noneMatch  string
	acceptLang string
	close      bool // the client asked for the connection to end, or speaks HTTP/1.0
	post       bool
	length     int  // Content-Length (POST only)
	limit      int  // the route's largest body (POST only)
	stream     bool // the route reads the body itself (length up to limit, not read here)
	octets     bool // Content-Type is application/octet-stream
	lengthSeen bool
	form       bool   // Content-Type is the form type
	origin     string // the Origin header
	originSeen bool
	token      string // the session cookie's value ("" when none, or given twice)
	cookies    int    // session cookies seen
	body       []byte // the POST body (at most limit)
}

// readRequest reads one request. io.EOF before the first byte is returned as it is (the client
// closed an idle connection). limit gives the largest body of a POST to a path and whether its
// route reads the body itself: it is asked once the request line is read, so a body over its
// route's limit is refused by its Content-Length, before a byte of it is read. A streamed body
// is left in br, and the connection ends after its answer.
func readRequest(br *bufio.Reader, limit func(path string) (int, bool)) (request, error) {
	var r request
	line, err := readLine(br)
	if err != nil {
		return r, err
	}
	total := len(line)
	if err := r.requestLine(line); err != nil {
		return r, err
	}
	if r.post {
		r.limit, r.stream = limit(r.path)
		r.close = r.close || r.stream
	}
	for range maxHeaderLines {
		if line, err = readLine(br); err != nil {
			return r, errBadRequest
		}
		if line == "" {
			return r, r.readBody(br)
		}
		if total += len(line); total > maxHeaderBytes {
			return r, errTooLarge
		}
		if err := r.header(line); err != nil {
			return r, err
		}
	}
	return r, errTooLarge
}

// readLine reads one line without its end; a line longer than the buffer is refused.
func readLine(br *bufio.Reader) (string, error) {
	b, err := br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", errTooLarge
	}
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func (r *request) requestLine(line string) error {
	parts := strings.Split(line, " ")
	if len(parts) != 3 {
		return errBadRequest
	}
	switch parts[2] {
	case "HTTP/1.1":
	case "HTTP/1.0":
		r.close = true
	default:
		return errBadRequest
	}
	path, query, _ := strings.Cut(parts[1], "?")
	if !safePath(path) {
		return errBadRequest
	}
	r.path = path
	var ok bool
	if r.query, ok = parseQuery(query); !ok {
		return errBadRequest
	}
	switch parts[0] {
	case "GET":
	case "HEAD":
		r.head = true
	case "POST":
		r.post = true
	default:
		return errMethod
	}
	return nil
}

// safePath: an absolute path of letters, digits and "/", ".", "-", "_"; no "//", no "..", and no
// segment that is "." (round 2, finding e: "/./speed" or "/speed/." names a page another way).
func safePath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "//") || strings.Contains(p, "..") {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "." {
			return false
		}
	}
	return wordBytes(p, "/.-_")
}

func wordBytes(s, extra string) bool {
	for _, c := range []byte(s) {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !letter && !strings.ContainsRune(extra, rune(c)) {
			return false
		}
	}
	return true
}

// parseQuery reads "name=value&name=value" of word characters (and "," in a value); a name
// given twice, an empty name or more than maxQueryParams parameters are refused.
func parseQuery(q string) (map[string]string, bool) {
	out := map[string]string{}
	if q == "" {
		return out, true
	}
	parts := strings.Split(q, "&")
	if len(parts) > maxQueryParams {
		return nil, false
	}
	for _, part := range parts {
		name, value, _ := strings.Cut(part, "=")
		if _, twice := out[name]; twice || name == "" || !wordBytes(name, "_") || !wordBytes(value, "_,") {
			return nil, false
		}
		out[name] = value
	}
	return out, true
}

func (r *request) header(line string) error {
	name, value, ok := strings.Cut(line, ":")
	if !ok || name == "" || strings.ContainsAny(name, " \t") {
		return errBadRequest
	}
	value = strings.TrimSpace(value)
	switch strings.ToLower(name) {
	case "host":
		if r.hostSeen { // round 2, finding d: two Host headers are refused (RFC 9112 3.2)
			return errBadRequest
		}
		r.host, r.hostSeen = value, true
	case "accept-encoding":
		r.gzip = acceptsGzip(value)
	case "if-none-match":
		r.noneMatch = value
	case "accept-language":
		r.acceptLang = value
	case "connection":
		if strings.EqualFold(value, "close") {
			r.close = true
		}
	case "transfer-encoding":
		return errBadRequest
	default:
		return r.loginHeader(strings.ToLower(name), value)
	}
	return nil
}

// loginHeader reads the headers of the login (package S-01r): the body's length and type, the
// Origin (once) and the session cookie.
func (r *request) loginHeader(name, value string) error {
	switch name {
	case "content-length":
		return r.contentLength(value)
	case "content-type":
		mediaType, _, _ := strings.Cut(value, ";")
		r.form = strings.EqualFold(strings.TrimSpace(mediaType), typeForm)
		r.octets = strings.EqualFold(strings.TrimSpace(mediaType), typeOctets)
	case "origin":
		if r.originSeen {
			return errBadRequest
		}
		r.origin, r.originSeen = value, true
	case "cookie":
		r.cookie(value)
	}
	return nil
}

// contentLength: 0 for GET and HEAD; for POST at most the route's limit, and 0 on a route that
// takes no body.
func (r *request) contentLength(value string) error {
	if !r.post {
		if value != "0" {
			return errBadRequest
		}
		return nil
	}
	if r.lengthSeen || value == "" {
		return errBadRequest // given twice, or empty
	}
	r.lengthSeen = true
	digits := maxLengthDigits
	if r.stream {
		digits = maxStreamDigits
	}
	if len(value) > digits {
		return errTooLarge
	}
	n := 0
	for _, c := range []byte(value) {
		if c < '0' || c > '9' {
			return errBadRequest
		}
		n = 10*n + int(c-'0')
	}
	switch {
	case n > 0 && r.limit == 0:
		return errBadRequest
	case n > r.limit:
		return errTooLarge
	}
	r.length = n
	return nil
}

// readBody reads a POST body of exactly Content-Length bytes (a streamed one is its route's).
func (r *request) readBody(br *bufio.Reader) error {
	if !r.post || r.length == 0 || r.stream {
		return nil
	}
	r.body = make([]byte, r.length)
	if _, err := io.ReadFull(br, r.body); err != nil {
		return errBadRequest
	}
	return nil
}

// cookie takes the session cookie from a Cookie header; a value that is not 64 lower-case hex
// digits is ignored, and a session cookie given twice (also in two headers) counts as none
// (a cookie set by a sibling name cannot shadow the real one).
func (r *request) cookie(value string) {
	for _, part := range strings.Split(value, ";") {
		name, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || name != CookieName {
			continue
		}
		r.cookies++
		r.token = v
	}
	if r.cookies != 1 || !sessionToken(r.token) {
		r.token = ""
	}
}

func sessionToken(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, c := range []byte(v) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func acceptsGzip(value string) bool {
	for _, part := range strings.Split(value, ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(coding), "gzip") && !strings.Contains(strings.ReplaceAll(params, " ", ""), "q=0") {
			return true
		}
	}
	return false
}

// hostOK: the Host header names an IP address (with or without a port) or localhost. A page of
// another site that points its own name at this box (DNS rebinding) sends that name here and is
// refused, so it cannot read the box's data through a visitor's browser.
func hostOK(host string) bool {
	if host == "" {
		return false
	}
	if ap, err := netip.ParseAddrPort(host); err == nil {
		return ap.Addr().IsValid()
	}
	name := host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		name = host[1 : len(host)-1]
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return true
	}
	if h, port, ok := strings.Cut(host, ":"); ok && wordBytes(port, "") {
		host = h
	}
	return host == "localhost"
}

// matchETag reports whether an If-None-Match value names the tag (strong comparison of the
// listed tags; "*" matches).
func matchETag(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		if p := strings.TrimSpace(part); p == etag || p == "*" {
			return true
		}
	}
	return false
}
