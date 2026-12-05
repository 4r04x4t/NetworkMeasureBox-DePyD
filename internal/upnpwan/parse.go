// Package upnpwan reads the gateway's WAN byte counters over UPnP IGD (package GAPS-4 item 5;
// Python's netd/upnp_wan.py): an SSDP search on the LAN for WANCommonInterfaceConfig, the
// gateway's device description, then two SOAP calls (GetTotalBytesReceived, GetTotalBytesSent).
// The counters show traffic of other LAN devices during a speed test (cross traffic) when the
// box is not inline. Only the default gateway is believed: a reply from any other address, a
// description or control URL on another host, a document with a DTD, one over the size limit
// or nested too deep is refused. Nothing is ever sent to the gateway but the two reads.
package upnpwan

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Service is the UPnP service whose counters are read.
const Service = "urn:schemas-upnp-org:service:WANCommonInterfaceConfig:1"

// Bounds of the documents.
const (
	MaxXML    = 256 << 10
	MaxSSDP   = 4 << 10
	maxDepth  = 16
	maxTokens = 20000
	maxText   = 1024
)

// ErrRefused is any refused answer; the reason is never shown to a person (it may echo the
// gateway's bytes).
var ErrRefused = errors.New("upnpwan: answer refused")

// Location is the description URL of an SSDP answer from gateway: an http URL on the gateway's
// own address. Anything else is refused.
func Location(resp []byte, gateway netip.Addr) (*url.URL, error) {
	if len(resp) > MaxSSDP {
		return nil, ErrRefused
	}
	r, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(resp)), nil)
	if err != nil || r.StatusCode != http.StatusOK {
		return nil, ErrRefused
	}
	_ = r.Body.Close()
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("ST")), Service) {
		return nil, ErrRefused
	}
	u, err := url.Parse(strings.TrimSpace(r.Header.Get("Location")))
	if err != nil || !onGateway(u, gateway) {
		return nil, ErrRefused
	}
	return u, nil
}

// onGateway: an http URL whose host is gateway's literal address, no user info.
func onGateway(u *url.URL, gateway netip.Addr) bool {
	if u.Scheme != "http" || u.User != nil || u.Opaque != "" {
		return false
	}
	a, err := netip.ParseAddr(u.Hostname())
	if err != nil || a.Unmap() != gateway.Unmap() {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

// walk reads doc token by token within the bounds and calls f on every element's local name
// and its direct text.
func walk(doc []byte, f func(path []string, text string)) error {
	if len(doc) > MaxXML || bytes.Contains(bytes.ToUpper(doc), []byte("<!DOCTYPE")) || bytes.Contains(doc, []byte("<!ENTITY")) {
		return ErrRefused
	}
	d := xml.NewDecoder(bytes.NewReader(doc))
	d.Strict = true
	var path []string
	var text strings.Builder
	for n := 0; ; n++ {
		if n > maxTokens {
			return ErrRefused
		}
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			if len(path) != 0 {
				return ErrRefused
			}
			return nil
		}
		if err != nil {
			return ErrRefused
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if len(path) >= maxDepth {
				return ErrRefused
			}
			path = append(path, t.Name.Local)
			text.Reset()
		case xml.CharData:
			if text.Len()+len(t) > maxText {
				return ErrRefused
			}
			text.Write(t)
		case xml.EndElement:
			f(path, strings.TrimSpace(text.String()))
			path = path[:len(path)-1]
			text.Reset()
		case xml.Directive:
			return ErrRefused
		}
	}
}

// ControlURL is the counters' control URL in the device description fetched from location; it
// must be on the same host and port as location.
func ControlURL(location *url.URL, desc []byte) (*url.URL, error) {
	var typ, ctl string
	var found string
	err := walk(desc, func(path []string, text string) {
		switch path[len(path)-1] {
		case "serviceType":
			typ = text
		case "controlURL":
			ctl = text
		case "service":
			if found == "" && typ == Service && ctl != "" {
				found = ctl
			}
			typ, ctl = "", ""
		}
	})
	if err != nil || found == "" {
		return nil, ErrRefused
	}
	rel, err := url.Parse(found)
	if err != nil {
		return nil, ErrRefused
	}
	u := location.ResolveReference(rel)
	if u.Scheme != "http" || u.Host != location.Host || u.User != nil {
		return nil, ErrRefused
	}
	u.Fragment = ""
	return u, nil
}

// Counter is the NewTotalBytes* value of a SOAP answer of action (GetTotalBytesReceived or
// GetTotalBytesSent).
func Counter(body []byte, action string) (uint64, error) {
	want := "NewTotalBytes" + strings.TrimPrefix(action, "GetTotalBytes")
	var v uint64
	seen := false
	err := walk(body, func(path []string, text string) {
		if seen || path[len(path)-1] != want {
			return
		}
		n, err := strconv.ParseUint(text, 10, 64)
		if err == nil {
			v, seen = n, true
		}
	})
	if err != nil || !seen {
		return 0, ErrRefused
	}
	return v, nil
}
