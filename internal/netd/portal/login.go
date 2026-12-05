package portal

import (
	"net/url"
)

// Login is what the user chose to keep of a portal they passed by hand: the terms fingerprint
// of the form they sent and the values they typed (never a payment field), and whether the box
// may send it again by itself on that network. It lives only in the device-key encrypted store.
type Login struct {
	Network     string            `json:"network"`
	Fingerprint string            `json:"fingerprint"`
	Values      map[string]string `json:"values"`
	Auto        bool              `json:"auto"`
	SavedAt     int64             `json:"saved_at"`
}

// The reasons an automatic login does not happen; each is told to the user.
const (
	RefuseNoLogin = "no_saved_login"
	RefuseOff     = "auto_off"
	RefusePayment = "payment"
	RefuseHuman   = "needs_a_person"
	RefuseChanged = "terms_changed"
)

// Submission is one form to send: the portal's own address and method, and the values.
type Submission struct {
	Action string
	Method string
	Values url.Values
}

// Fill builds the submission of form for the values the user gave (by hand: the box sends what
// the user typed, adding only the portal's hidden fields). Payment fields are sent but never
// kept: Keep returns the values that may be saved, nil when the page asks for payment.
func Fill(p Page, form int, user map[string]string) (Submission, bool) {
	if form < 0 || form >= len(p.Forms) || p.Forms[form].Action == "" {
		return Submission{}, false
	}
	f := p.Forms[form]
	s := Submission{Action: f.Action, Method: f.Method, Values: url.Values{}}
	for _, x := range f.Fields {
		switch {
		case x.Type == "hidden":
			s.Values.Add(x.Name, x.Value)
		case x.Type == "submit":
			if _, ok := user[x.Name]; ok {
				s.Values.Set(x.Name, x.Value)
			}
		default:
			if v, ok := user[x.Name]; ok && len(v) <= valueMax {
				s.Values.Set(x.Name, v)
			}
		}
	}
	return s, true
}

// Keep is the part of the user's values that may be saved: only the form's own non-payment,
// non-hidden fields; nil when the page asks for payment or proof of a person.
func Keep(p Page, form int, user map[string]string) map[string]string {
	if p.Payment || p.Human || form < 0 || form >= len(p.Forms) {
		return nil
	}
	k := map[string]string{}
	for _, x := range p.Forms[form].Fields {
		if x.Payment || x.Type == "hidden" {
			continue
		}
		if v, ok := user[x.Name]; ok && len(v) <= valueMax {
			k[x.Name] = v
		}
	}
	return k
}

// Auto decides whether the box may send the saved login again on page by itself, and builds it:
// only with auto on, never on a page that asks for payment or a person, and only into a form
// whose fingerprint is the one the user accepted (same terms, same fields).
func Auto(p Page, l *Login) (Submission, string) {
	switch {
	case l == nil || l.Fingerprint == "":
		return Submission{}, RefuseNoLogin
	case !l.Auto:
		return Submission{}, RefuseOff
	case p.Payment:
		return Submission{}, RefusePayment
	case p.Human:
		return Submission{}, RefuseHuman
	}
	for i := range p.Forms {
		if p.Fingerprint(i) == l.Fingerprint {
			if s, ok := Fill(p, i, l.Values); ok {
				return s, ""
			}
		}
	}
	return Submission{}, RefuseChanged
}
