//go:build !router

package botstat

// Package MODE-AUTO: the bot's /mode. netmode.status is the running mode and network.mode (in
// auto with the decision's reason); netmode.choose sets network.mode through nmb-netd's timed
// settings change (undone after 300 s); netmode.keep keeps it. The bot asks for a confirmation
// tap before netmode.choose.

// The verbs.
const (
	VerbModeStatus = "netmode.status"
	VerbModeChoose = "netmode.choose"
	VerbModeKeep   = "netmode.keep"
)

// ModeChoices are the values of network.mode the bot may send.
func ModeChoices() []string { return []string{"auto", "standalone", "router"} }

// ModeChoiceOK reports whether c is one of ModeChoices.
func ModeChoiceOK(c string) bool {
	for _, x := range ModeChoices() {
		if c == x {
			return true
		}
	}
	return false
}

// Mode is netmode.status: Known false when nmb-netd could not be read.
type Mode struct {
	Known   bool   `json:"known"`
	Active  string `json:"active,omitempty"`
	Choice  string `json:"choice,omitempty"` // auto, standalone, router, manual
	Reason  string `json:"reason,omitempty"`
	WaitS   int64  `json:"wait_s,omitempty"`
	Pending bool   `json:"pending,omitempty"` // a settings change waits for its confirm
}

// ModeArgs is netmode.choose's value.
type ModeArgs struct {
	Mode string `json:"mode"`
}

// KeepArgs is netmode.keep's change id.
type KeepArgs struct {
	ChangeID string `json:"change_id"`
}

// ModeDone answers netmode.choose and netmode.keep: ChangeID and ConfirmBy (wall seconds) of a
// change that waits for netmode.keep.
type ModeDone struct {
	Done      bool   `json:"done"`
	Code      string `json:"code,omitempty"`
	ChangeID  string `json:"change_id,omitempty"`
	ConfirmBy int64  `json:"confirm_by_ts,omitempty"`
}

const maxWait = 1 << 20

// Check holds an answer to its form.
func (m Mode) Check() bool {
	return optCode(m.Active) && optCode(m.Choice) && optCode(m.Reason) && m.WaitS >= 0 && m.WaitS <= maxWait
}

// Check holds an answer to its form.
func (d ModeDone) Check() bool {
	return optCode(d.Code) && (d.ChangeID == "" || ChangeIDOK(d.ChangeID)) && in(d.ConfirmBy, maxTS) && (!d.Done || d.Code == "")
}

// ChangeIDOK checks the form: a change id of nmbd's form, 1 to 64 lower-case hex digits.
func ChangeIDOK(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
