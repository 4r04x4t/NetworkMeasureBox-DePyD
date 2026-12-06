package speed

// Reason is a failure code of a run (brief M-09 3.6). The values are proposals for
// spec/codes/speed_reason.json (brief M-09 Blocked B3): they are codes, never text for people.
type Reason string

// The reasons.
const (
	ReasonServerBusy        Reason = "server_busy"
	ReasonServerUnreachable Reason = "server_unreachable"
	ReasonDNSFailed         Reason = "dns_failed"
	ReasonServerRefused     Reason = "server_refused"
	ReasonServerError       Reason = "server_error"
	ReasonServerTerminated  Reason = "server_terminated"
	ReasonControlClosed     Reason = "control_closed"
	ReasonProtocolError     Reason = "protocol_error"
	ReasonTimeout           Reason = "timeout"
	ReasonCancelled         Reason = "cancelled"
	ReasonDataBudget        Reason = "data_budget_reached"
	ReasonBudgetUndecided   Reason = "budget_undecided"
	ReasonImpossibleResult  Reason = "impossible_result"
	ReasonNoData            Reason = "no_data"
	ReasonPlanRefused       Reason = "plan_refused"
	ReasonNotConfigured     Reason = "not_configured"
	ReasonPartial           Reason = "partial"
	ReasonStreamFailed      Reason = "stream_failed"
	// ReasonMemoryLow: the router's MemAvailable refused or stopped the run (package RTMEM).
	ReasonMemoryLow Reason = "memory_low"
)

// Reasons lists every reason, for the code list check.
func Reasons() []Reason {
	return []Reason{ReasonServerBusy, ReasonServerUnreachable, ReasonDNSFailed, ReasonServerRefused,
		ReasonServerError, ReasonServerTerminated, ReasonControlClosed, ReasonProtocolError, ReasonTimeout,
		ReasonCancelled, ReasonDataBudget, ReasonBudgetUndecided, ReasonImpossibleResult, ReasonNoData,
		ReasonPlanRefused, ReasonNotConfigured, ReasonPartial, ReasonStreamFailed, ReasonMemoryLow}
}
