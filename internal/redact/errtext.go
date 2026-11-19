package redact

import (
	"errors"
	"net/url"
	"strings"
)

// Scrubbing is what ErrText and Masker need: a *Scrubber or a *Live.
type Scrubbing interface {
	Scrub(dst, src []byte) []byte
}

// ErrText is the text of an error for a log line (5.6): a *url.Error keeps its Op and inner
// error and its URL becomes scheme and host only; the result goes through the scrubber. Every
// package logs outside call errors with it, never with err.Error().
func ErrText(err error, s Scrubbing) string {
	if err == nil {
		return ""
	}
	return string(s.Scrub(nil, []byte(errText(err))))
}

func errText(err error) string {
	var ue *url.Error
	if direct, ok := err.(*url.Error); ok { // only the top error is rebuilt
		return direct.Op + " " + shortURL(direct.URL) + ": " + errText(direct.Err)
	}
	text := err.Error()
	if errors.As(err, &ue) && ue.URL != "" {
		text = strings.ReplaceAll(text, ue.URL, shortURL(ue.URL))
	}
	return text
}

// shortURL is scheme://host/... of a URL; an unreadable URL becomes the secret marker.
func shortURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return KindSecret.Marker()
	}
	return u.Scheme + "://" + u.Host + "/..."
}
