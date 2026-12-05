package plainhttp

import (
	"io"
	"strconv"
	"strings"
)

// Request is one request: method, Host, the request target (path and query) and, for a body,
// its length (0: no body). The fixed header set is the brief's (M-17 3.1).
type Request struct {
	Method        string
	Host          string // host[:port] as sent in Host
	Target        string // "/path?query"
	UserAgent     string
	ContentLength int64
	ContentType   string
	// Referer and Origin are sent only when set (Cloudflare's engine only: owner, 2026-12-05,
	// which supersedes M06-R8 for that engine; every other engine leaves them empty).
	Referer, Origin string
}

// maxField bounds a host, target or type field.
const maxField = 2048

// WriteRequest writes r's head. Every field is checked: no control byte, no space in the target,
// so a value from a server list cannot add a header or a request (CR/LF injection).
func WriteRequest(w io.Writer, r Request) error {
	if r.Method != "GET" && r.Method != "POST" {
		return protoErr("method not allowed")
	}
	if !token(r.Host) || !strings.HasPrefix(r.Target, "/") || !token(r.Target) ||
		!printable(r.UserAgent) || (r.ContentType != "" && !token(r.ContentType)) ||
		(r.Referer != "" && !token(r.Referer)) || (r.Origin != "" && !token(r.Origin)) {
		return protoErr("request field not allowed")
	}
	var b strings.Builder
	b.WriteString(r.Method + " " + r.Target + " HTTP/1.1\r\nHost: " + r.Host + "\r\n")
	b.WriteString("User-Agent: " + r.UserAgent + "\r\nAccept: */*\r\nAccept-Encoding: identity\r\n")
	b.WriteString("Connection: keep-alive\r\n")
	if r.Referer != "" {
		b.WriteString("Referer: " + r.Referer + "\r\n")
	}
	if r.Origin != "" {
		b.WriteString("Origin: " + r.Origin + "\r\n")
	}
	if r.ContentLength > 0 {
		if r.ContentType != "" {
			b.WriteString("Content-Type: " + r.ContentType + "\r\n")
		}
		b.WriteString("Content-Length: " + strconv.FormatInt(r.ContentLength, 10) + "\r\n")
	}
	b.WriteString("\r\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// token says whether s is non-empty visible ASCII without space, at most maxField bytes.
func token(s string) bool {
	if s == "" || len(s) > maxField {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}
