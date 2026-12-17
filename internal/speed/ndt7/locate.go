//go:build !router

package ndt7

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const (
	// DefaultLocateURL is M-Lab's Locate v2 endpoint for NDT7.
	DefaultLocateURL = "https://locate.measurementlab.net/v2/nearest/ndt/ndt7"
	urlDownKey       = "wss:///ndt/v7/download"
	urlUpKey         = "wss:///ndt/v7/upload"
	urlDownWSKey     = "ws:///ndt/v7/download"
	urlUpWSKey       = "ws:///ndt/v7/upload"
	maxLocateBytes   = 256 << 10
)

type target struct {
	Machine  string
	Location string
	DownURL  string
	UpURL    string
}

type locateResp struct {
	Results []struct {
		Machine  string `json:"machine"`
		Location struct {
			City    string `json:"city"`
			Country string `json:"country"`
		} `json:"location"`
		URLs map[string]string `json:"urls"`
	} `json:"results"`
}

func locate(ctx context.Context, rawURL, ua string, dial func(context.Context, string, string) (net.Conn, error), tlsCfg *tls.Config) (target, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return target{}, err
	}
	cl := &http.Client{
		Transport: &http.Transport{
			DialContext: func(c context.Context, network, addr string) (net.Conn, error) {
				return dial(c, network, addr)
			},
			TLSClientConfig: tlsCfg,
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return target{}, err
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return target{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return target{}, fmt.Errorf("locate status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxLocateBytes))
	if err != nil {
		return target{}, err
	}
	return parseLocate(b)
}

func parseLocate(b []byte) (target, error) {
	var r locateResp
	if err := json.Unmarshal(b, &r); err != nil {
		return target{}, err
	}
	for _, res := range r.Results {
		down := pickURL(res.URLs, urlDownKey, urlDownWSKey)
		up := pickURL(res.URLs, urlUpKey, urlUpWSKey)
		if down == "" || up == "" {
			continue
		}
		loc := strings.Trim(strings.TrimSpace(res.Location.City+", "+res.Location.Country), ", ")
		return target{Machine: res.Machine, Location: loc, DownURL: down, UpURL: up}, nil
	}
	return target{}, errors.New("locate: no ndt7 server with download and upload urls")
}

func pickURL(urls map[string]string, primary, fallback string) string {
	if u := urls[primary]; u != "" {
		return u
	}
	return urls[fallback]
}
