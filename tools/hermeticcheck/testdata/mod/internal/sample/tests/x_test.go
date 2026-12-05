package tests

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec" // want:exec
	"syscall"
	"testing"
	"time"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestClock(t *testing.T) {
	_ = time.Now()                                           // want:realclock
	_ = time.Since(time.Time{})                              // want:realclock
	_, _ = context.WithDeadline(context.TODO(), time.Time{}) // want:realclock
	_ = time.Duration(5) * time.Second
}

func TestPaths(t *testing.T) {
	_ = "/proc/net/dev"     // want:abspath
	_ = "/tmp"              // want:abspath
	_ = "/sys/class/net"    // want:abspath
	_ = "/run/nmb/ctl.sock" // want:abspath
	_ = "/etc/nmb/nmb.conf" // want:abspath
	_ = "/var/lib/nmb"      // want:abspath
	_ = "/dev/watchdog"     // want:abspath
	_ = "/dev/null"
	_ = "/procfs"
	_ = "/system"
	_ = "relative/proc"
}

func TestDial(t *testing.T) {
	_, _ = net.Dial("tcp", "203.0.113.5:80")
	_, _ = net.Dial("tcp", "10.1.2.3:80") // want:dial,literal
	_, _ = net.Listen("tcp", "127.0.0.1:0")
	_, _ = http.Get("http://www.example.org/") // want:dial,literal
	_, _ = http.Get("http://box.example.invalid/")
	_, _ = http.Get("http://isp.example.test:8080/x")
	var d net.Dialer
	_, _ = d.DialContext(context.TODO(), "tcp", ":80") // want:dial
	var seam struct {
		Dial func(context.Context, string, string) (net.Conn, error)
	}
	_, _ = seam.Dial(context.TODO(), "tcp", "192.0.2.20:443")
	_, _ = seam.Dial(context.TODO(), "tcp", "10.1.2.3:443") // want:dial,literal
	_, _ = http.NewRequest("GET", "/api/status", nil)
	_ = exec.Command("ip")
}

func TestReachesTheInternet(t *testing.T) {
	_, _ = http.DefaultClient.Get("https://api.ipify.org/?format=json") // want:dial,literal
	req, _ := http.NewRequest("GET", "https://ipinfo.io/json", nil)     // want:dial,literal
	_, _ = http.DefaultClient.Do(req)
	_, _ = net.LookupHost("www.google.com")                             // want:dial,literal
	_, _ = net.DefaultResolver.LookupHost(context.TODO(), "dns.google") // want:dial,literal
	_, _ = net.LookupHost("box.test")
	h := http.Header{}
	_ = h.Get("Content-Type")
}

func TestHostLiterals(t *testing.T) {
	_ = "fetch from speedtest.net, then upload" // want:literal
	_ = "smtp.gmail.com:587"                    // want:literal
	_ = "mail.example.com:587"                  // want:literal
	_ = "wss://stream.example.com/x"            // want:literal
	_ = "user data at isp.example.com and box.example.org"
	_ = "python.db.live and nmb.conf and os.Getenv and golang.org/x/sys"
	_ = "http://[2001:db8::1]:80/ and http://localhost:8080/"
}

func TestEnv(t *testing.T) {
	_ = os.Getenv("HOME")       // want:getenv
	_ = os.Environ()            // want:getenv
	_ = os.ExpandEnv("$HOME/x") // want:getenv
	_ = syscall.Environ()       // want:getenv
	_ = os.Expand("$x", func(string) string { return "" })
	t.Setenv("NMB_X", "1")
}

func TestSkips(t *testing.T) {
	t.Skip("no reason") // want:bareskip
}

func TestSkipThroughValue(t *testing.T) {
	skip := t.Skip // want:bareskip
	skip("hidden")
}

func TestNeeds(t *testing.T) {
	tier.Need(t, tier.Unit)
	t.Skip("after Need")
}

func TestLiterals(t *testing.T) {
	_ = "06:16:3e:00:00:01" // want:literal
	_ = "02:00:00:01:02:03"
	_ = "192.0.2.10 and 2001:db8::1 and ::1"
	_ = "version 6.12.107 and 1.47.2"
	_ = "fd12:3456::1" // want:literal
}
