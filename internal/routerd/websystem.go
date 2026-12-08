package routerd

import (
	"io"
	"strconv"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/status"
	"nmb/internal/sysop"
	"nmb/internal/web/lite"
)

// The system actions of the router's page (package RTUI2): the firmware update and the factory
// reset. nmbd cannot do either (user nmb, ujail): the one root helper /usr/libexec/nmb-rcfg does,
// asked through its spool (internal/sysop). Here the page's requests are checked before the
// helper is asked: root's switch ([web] actions = all), the session, the form, a limit, and the
// password again for prepare, flash and the reset (a cancel only undoes). The image is
// uploaded by the session that prepared it, only while the helper is ready for exactly its
// size, one upload at a time, and copied on to the helper as it comes (no copy in nmbd). Every
// accepted step is one audit line (never the password, the token or the signature).

// FactoryWord is the word the factory reset form must carry (typed by the owner).
const FactoryWord = "RESET"

// The system actions' limit: at least sysGap between two accepted asks, sysPerHour in an hour.
const (
	sysGap     = 5 * time.Second
	sysPerHour = 20
)

// SysHelper is the helper as the actions use it (sysop.Client).
type SysHelper interface {
	Ask(verb string, fields ...sysop.Field) (string, error)
	Read() (sysop.Answer, error)
	Upload(body io.Reader, size int64, tick func()) error
}

// sysPart is the system actions' own state; mu of webActions guards it.
type sysPart struct {
	helper    SysHelper
	asks      rate
	id        string // the id of the page's last request
	session   uint64 // the session that prepared the image
	size      int64  // its size
	uploading bool
}

func newSysPart(h SysHelper) *sysPart {
	if h == nil {
		return nil
	}
	return &sysPart{helper: h, asks: rate{gap: sysGap, window: actionWindow, most: sysPerHour}}
}

// systemBody is the answer of GET /api/system and of every system action.
type systemBody struct {
	sysop.Answer
	// Mine: the helper's answer is of this page's last request.
	Mine bool   `json:"mine"`
	Word string `json:"word"`
}

// system runs one system action after enter (webactions.go Do).
func (a *webActions) system(ans *actAnswer, conf *speedconf.Settings, r lite.ActionRequest) {
	s := a.sys
	switch {
	case conf.Web.Actions != speedconf.ActionsAll:
		ans.Code = lite.ActActionsOff
		return
	case s == nil:
		ans.Code = lite.ActUnavailable
		return
	case r.Kind == lite.ActionSystem:
		a.sysAnswer(ans)
		return
	}
	verb, size, sig, ok := a.sysForm(ans, r)
	if !ok || limited(ans, a.limit(&s.asks, false)) || !a.sysState(ans, verb) {
		return
	}
	if r.Confirm != nil {
		if got := r.Confirm(); got.Result != lite.LoginOK {
			ans.Login = &got
			return
		}
	}
	var fields []sysop.Field
	if verb == sysop.VerbPrepare {
		fields = []sysop.Field{{Name: "size", Value: strconv.FormatInt(size, 10)}, {Name: "sig", Value: sig}}
	}
	id, err := s.helper.Ask(verb, fields...)
	if err != nil {
		ans.Code = lite.ActUnavailable
		return
	}
	a.limit(&s.asks, true)
	a.lock()
	s.id = id
	if verb == sysop.VerbPrepare {
		s.session, s.size = r.Session, size
	}
	a.unlock()
	values := []kv{{"verb", verb}}
	if size > 0 {
		values = append(values, kv{"size", size})
	}
	a.audit("web_system_"+verb, "web system action", values, &a.nSystem)
	ans.Accepted = lite.ActAccepted
	ans.Body = systemBody{Answer: sysop.Answer{State: "asked"}, Mine: true, Word: FactoryWord}
}

// sysForm checks the form of an action: its verb, and the size and signature of a prepare or
// the word of the reset.
func (a *webActions) sysForm(ans *actAnswer, r lite.ActionRequest) (verb string, size int64, sig string, ok bool) {
	// the kinds are consecutive, in this order (lite.ActionFwPrepare ...)
	if kinds := [...]string{sysop.VerbPrepare, sysop.VerbFlash, sysop.VerbCancel, sysop.VerbFactory}; r.Kind >= lite.ActionFwPrepare && r.Kind <= lite.ActionFactory {
		verb = kinds[r.Kind-lite.ActionFwPrepare]
	}
	field := func(name string) string {
		for _, f := range r.Fields {
			if f.Name == name {
				return f.Value
			}
		}
		return ""
	}
	bad := func(name, reason string) (string, int64, string, bool) {
		ans.Code, ans.Field, ans.Reason = lite.ActInvalid, name, reason
		return "", 0, "", false
	}
	switch verb {
	case "":
		ans.Code = lite.ActBadForm
		return "", 0, "", false
	case sysop.VerbPrepare:
		n, err := strconv.ParseInt(field("size"), 10, 64)
		if err != nil || n < 1 || n > sysop.MaxImage {
			return bad("size", "range")
		}
		if _, err := sysop.CheckSig(field("sig")); err != nil {
			return bad("sig", "signature")
		}
		return verb, n, field("sig"), true
	case sysop.VerbFactory:
		if field("word") != FactoryWord {
			return bad("word", "word")
		}
	}
	return verb, 0, "", true
}

// sysState: the helper's state lets the action go on (the helper checks it again).
func (a *webActions) sysState(ans *actAnswer, verb string) bool {
	cur, err := a.sys.helper.Read()
	if err != nil {
		ans.Code = lite.ActUnavailable
		return false
	}
	var ok bool
	switch verb {
	case sysop.VerbPrepare, sysop.VerbFactory:
		ok = cur.State == "idle" || cur.State == "failed"
	case sysop.VerbFlash:
		ok = cur.State == "verified"
	case sysop.VerbCancel:
		ok = cur.State != "flashing" && cur.State != "resetting"
	}
	if !ok {
		ans.Code = lite.ActWrongState
	}
	return ok
}

// sysAnswer is the helper's answer as the page shows it.
func (a *webActions) sysAnswer(ans *actAnswer) {
	cur, err := a.sys.helper.Read()
	if err != nil {
		ans.Code = lite.ActUnavailable
		return
	}
	a.lock()
	mine := cur.ID != "" && cur.ID == a.sys.id
	a.unlock()
	ans.Body = systemBody{Answer: cur, Mine: mine, Word: FactoryWord}
}

// Upload takes the image (lite.Uploader): root's switch, the session that prepared it, the
// prepared size, the helper ready, one upload at a time; then the body goes on to the helper.
func (a *webActions) Upload(r lite.UploadRequest) (ans lite.ActionAnswer) {
	s := a.sys
	if conf := a.conf(); conf.Web.Actions != speedconf.ActionsAll {
		ans.Code = lite.ActActionsOff
		return ans
	}
	if s == nil {
		ans.Code = lite.ActUnavailable
		return ans
	}
	a.lock()
	ok := !s.uploading && s.session == r.Session && s.size == r.Size && s.id != ""
	if ok {
		s.uploading = true
	}
	a.unlock()
	if !ok {
		ans.Code = lite.ActWrongState
		return ans
	}
	defer func() {
		a.lock()
		s.uploading, s.session = false, 0
		a.unlock()
	}()
	if cur, err := s.helper.Read(); err != nil || cur.State != "ready" || cur.Size != r.Size || cur.ID != s.id {
		ans.Code = lite.ActWrongState
		return ans
	}
	if err := s.helper.Upload(r.Body, r.Size, r.Tick); err != nil {
		a.audit("web_system_upload_failed", "web firmware upload ended early", []kv{{"size", r.Size}}, &a.nSystem)
		ans.Code = lite.ActUnavailable
		return ans
	}
	a.audit("web_system_upload", "web firmware upload", []kv{{"size", r.Size}}, &a.nSystem)
	a.sysAnswer(&ans)
	return ans
}

// countMember adds a count that is not 0.
//
//go:noinline
func countMember(m []status.Member, name string, n int64) []status.Member {
	if n > 0 {
		m = append(m, status.Member{Name: name, Value: min(n, maxFigure)})
	}
	return m
}
