package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/smtp"
	"strconv"
	"time"
)

// ImplicitPort is the port of implicit TLS (RFC 8314); every other port uses STARTTLS.
const ImplicitPort = 465

// Timeout bounds one whole send.
const Timeout = 60 * time.Second

// Server is where and how a message is sent.
type Server struct {
	Host string
	Port int
	User string
	// Password is the login's secret; the caller wipes it after the send.
	Password []byte
	// Roots are the trusted roots; nil means the system's.
	Roots *x509.CertPool
	// Dial opens the TCP connection (net.Dialer's DialContext when nil).
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Errors of a send, each a reason the page names.
var (
	ErrNoTLS   = errors.New("mail: the server offers no STARTTLS")
	ErrConnect = errors.New("mail: the mail server cannot be reached")
	ErrTLS     = errors.New("mail: the TLS handshake or the certificate check failed")
	ErrAuth    = errors.New("mail: the mail server refused the login")
	ErrRefused = errors.New("mail: the mail server refused the message")
	ErrPort    = errors.New("mail: not a port")
)

// Send delivers raw (made by Build) from from to every address of to.
func Send(ctx context.Context, s Server, from string, to []string, raw []byte) error {
	if err := CheckHost(s.Host); err != nil {
		return err
	}
	if s.Port < 1 || s.Port > 65535 {
		return ErrPort
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	dial := s.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(s.Host, strconv.Itoa(s.Port)))
	if err != nil {
		return ErrConnect
	}
	defer func() { _ = conn.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	cfg := &tls.Config{ServerName: s.Host, RootCAs: s.Roots, MinVersion: tls.VersionTLS12}
	c, err := open(conn, s, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if err := login(c, s); err != nil {
		return err
	}
	if err := deliver(c, from, to, raw); err != nil {
		return err
	}
	_ = c.Quit()
	return nil
}

// open is the SMTP session over TLS: implicit on ImplicitPort, else STARTTLS, which the server
// must offer (no plain session goes on).
func open(conn net.Conn, s Server, cfg *tls.Config) (*smtp.Client, error) {
	if s.Port == ImplicitPort {
		tc := tls.Client(conn, cfg)
		if err := tc.Handshake(); err != nil {
			return nil, ErrTLS
		}
		c, err := smtp.NewClient(tc, s.Host)
		if err != nil {
			return nil, ErrConnect
		}
		return c, nil
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return nil, ErrConnect
	}
	if err := c.Hello("nmb.invalid"); err != nil {
		_ = c.Close()
		return nil, ErrConnect
	}
	if ok, _ := c.Extension("STARTTLS"); !ok {
		_ = c.Close()
		return nil, ErrNoTLS
	}
	if err := c.StartTLS(cfg); err != nil {
		_ = c.Close()
		return nil, ErrTLS
	}
	return c, nil
}

// login logs in with AUTH PLAIN when a user is set; the session is TLS by now (open), and
// net/smtp's PlainAuth refuses a session without it as well.
func login(c *smtp.Client, s Server) error {
	if _, ok := c.TLSConnectionState(); !ok {
		return ErrNoTLS
	}
	if s.User == "" {
		return nil
	}
	if ok, _ := c.Extension("AUTH"); !ok {
		return ErrAuth
	}
	if err := c.Auth(smtp.PlainAuth("", s.User, string(s.Password), s.Host)); err != nil {
		return ErrAuth
	}
	return nil
}

func deliver(c *smtp.Client, from string, to []string, raw []byte) error {
	if err := c.Mail(from); err != nil {
		return ErrRefused
	}
	for _, a := range to {
		if err := c.Rcpt(a); err != nil {
			return ErrRefused
		}
	}
	w, err := c.Data()
	if err != nil {
		return ErrRefused
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return ErrRefused
	}
	if err := w.Close(); err != nil {
		return ErrRefused
	}
	return nil
}
