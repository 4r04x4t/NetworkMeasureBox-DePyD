// Command lsfake is a test helper of package P-10a-1, never packaged: a made-up LibreSpeed
// backend with its server list over HTTPS, and a name server that knows only its names. It is
// the partner of nmbd's foreground LibreSpeed run (package M-17) when that run is traced for
// the seccomp allow lists (tools/general/seccomp-workload.sh, mode direct), inside a private
// network namespace: no packet leaves the machine and no real server is asked.
//
//	lsfake --addr ADDR --ca FILE
//
// It listens on ADDR:443 (HTTPS; a certificate for its two names, signed by a certificate
// authority it makes at the start and writes to FILE) and on 127.0.0.1:53 (UDP), prints
// "lsfake: ready" and serves until SIGTERM or SIGINT:
//
//	https://list.nmb-trace.example/servers.php          the list: one server, the name below
//	https://speed.nmb-trace.example/backend/garbage.php  ckSize MiB of bytes (at most 100)
//	https://speed.nmb-trace.example/backend/empty.php    reads the body, answers nothing
//	https://speed.nmb-trace.example/backend/getIP.php    a documentation address
//
// The name server answers an A question for one of the two names with ADDR and every other
// question with no record. The keys exist in this process only.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nmb/internal/clock"
)

const (
	listName  = "list.nmb-trace.example"
	speedName = "speed.nmb-trace.example"
	dnsAddr   = "127.0.0.1:53"
	httpsPort = "443"
	exitUsage = 2
	// maxChunks bounds one garbage.php answer (the engine asks for 100).
	maxChunks = 100
	chunkSize = 1 << 20
	// certLife is how long the made-up certificates are valid: the length of a test, with room.
	certLife    = time.Hour
	readTimeout = 30 * time.Second
	caFileMode  = 0o644
	serverList  = `[{"id": 1, "name": "nmb trace", "server": "https://` + speedName + `/backend", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "nmb"}]`
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lsfake", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addrText := fs.String("addr", "", "the address the names resolve to and the HTTPS server listens on")
	caPath := fs.String("ca", "", "the file the certificate authority is written to (an absolute path)")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return exitUsage
	}
	addr, err := netip.ParseAddr(*addrText)
	if err != nil || !addr.Is4() || !filepath.IsAbs(*caPath) {
		_, _ = io.WriteString(stderr, "lsfake: test helper of P-10a-1, never packaged; usage: lsfake --addr IPV4 --ca FILE\n")
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := serve(ctx, addr, *caPath, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "lsfake: %v\n", err)
		return 1
	}
	return 0
}

// serve runs the two servers until ctx ends.
func serve(ctx context.Context, addr netip.Addr, caPath string, stdout io.Writer) error {
	cert, caPEM, err := makeCerts(clock.New(nil, nil).Wall())
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Clean(caPath), caPEM, caFileMode); err != nil { // #nosec G306 G703 -- a public certificate, at the path the caller gave
		return err
	}
	var lc net.ListenConfig
	dns, err := lc.ListenPacket(ctx, "udp4", dnsAddr)
	if err != nil {
		return err
	}
	defer func() { _ = dns.Close() }()
	ln, err := lc.Listen(ctx, "tcp4", net.JoinHostPort(addr.String(), httpsPort))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: routes(), ReadHeaderTimeout: readTimeout,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}
	go serveDNS(dns, addr)
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	_, _ = io.WriteString(stdout, "lsfake: ready\n")
	<-ctx.Done()
	return srv.Close()
}

// routes is the backend's table.
func routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/servers.php", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, serverList)
	})
	mux.HandleFunc("/backend/garbage.php", garbage)
	mux.HandleFunc("/backend/empty.php", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Length", "0")
	})
	mux.HandleFunc("/backend/getIP.php", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"processedString":"192.0.2.7 - Example ISP","rawIspInfo":""}`)
	})
	return mux
}

// garbage writes ckSize chunks of one MiB (1 when the value is missing or outside 1..100).
func garbage(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.URL.Query().Get("ckSize"))
	if err != nil || n < 1 || n > maxChunks {
		n = 1
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	chunk := make([]byte, chunkSize)
	for i := 0; i < n; i++ {
		if _, err := w.Write(chunk); err != nil {
			return
		}
	}
}

// serveDNS answers every datagram until the socket is closed.
func serveDNS(c net.PacketConn, addr netip.Addr) {
	buf := make([]byte, maxQuery)
	for {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			return
		}
		if ans := answer(buf[:n], addr); ans != nil {
			_, _ = c.WriteTo(ans, from)
		}
	}
}

// DNS message constants (RFC 1035 4.1).
const (
	maxQuery   = 512
	headerLen  = 12
	typeA      = 1
	classIN    = 1
	flagsReply = 0x8180 // QR, RD, RA; RCODE 0
	answerTTL  = 60
	maxLabel   = 63
)

// answer builds the reply to one query: the question copied, and one A record when the
// question asks for the A record of one of the two names. A message that is not one well-formed
// question gets no reply.
func answer(q []byte, addr netip.Addr) []byte {
	name, end, ok := question(q)
	if !ok {
		return nil
	}
	qtype := uint16(q[end])<<8 | uint16(q[end+1])
	qclass := uint16(q[end+2])<<8 | uint16(q[end+3])
	out := append([]byte{}, q[:end+4]...)
	out[2], out[3] = flagsReply>>8, flagsReply&0xff
	out[4], out[5] = 0, 1 // one question
	for i := 6; i < headerLen; i++ {
		out[i] = 0
	}
	if qtype != typeA || qclass != classIN || (name != listName && name != speedName) {
		return out
	}
	out[7] = 1                                                                         // one answer
	out = append(out, 0xc0, headerLen, 0, typeA, 0, classIN, 0, 0, 0, answerTTL, 0, 4) // a pointer to the question's name
	a := addr.As4()
	return append(out, a[:]...)
}

// question reads the one question of a query: its name in lower case without the last dot,
// and the offset after the name. No compression is accepted in a question.
func question(q []byte) (name string, end int, ok bool) {
	if len(q) < headerLen+5 || len(q) > maxQuery || q[2]&0x80 != 0 || q[4] != 0 || q[5] != 1 {
		return "", 0, false
	}
	var labels []string
	i := headerLen
	for {
		label, next, ok := readLabel(q, i)
		if !ok {
			return "", 0, false
		}
		i = next
		if label == "" {
			break
		}
		labels = append(labels, label)
	}
	if i+4 > len(q) {
		return "", 0, false
	}
	return strings.Join(labels, "."), i, true
}

// readLabel reads the label at q[i]: its text in lower case and the offset after it. The empty
// label ends a name. A length byte above 63 (a compression pointer among them) is refused.
func readLabel(q []byte, i int) (label string, next int, ok bool) {
	if i >= len(q) {
		return "", 0, false
	}
	l := int(q[i])
	i++
	if l > maxLabel || i+l > len(q) {
		return "", 0, false
	}
	return strings.ToLower(string(q[i : i+l])), i + l, true
}

// makeCerts makes a certificate authority and a server certificate for the two names, valid
// from a minute before now for certLife.
func makeCerts(now time.Time) (tls.Certificate, []byte, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "nmb trace CA"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(certLife), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: speedName},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(certLife), DNSNames: []string{listName, speedName},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	if len(der) == 0 {
		return tls.Certificate{}, nil, errors.New("empty certificate")
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, caPEM, nil
}
