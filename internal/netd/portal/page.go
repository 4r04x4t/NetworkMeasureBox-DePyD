package portal

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// Limits of one page.
const (
	PageMax   = 512 << 10 // bytes of HTML read
	textMax   = 32 << 10  // bytes of the page's text kept
	formsMax  = 8
	fieldsMax = 40
	valueMax  = 256
)

// Field is one input of a portal form. Value is kept for hidden inputs only (the portal's own
// tokens); what the user types is never part of a Page.
type Field struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // text, password, email, tel, number, checkbox, radio, hidden, select, textarea
	Label    string `json:"label,omitempty"`
	Value    string `json:"value,omitempty"`
	Required bool   `json:"required,omitempty"`
	Payment  bool   `json:"payment,omitempty"`
}

// Form is one form of the page; Action is absolute (http or https), "" when it is not usable.
type Form struct {
	Action string  `json:"action"`
	Method string  `json:"method"` // GET or POST
	Fields []Field `json:"fields"`
}

// Page is what the box reads of a portal page.
type Page struct {
	URL     string `json:"url"`
	Title   string `json:"title,omitempty"`
	Text    string `json:"text"`
	Forms   []Form `json:"forms"`
	Payment bool   `json:"payment"` // asks for payment or card data
	Human   bool   `json:"human"`   // asks for proof of a person (CAPTCHA, SMS or e-mail code)
}

// Words that mark payment and proof of a person, in field names, ids, classes and autocomplete.
var (
	payWords   = []string{"card", "cvv", "cvc", "iban", "expir", "cc-", "payment", "paypal", "kreditkart", "billing"}
	humanWords = []string{"captcha", "recaptcha", "hcaptcha", "turnstile", "otp", "sms", "verification", "one-time"}
	payText    = []string{"credit card", "card number", "debit card", "paypal", "purchase", "kreditkarte", "carte bancaire"}
)

// Parse reads a portal page; base is the address it came from.
func Parse(r io.Reader, base *url.URL) Page {
	ps := parser{p: Page{URL: base.String()}, base: base}
	z := html.NewTokenizer(io.LimitReader(r, PageMax))
	for {
		switch tt := z.Next(); tt {
		case html.ErrorToken:
			ps.p.Text = clip(norm(ps.text.String()), textMax)
			ps.p.Payment = ps.p.Payment || anyWord(strings.ToLower(ps.p.Text), payText)
			return ps.p
		case html.TextToken:
			ps.textToken(string(z.Text()))
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, _ := z.TagName()
			ps.tag(string(name), tt, attrs(z))
		}
	}
}

// parser is the state of one Parse.
type parser struct {
	p                      Page
	base                   *url.URL
	text, label            strings.Builder
	form                   int // index+1 of the open form, 0: none
	skip, inTitle, inLabel bool
}

func (ps *parser) textToken(t string) {
	switch {
	case ps.skip:
	case ps.inTitle:
		ps.p.Title = clip(norm(t), valueMax)
	default:
		ps.text.WriteString(t + " ")
		if ps.inLabel {
			ps.label.WriteString(t + " ")
		}
	}
}

func (ps *parser) tag(tag string, tt html.TokenType, a map[string]string) {
	end := tt == html.EndTagToken
	if !end && humanTag(tag, a) {
		ps.p.Human = true
	}
	switch tag {
	case "script", "style", "noscript", "template":
		ps.skip = !end && tt != html.SelfClosingTagToken
	case "title":
		ps.inTitle = !end
	case "label":
		ps.inLabel = !end
		if !end {
			ps.label.Reset() // kept after </label>: <label>Room</label><input> is common
		}
	case "form":
		ps.form = 0
		if !end && len(ps.p.Forms) < formsMax {
			ps.p.Forms = append(ps.p.Forms, newForm(a, ps.base))
			ps.form = len(ps.p.Forms)
		}
	case "input", "select", "textarea":
		if !end {
			ps.field(tag, a)
		}
	}
}

// field takes one input: a card field anywhere marks the page; a named one joins the open form.
func (ps *parser) field(tag string, a map[string]string) {
	f := newField(tag, a, norm(ps.label.String()))
	ps.p.Payment = ps.p.Payment || f.Payment
	if ps.form == 0 || f.Name == "" {
		return
	}
	if fm := &ps.p.Forms[ps.form-1]; len(fm.Fields) < fieldsMax {
		fm.Fields = append(fm.Fields, f)
	}
}

func attrs(z *html.Tokenizer) map[string]string {
	a := map[string]string{}
	for {
		k, v, more := z.TagAttr()
		if len(k) > 0 && len(a) < 32 {
			a[strings.ToLower(string(k))] = clip(string(v), valueMax)
		}
		if !more {
			return a
		}
	}
}

func humanTag(tag string, a map[string]string) bool {
	s := strings.ToLower(a["class"] + " " + a["id"] + " " + a["name"])
	if tag == "script" || tag == "iframe" {
		s += " " + strings.ToLower(a["src"])
	}
	return anyWord(s, humanWords[:4]) || (tag == "input" && anyWord(s, humanWords[4:]))
}

func newForm(a map[string]string, base *url.URL) Form {
	f := Form{Method: "GET"}
	if strings.EqualFold(a["method"], "post") {
		f.Method = "POST"
	}
	if u, err := base.Parse(a["action"]); err == nil && WebURL(u) {
		u.Fragment = ""
		f.Action = u.String()
	}
	return f
}

func newField(tag string, a map[string]string, label string) Field {
	f := Field{Name: a["name"], Type: tag, Label: clip(label, valueMax)}
	if tag == "input" {
		f.Type = strings.ToLower(a["type"])
		switch f.Type {
		case "", "text", "password", "email", "tel", "number", "checkbox", "radio", "hidden", "submit":
		default:
			f.Type = "text"
		}
		if f.Type == "" {
			f.Type = "text"
		}
	}
	if f.Type == "hidden" || f.Type == "submit" || f.Type == "radio" {
		f.Value = a["value"]
	}
	if f.Label == "" {
		f.Label = clip(a["placeholder"]+a["aria-label"], valueMax)
	}
	_, f.Required = a["required"]
	f.Payment = anyWord(strings.ToLower(f.Name+" "+a["id"]+" "+a["autocomplete"]), payWords)
	return f
}

// Fingerprint is the terms the user saw and the form they sent: the page's text, the form's
// address and its fields' names and types (never a hidden value: those are the portal's tokens,
// new on every visit). Any change to the terms or the fields changes it.
func (p Page) Fingerprint(form int) string {
	if form < 0 || form >= len(p.Forms) {
		return ""
	}
	f := p.Forms[form]
	h := sha256.New()
	_, _ = io.WriteString(h, p.Text+"\x00"+f.Method+" "+actionKey(f.Action)+"\x00")
	for _, x := range f.Fields {
		_, _ = io.WriteString(h, x.Name+":"+x.Type+":"+x.Label+"\x00")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// actionKey is the form's address without its query (a session token often rides there).
func actionKey(a string) string {
	u, err := url.Parse(a)
	if err != nil {
		return a
	}
	u.RawQuery = ""
	return u.String()
}

func norm(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && s[len(s)-1]&0xC0 == 0x80 { // do not cut a UTF-8 sequence
		s = s[:len(s)-1]
	}
	if len(s) > 0 && s[len(s)-1] >= 0xC0 {
		s = s[:len(s)-1]
	}
	return s
}

func anyWord(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}
