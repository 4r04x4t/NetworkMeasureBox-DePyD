//go:build !router

package fulld

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/mail"
	"nmb/internal/report/dossier"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/store"
	"nmb/internal/web/api/mailweb"
	"nmb/internal/web/api/report"
	"nmb/internal/web/server"
)

// The report mail (package GAPS-5; Python's nmb/report/smtp.py): the mail server's settings set
// from the page are kept in the daemon's state folder like the box's keys (mail-settings.conf,
// the daemon's user, 0600, atomic write) over root's nmb.conf [smtp]; the password in its own
// file (mail-secret, 0600), never sent back. TLS is always used (smtp.tls is not consulted).

const (
	mailConfFile    = "mail-settings.conf"
	mailConfBytes   = 4096
	mailSecretFile  = "mail-secret"
	mailSecretBytes = 256
	defaultMailPort = 587
)

func mailKeys() []string { return []string{"host", "port", "from_addr", "to_addrs", "user"} }

// parseMailConf takes the lines "key = value" of a mail key whose value passes its check.
func parseMailConf(data []byte) map[string]string {
	out := map[string]string{}
	for line := range strings.SplitSeq(string(data), "\n") {
		k, v, ok := strings.Cut(line, " = ")
		if ok && mailValueOK(k, v) {
			out[k] = v
		}
	}
	return out
}

func mailValueOK(k, v string) bool {
	if strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return false
	}
	switch k {
	case "host":
		return mail.CheckHost(v) == nil
	case "port":
		n, err := strconv.Atoi(v)
		return err == nil && n >= 1 && n <= 65535
	case "from_addr":
		return mail.CheckAddr(v) == nil
	case "to_addrs":
		_, err := mail.ParseList(v)
		return err == nil
	case "user":
		return len(v) <= 256
	}
	return false
}

// mailConf is the mail settings over p's state folder and root's [smtp].
type mailConf struct{ p Places }

func (m mailConf) load() (mailweb.Config, error) {
	v, _ := speedconf.SectionValues(m.p.speedconfSource(), "smtp", mailKeys())
	for k, x := range v {
		if !mailValueOK(k, x) {
			delete(v, k)
		}
	}
	stored, err := readKV(m.p, mailConfFile, mailConfBytes, parseMailConf)
	if err != nil {
		return mailweb.Config{}, err
	}
	for k, x := range stored {
		v[k] = x
	}
	c := mailweb.Config{Host: v["host"], Port: defaultMailPort, From: v["from_addr"], User: v["user"]}
	if n, err := strconv.Atoi(v["port"]); err == nil {
		c.Port = n
	}
	if v["to_addrs"] != "" {
		c.To, _ = mail.ParseList(v["to_addrs"])
	}
	return c, nil
}

func (m mailConf) save(c mailweb.Config, password []byte) error {
	if err := writeKV(m.p, mailConfFile, mailConfBytes, map[string]string{"host": c.Host, "port": strconv.Itoa(c.Port),
		"from_addr": c.From, "to_addrs": strings.Join(c.To, ","), "user": c.User}); err != nil {
		return err
	}
	if password == nil {
		return nil
	}
	dir, err := m.p.openState()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if len(password) == 0 {
		if err := dir.Remove(mailSecretFile); statefile.ReasonOf(err) != statefile.ReasonMissing {
			return err
		}
		return nil
	}
	r := m.p.fileRule()
	r.MaxBytes = mailSecretBytes
	return dir.WriteAtomic(mailSecretFile, password, r)
}

// password is the stored secret; none is empty.
func (m mailConf) password() ([]byte, error) {
	dir, err := m.p.openState()
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	r := m.p.fileRule()
	r.MaxBytes = mailSecretBytes
	b, err := dir.Read(mailSecretFile, r)
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		return []byte{}, nil
	}
	return b, err
}

// mailArea registers the report mail when the history database is open.
func (p Places) mailArea() area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		clk := gp.Clock
		db := historyOf(gp)
		h, _ := gp.History.(*History)
		if db == nil || h == nil || p.StateRoot == "" {
			return nil
		}
		cat, err := dossier.LoadCatalogue()
		if err != nil {
			return err
		}
		mc := mailConf{p}
		src := ispConf{src: p.speedconfSource(), box: boxConf{p}}
		a, err := mailweb.New(context.Background(), mailweb.Deps{Load: mc.load, Save: mc.save, Password: mc.password,
			Report: func(ctx context.Context, w time.Duration, lang string) (mailweb.Report, error) {
				end := clk.Wall().UnixMilli()
				return mailReport(ctx, cat, lang, end-w.Milliseconds(), end, func(ctx context.Context, s, e int64) (*dossier.Data, error) {
					return loadDossier(ctx, db, src, s, e, end)
				}, func(ctx context.Context, s, e int64, out *bytes.Buffer) error {
					return writeCSV(ctx, db, src, report.KindPing, s, e, out)
				})
			},
			Send: mail.Send, Random: kernrand.Read, Now: clk.Wall, Audit: gp.Audit,
			Event: func(kind, sev string, params map[string]any) {
				raw, _ := json.Marshal(params)
				_, _ = db.AddEvent(context.Background(), store.Event{TS: clk.Wall(), Severity: sev, Source: mailweb.EventSource, Kind: kind,
					Params: raw})
			},
			Langs: dossier.Langs, Window: func(s string) (time.Duration, bool) { return report.ParseWindow(s, report.MaxWebWindow) }})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// mailReport is the window's dossier, its text summary and its ping CSV (the links of the web
// dossier are left out: they would not open from a mail).
func mailReport(ctx context.Context, cat dossier.Catalogue, lang string, start, end int64,
	load func(context.Context, int64, int64) (*dossier.Data, error), csv func(context.Context, int64, int64, *bytes.Buffer) error) (mailweb.Report, error) {
	d, err := load(ctx, start, end)
	if err != nil {
		return mailweb.Report{}, err
	}
	subject, text, err := dossier.Summary(cat, lang, d)
	if err != nil {
		return mailweb.Report{}, err
	}
	html, err := dossier.Render(ctx, cat, lang, d)
	if err != nil {
		return mailweb.Report{}, err
	}
	var b bytes.Buffer
	if err := csv(ctx, start, end, &b); err != nil {
		return mailweb.Report{}, err
	}
	name := report.FileName(d.BoxID, start, end, lang)
	return mailweb.Report{Subject: cleanText(subject, mail.MaxSubject), Text: text, HTML: html, CSV: b.Bytes(), HTMLName: name,
		CSVName: strings.Replace(strings.TrimSuffix(name, ".html")+".csv", "nmb-dossier_", "nmb-ping_", 1)}, nil
}
