//go:build !router

package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Transport limits (brief S-13 8.1).
const (
	connectTimeout  = 10 * time.Second
	headerTimeout   = 60 * time.Second
	RequestTimeout  = 120 * time.Second
	expectWait      = 2 * time.Second
	expectFrom      = 64 << 10
	maxAnswer       = 1 << 20
	maxRetryAfter   = 24 * time.Hour
	userAgentPrefix = "NetworkMeasureBox/"
)

// Answer is what the collector said: the status, the answer's body (at most 1 MiB) and the
// Retry-After header's seconds (0: none).
type Answer struct {
	Status     int
	Body       []byte
	RetryAfter time.Duration
}

// Poster sends one body to the endpoint with the token. pin is "" (the certificate chain and
// name are verified against the roots) or the SHA-256 of the collector's certificate as 64
// lowercase hex digits (only that certificate is taken: a self-signed one works). Its error is
// never shown: the transport's error text may name the address.
type Poster func(ctx context.Context, endpoint, token, pin string, body []byte) (Answer, error)

// ErrPin means the collector showed a certificate other than the pinned one. Nothing was sent.
var ErrPin = errors.New("collector: the certificate does not match the pinned fingerprint")

// ErrUntrusted means the collector's certificate chain or name did not verify against the roots
// (no pin set: a self-signed collector needs its fingerprint). Nothing was sent.
var ErrUntrusted = errors.New("collector: the certificate is not trusted")

// NewHTTPS is the Poster over HTTPS: TLS 1.2 or newer, the chain and the name verified against
// roots (nil: the system's), no proxy from the environment, no redirect followed (the token is
// never sent to another place), Content-Length always, Expect: 100-continue on bodies over
// 64 KiB, keep-alive off. version is the build's for the User-Agent.
func NewHTTPS(roots *x509.CertPool, version string) Poster {
	verified := client(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots})
	agent := userAgentPrefix + version + " (collector)"
	return func(ctx context.Context, endpoint, token, pin string, body []byte) (Answer, error) {
		c := verified
		if pin != "" {
			if !ValidFingerprint(pin) {
				return Answer{}, ErrPin // never a fall back to no check
			}
			c = client(pinned(NormalFingerprint(pin)))
		}
		return send(ctx, c, agent, endpoint, token, body)
	}
}

// pinned takes exactly the certificate whose SHA-256 is pin. The chain and name check is
// replaced by this stronger one, never left out: VerifyConnection runs on every handshake.
func pinned(pin string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // #nosec G402 -- replaced by the pin check in VerifyConnection
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return ErrPin
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(pin)) != 1 {
				return ErrPin
			}
			return nil
		},
	}
}

func client(tlsConf *tls.Config) *http.Client {
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: connectTimeout}).DialContext,
		TLSClientConfig:       tlsConf,
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: headerTimeout,
		ExpectContinueTimeout: expectWait,
		DisableKeepAlives:     true,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func send(ctx context.Context, c *http.Client, agent, endpoint, token string, body []byte) (Answer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil || req.URL.Scheme != "https" {
		return Answer{}, errors.New("collector: refused address")
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", agent)
	if len(body) > expectFrom {
		req.Header.Set("Expect", "100-continue")
	}
	resp, err := c.Do(req)
	if err != nil {
		if errors.Is(err, ErrPin) {
			return Answer{}, ErrPin
		}
		if untrusted(err) {
			return Answer{}, ErrUntrusted
		}
		return Answer{}, errors.New("collector: unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	ans, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || len(ans) > maxAnswer {
		return Answer{Status: resp.StatusCode}, errors.New("collector: answer not read")
	}
	return Answer{Status: resp.StatusCode, Body: ans, RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}, nil
}

// untrusted reports a certificate the roots or the name check refused.
func untrusted(err error) bool {
	var ve *tls.CertificateVerificationError
	var ua x509.UnknownAuthorityError
	var he x509.HostnameError
	var ci x509.CertificateInvalidError
	return errors.As(err, &ve) || errors.As(err, &ua) || errors.As(err, &he) || errors.As(err, &ci)
}

// retryAfter reads delay-seconds (an HTTP date is not taken: the box's clock may be off), at most
// a day.
func retryAfter(v string) time.Duration {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	if n >= int64(maxRetryAfter/time.Second) {
		return maxRetryAfter
	}
	return time.Duration(n) * time.Second
}
