package host

import (
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
)

// proxyVars are the proxy variables the Go HTTP client and most tools read.
func proxyVars() []string {
	return []string{
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "FTP_PROXY",
		"http_proxy", "https_proxy", "no_proxy", "all_proxy", "ftp_proxy",
	}
}

// nmbPrefix starts every variable of the box and its tools.
const nmbPrefix = "NMB_"

// EnvSet is the environment a test hands to the code under test (5.2.5). Product code reads
// the environment only through the configuration loader, which takes a lookup function; a test
// passes EnvSet.Lookup, and a read of a name the test did not set fails the test.
type EnvSet struct {
	tb   testing.TB
	mu   sync.Mutex
	vals map[string]string
	read map[string]bool
}

// Env clears the process's NMB_* and proxy variables for the test (restored afterwards) and
// returns an empty EnvSet. It cannot be used in a parallel test (t.Setenv); that is reported as a
// test-bed error.
func Env(t testing.TB) *EnvSet {
	t.Helper()
	for _, k := range namesToClear() {
		if err := setenvChecked(t, k, ""); err != nil {
			t.Fatalf("host.Env: %v", err)
			break
		}
		_ = os.Unsetenv(k)
	}
	return &EnvSet{tb: t, vals: map[string]string{}, read: map[string]bool{}}
}

func namesToClear() []string {
	names := proxyVars()
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, nmbPrefix) && !isTestbedVar(k) {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	return names
}

// isTestbedVar keeps the test bed's own run variables (the tier list, the re-exec role), which
// the code under test never reads.
func isTestbedVar(k string) bool {
	return strings.HasPrefix(k, "NMB_TESTBED_")
}

// Set gives a name a value for the code under test.
func (e *EnvSet) Set(name, value string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.vals[name] = value
}

// Lookup is the lookup function for the code under test. A name the test did not set fails the
// test and is reported as unset.
func (e *EnvSet) Lookup(name string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.read[name] = true
	v, ok := e.vals[name]
	if !ok {
		e.tb.Errorf("host.Env: the code under test read %s, which the test did not set", name)
	}
	return v, ok
}

// Read lists the names the code under test looked up, sorted.
func (e *EnvSet) Read() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.read))
	for k := range e.read {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
