package mail

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"mime"
	"strings"
	"time"
)

// MaxMessage bounds one built message (after base64): larger is refused, never cut.
const MaxMessage = 10 << 20

// ErrTooLarge means the message would pass MaxMessage.
var ErrTooLarge = errors.New("mail: the message is too large")

// Attachment is one attached file; Name is checked like a header value and must be a plain
// file name, Type one of the fixed media types.
type Attachment struct {
	Name string
	Type string // "text/html" or "text/csv"
	Data []byte
}

// Message is what is sent.
type Message struct {
	From    string
	To      []string
	Subject string
	Text    string
	HTML    []byte // optional alternative to Text
	Attach  []Attachment
	Date    time.Time
	// Boundary is 12 random bytes (the parts' boundaries are made from it).
	Boundary [12]byte
}

func checkName(n string) error {
	if CheckSubject(n) != nil || len(n) > 128 || strings.ContainsAny(n, "/\\\"';") {
		return ErrSubject
	}
	return nil
}

// check checks every header value, the attachments and the size before anything is built.
func check(m Message) error {
	if err := CheckAddr(m.From); err != nil {
		return err
	}
	if len(m.To) == 0 || len(m.To) > MaxRecipients {
		return ErrAddr
	}
	for _, a := range m.To {
		if err := CheckAddr(a); err != nil {
			return err
		}
	}
	if err := CheckSubject(m.Subject); err != nil {
		return err
	}
	size := len(m.Text) + len(m.HTML)
	for _, a := range m.Attach {
		if err := checkName(a.Name); err != nil {
			return err
		}
		if a.Type != "text/html" && a.Type != "text/csv" {
			return errors.New("mail: an attachment type outside the list")
		}
		size += len(a.Data)
	}
	if size/3*4+64<<10 > MaxMessage {
		return ErrTooLarge
	}
	return nil
}

// Build checks every header value and makes the RFC 5322 message, CRLF line ends, every body
// part base64.
func Build(m Message) ([]byte, error) {
	if err := check(m); err != nil {
		return nil, err
	}
	tag := hex.EncodeToString(m.Boundary[:])
	mixed, alt := "nmb-mixed-"+tag, "nmb-alt-"+tag
	var b bytes.Buffer
	for _, h := range [][2]string{{"From", m.From}, {"To", strings.Join(m.To, ", ")}, {"Subject", mime.QEncoding.Encode("utf-8", m.Subject)},
		{"Date", m.Date.UTC().Format(time.RFC1123Z)}, {"MIME-Version", "1.0"}, {"Auto-Submitted", "auto-generated"},
		{"Content-Type", `multipart/mixed; boundary="` + mixed + `"`}} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n--" + mixed + "\r\n")
	if len(m.HTML) > 0 {
		b.WriteString(`Content-Type: multipart/alternative; boundary="` + alt + "\"\r\n\r\n")
		part(&b, alt, "text/plain; charset=utf-8", "", []byte(m.Text))
		part(&b, alt, "text/html; charset=utf-8", "", m.HTML)
		b.WriteString("--" + alt + "--\r\n")
	} else {
		body(&b, "text/plain; charset=utf-8", "", []byte(m.Text))
	}
	for _, a := range m.Attach {
		part(&b, mixed, a.Type+"; charset=utf-8", a.Name, a.Data)
	}
	b.WriteString("--" + mixed + "--\r\n")
	if b.Len() > MaxMessage {
		return nil, ErrTooLarge
	}
	return b.Bytes(), nil
}

func part(b *bytes.Buffer, boundary, ctype, name string, data []byte) {
	b.WriteString("--" + boundary + "\r\n")
	body(b, ctype, name, data)
}

// body writes one part's headers and its base64 body in lines of 76.
func body(b *bytes.Buffer, ctype, name string, data []byte) {
	b.WriteString("Content-Type: " + ctype + "\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	if name != "" {
		b.WriteString(`Content-Disposition: attachment; filename="` + mime.QEncoding.Encode("utf-8", name) + "\"\r\n")
	}
	b.WriteString("\r\n")
	enc := base64.StdEncoding.EncodeToString(data)
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
}
