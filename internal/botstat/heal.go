package botstat

// Self-heal for the bot (package HEAL slice 3): heal.status is a small fixed summary of the
// maintenance helper's status (the failed NMB units, the settings files' states, the automatic
// tier 1, the last rollback of nmbd and the last steps); heal.request asks nmbd to write one
// request of a fixed form for the helper (a new audit, a restart of a unit of the fixed list,
// the restore of a settings file of the fixed list). nmbd checks the request against the
// helper's own allow-lists; the helper checks it again.

// The verbs.
const (
	VerbHeal        = "heal.status"
	VerbHealRequest = "heal.request"
)

// The actions of heal.request.
const (
	HealAudit   = "audit"
	HealRestart = "restart"
	HealRestore = "settings_restore"
)

// HealFile is one settings file and its state (ok, broken, missing).
type HealFile struct {
	File  string `json:"file"`
	State string `json:"state"`
	Good  bool   `json:"good"`
}

// HealStep is one heal step of the helper's history.
type HealStep struct {
	At     int64  `json:"at"`
	Tier   int    `json:"tier"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	By     string `json:"by"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// Heal is the self-heal state: Helper is ok, stale or missing (then nothing else is known); Checked the audit's time.
type Heal struct {
	Helper   string     `json:"helper"`
	Checked  int64      `json:"checked,omitempty"`
	Units    int        `json:"units"`
	Failed   []string   `json:"failed"`
	Files    []HealFile `json:"files"`
	AutoOn   bool       `json:"auto_on"`
	AutoN    int        `json:"auto_failures,omitempty"`
	AutoMin  int        `json:"auto_minutes,omitempty"`
	Nmbd     string     `json:"nmbd,omitempty"`
	Rollback string     `json:"rollback,omitempty"`
	Steps    []HealStep `json:"steps"`
}

// HealArgs are heal.request's arguments: an action and, for restart and settings_restore, its
// target (a unit or a file of the helper's fixed lists).
type HealArgs struct {
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
}

// HealAnswer carries the request's id (16 hex digits) once written.
type HealAnswer struct {
	ID string `json:"id"`
}

// Bounds of the heal summary.
const (
	maxList = 32
	maxName = 48
)

// name: [a-z0-9._-], 1 to maxName bytes, starting with a letter (a unit or file name).
func name(s string) bool {
	if len(s) == 0 || len(s) > maxName || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// Check holds one step to its form.
func (s HealStep) Check() bool {
	return in(s.At, maxTS) && s.Tier >= 1 && s.Tier <= 3 && code(s.Action) && (s.Target == "" || name(s.Target)) &&
		code(s.By) && code(s.Result) && optCode(s.Reason)
}

// Check holds an answer to its form.
func (h Heal) Check() bool {
	if !code(h.Helper) || !in(h.Checked, maxTS) || !count(h.Units) || len(h.Failed) > maxList || len(h.Files) > maxList ||
		len(h.Steps) > maxList || !in(int64(h.AutoN), 100) || !in(int64(h.AutoMin), 100000) || !optCode(h.Nmbd) || !optCode(h.Rollback) {
		return false
	}
	return h.listsCheck()
}

// listsCheck holds the failed units, the files and the steps to their forms.
func (h Heal) listsCheck() bool {
	for _, u := range h.Failed {
		if !name(u) {
			return false
		}
	}
	for _, f := range h.Files {
		if !name(f.File) || !code(f.State) {
			return false
		}
	}
	for _, s := range h.Steps {
		if !s.Check() {
			return false
		}
	}
	return true
}

// Check holds an answer to its form.
func (a HealAnswer) Check() bool {
	if len(a.ID) != 16 {
		return false
	}
	for i := 0; i < len(a.ID); i++ {
		if c := a.ID[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Valid checks the form: a known action with a target exactly when it needs one (the target's list is the
// helper's; nmbd checks it).
func (a HealArgs) Valid() bool {
	switch a.Action {
	case HealAudit:
		return a.Target == ""
	case HealRestart, HealRestore:
		return name(a.Target)
	}
	return false
}
