//go:build !router

package cloudflare

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"nmb/internal/speed/plainhttp"
)

// Head bounds (brief 10: a head of at most 16 KiB).
const (
	maxLine   = 2048
	maxLines  = 64
	maxHead   = 16 << 10
	maxLength = 1 << 31
)

var errHead = errors.New("cloudflare: response head refused")

// wanted are the header names the engine keeps (lower case); every other header is ignored.
var wanted = map[string]bool{
	"content-length": true, "transfer-encoding": true, "connection": true, "retry-after": true,
	"cf-mitigated": true, "colo": true, "cf-meta-colo": true, "cf-meta-ip": true, "asn": true,
	"cf-meta-asn": true, "city": true, "cf-meta-city": true, "country": true, "cf-meta-country": true,
	"cf-ray": true, "server-timing": true,
}

// head is one response head: the framing plainhttp's body reader needs and the kept fields.
type head struct {
	ph     plainhttp.Head
	fields map[string]string // lower-case name -> first value
	// timing collects every server-timing value (the header may repeat).
	timing []string
}

// readHead reads one bounded response head.
func readHead(br *bufio.Reader) (head, error) {
	h := head{ph: plainhttp.Head{ContentLength: -1, RetryAfter: -1}, fields: map[string]string{}}
	first, err := readLine(br)
	if err != nil {
		return h, err
	}
	if h.ph.Status, err = status(first); err != nil {
		return h, err
	}
	total := len(first)
	for i := 0; ; i++ {
		l, err := readLine(br)
		if err != nil {
			return h, err
		}
		total += len(l)
		if len(l) == 0 {
			break
		}
		if i >= maxLines || total > maxHead {
			return h, fmt.Errorf("%w: head too large", errHead)
		}
		if err := h.field(l); err != nil {
			return h, err
		}
	}
	return h, h.framing()
}

func readLine(br *bufio.Reader) (string, error) {
	b, err := br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) || len(b) > maxLine+2 {
		return "", fmt.Errorf("%w: line too long", errHead)
	}
	if err != nil {
		return "", err
	}
	return string(bytes.TrimSuffix(b[:len(b)-1], []byte{'\r'})), nil
}

func status(l string) (int, error) {
	f := strings.SplitN(l, " ", 3)
	if len(f) < 2 || f[0] != "HTTP/1.1" && f[0] != "HTTP/1.0" || len(f[1]) != 3 {
		return 0, fmt.Errorf("%w: status line", errHead)
	}
	n, err := strconv.Atoi(f[1])
	if err != nil || n < 100 || n > 599 {
		return 0, fmt.Errorf("%w: status", errHead)
	}
	return n, nil
}

func (h *head) field(l string) error {
	name, value, ok := strings.Cut(l, ":")
	if !ok || name == "" || strings.ContainsAny(name, " \t") {
		return fmt.Errorf("%w: header line", errHead)
	}
	name, value = strings.ToLower(name), strings.TrimSpace(value)
	if !wanted[name] {
		return nil
	}
	if name == "server-timing" {
		if len(h.timing) < maxLines {
			h.timing = append(h.timing, value)
		}
		return nil
	}
	if _, dup := h.fields[name]; !dup {
		h.fields[name] = value
	} else if name == "content-length" && h.fields[name] != value {
		return fmt.Errorf("%w: two lengths", errHead)
	}
	return nil
}

// framing sets the body framing; a length and chunked together are refused (smuggling form).
func (h *head) framing() error {
	if te, ok := h.fields["transfer-encoding"]; ok {
		if !strings.EqualFold(te, "chunked") {
			return fmt.Errorf("%w: transfer coding", errHead)
		}
		h.ph.Chunked = true
	}
	if cl, ok := h.fields["content-length"]; ok {
		n, err := strconv.ParseInt(cl, 10, 64)
		if err != nil || n < 0 || n > maxLength || h.ph.Chunked {
			return fmt.Errorf("%w: content length", errHead)
		}
		h.ph.ContentLength = n
	}
	h.ph.Close = strings.EqualFold(h.fields["connection"], "close")
	return nil
}

// refusal says whether the answer is the service's refusal: 429, 403, or cf-mitigated:
// challenge on any status (brief 4.5, M06-R4).
func (h head) refusal() bool {
	return h.ph.Status == 429 || h.ph.Status == 403 || strings.EqualFold(h.fields["cf-mitigated"], "challenge")
}

// maxRetryAfter bounds Retry-After (brief 4.5: at most 86400 s).
const maxRetryAfter = 86400 * time.Second

// retryAfter parses Retry-After: delta seconds or an HTTP date against now; absent, invalid or
// past: 0 (none given). Bounded to a day.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 64 {
		return 0
	}
	var d time.Duration
	if n, err := strconv.ParseUint(v, 10, 32); err == nil {
		d = time.Duration(n) * time.Second
	} else if t, err := time.Parse(time.RFC1123, v); err == nil && strings.HasSuffix(v, "GMT") {
		d = t.Sub(now)
	}
	return min(max(d, 0), maxRetryAfter)
}
