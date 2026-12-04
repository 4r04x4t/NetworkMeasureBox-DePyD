//go:build !router

package cloudflare

import "nmb/internal/speed"

// Reason codes of this engine that speed.Reasons does not list yet (brief 5, B3: proposals for
// spec/codes/speed_reason.json). A refusal uses the shared speed.ReasonServerRefused (the
// brief's "refused_by_server").
const (
	ReasonConnectFailed   speed.Reason = "connect_failed"
	ReasonTLSFailed       speed.Reason = "tls_failed"
	ReasonTLSRootsMissing speed.Reason = "tls_roots_missing"
	ReasonStreamLoss      speed.Reason = "stream_loss"
	ReasonWindowShort     speed.Reason = "window_short"
	ReasonNoSourceAddress speed.Reason = "no_source_address"
)

// Reasons lists this engine's own codes.
func Reasons() []speed.Reason {
	return []speed.Reason{ReasonConnectFailed, ReasonTLSFailed, ReasonTLSRootsMissing, ReasonStreamLoss,
		ReasonWindowShort, ReasonNoSourceAddress}
}
