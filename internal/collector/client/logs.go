//go:build !router

package client

import (
	"context"
	"strings"

	"nmb/internal/collector/wire"
	"nmb/internal/obs/remote"
)

// The collector target of the remote log sink (package S-12d; brief S-13 7.1; rule R-LOG): the
// same HTTPS transport, token and pin as the uploads, to POST /api/logs.

// LogsEndpoint is the address of the log route of the collector.
func (s Settings) LogsEndpoint() string { return strings.TrimRight(s.URL, "/") + wire.PathLogs }

// LogsReady reports that R-LOG holds and the settings are usable (the collector target needs the
// collector enabled with share_diagnostics).
func (s Settings) LogsReady() bool { return s.Ready() && s.ShareDiagnostics }

// LogsPoster is the remote sink's CollectorPost over post (NewHTTPS) with the settings'
// address, token and pin. Its error is never shown.
func LogsPoster(post Poster, s Settings) remote.CollectorPost {
	endpoint, token, pin := s.LogsEndpoint(), s.Token, s.Fingerprint
	return func(ctx context.Context, body []byte) (int, []byte, error) {
		a, err := post(ctx, endpoint, token, pin, body)
		return a.Status, a.Body, err
	}
}
