package upnpwan

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

// Network limits.
const (
	ssdpAddr       = "239.255.255.250:1900"
	requestTimeout = 2 * time.Second
	maxReplies     = 32
)

// Discover sends one SSDP search on the LAN and answers the counters' control URL of the
// gateway; ctx must carry a deadline (the search waits for it). A gateway that is not a private
// or link-local address is refused: the search is for the LAN only.
func Discover(ctx context.Context, gateway netip.Addr) (*url.URL, error) {
	gateway = gateway.Unmap()
	if !gateway.Is4() || !(gateway.IsPrivate() || gateway.IsLinkLocalUnicast()) {
		return nil, ErrRefused
	}
	dl, ok := ctx.Deadline()
	if !ok {
		return nil, errors.New("upnpwan: no deadline")
	}
	var lc net.ListenConfig
	pc, err := lc.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return nil, err
	}
	defer func() { _ = pc.Close() }()
	dst, err := net.ResolveUDPAddr("udp4", ssdpAddr)
	if err != nil {
		return nil, err
	}
	msg := "M-SEARCH * HTTP/1.1\r\nHOST: " + ssdpAddr + "\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: " + Service + "\r\n\r\n"
	if _, err := pc.WriteTo([]byte(msg), dst); err != nil {
		return nil, err
	}
	if err := pc.SetReadDeadline(dl); err != nil {
		return nil, err
	}
	buf := make([]byte, MaxSSDP+1)
	for i := 0; i < maxReplies; i++ {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return nil, ErrRefused
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok || ua.AddrPort().Addr().Unmap() != gateway { // only the gateway may describe the WAN
			continue
		}
		loc, err := Location(buf[:n], gateway)
		if err != nil {
			continue
		}
		desc, err := get(ctx, http.MethodGet, loc, nil, "")
		if err != nil {
			return nil, err
		}
		return ControlURL(loc, desc)
	}
	return nil, ErrRefused
}

// Counters reads the received and sent WAN bytes from the control URL (from Discover).
func Counters(ctx context.Context, control *url.URL) (rx, tx uint64, err error) {
	if rx, err = soap(ctx, control, "GetTotalBytesReceived"); err != nil {
		return 0, 0, err
	}
	tx, err = soap(ctx, control, "GetTotalBytesSent")
	return rx, tx, err
}

func soap(ctx context.Context, control *url.URL, action string) (uint64, error) {
	body := `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` +
		`<u:` + action + ` xmlns:u="` + Service + `"/></s:Body></s:Envelope>`
	b, err := get(ctx, http.MethodPost, control, []byte(body), `"`+Service+`#`+action+`"`)
	if err != nil {
		return 0, err
	}
	return Counter(b, action)
}

// client follows no redirect and takes no proxy.
var client = &http.Client{
	Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: requestTimeout,
		DialContext: (&net.Dialer{Timeout: requestTimeout}).DialContext},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       requestTimeout,
}

// get makes one bounded request; only 200 with at most MaxXML bytes is taken.
func get(ctx context.Context, method string, u *url.URL, body []byte, action string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, ErrRefused
	}
	if body != nil {
		req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
		req.Header.Set("SOAPAction", action)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrRefused
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxXML+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(b) > MaxXML {
		return nil, ErrRefused
	}
	return b, nil
}
