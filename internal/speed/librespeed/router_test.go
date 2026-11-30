//go:build router

package librespeed

import "testing"

// M17-R15: the router build has no TLS: only declared plain-HTTP servers are candidates. The
// gate also checks that crypto/tls is not linked (go list -tags router -deps).
func TestRouterBuildNoTLS(t *testing.T) {
	e := &Engine{cfg: DefaultConfig()}
	if _, ok := e.scheme(Server{HTTPS: true}); ok || tlsAvailable {
		t.Fatal("https-only server usable without TLS")
	}
	if https, ok := e.scheme(Server{HTTPS: true, HTTPOK: true}); https || !ok {
		t.Fatal("declared plain-HTTP server not used")
	}
}
