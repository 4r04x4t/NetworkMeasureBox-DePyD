//go:build !router

package fulld

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/mail"
	"nmb/internal/report/dossier"
	"nmb/internal/report/sign"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/store/sqlite"
)

// ReportOptions controls the extended SLA dossier CLI exports.
type ReportOptions struct {
	Window      string
	Lang        string
	HTMLPath    string
	CSVDir      string
	JSONSummary bool
	SendEmail   bool
}

// ReportSummary is the structured summary printed by --json-summary.
type ReportSummary struct {
	BoxID       string `json:"box_id"`
	Provider    string `json:"provider,omitempty"`
	Window      string `json:"window"`
	Lang        string `json:"lang"`
	StartTS     int64  `json:"start_ts"`
	EndTS       int64  `json:"end_ts"`
	Subject     string `json:"subject"`
	Summary     string `json:"summary"`
	PingMinutes int    `json:"ping_minutes"`
	SpeedTests  int    `json:"speed_tests"`
	Outages     int    `json:"outages"`
	HTMLPath    string `json:"html_path,omitempty"`
	CSVDir      string `json:"csv_dir,omitempty"`
	EmailSent   bool   `json:"email_sent,omitempty"`
	Source      string `json:"source"`
}

// RootCall calls one root-only IPC verb on the running daemon.
type RootCall func(ctx context.Context, verb string, args, out any) error

type mailSendFunc func(ctx context.Context, s mail.Server, from string, to []string, raw []byte) error

// ReportSystem generates offline or live reports for `nmb-cli report` with extended flags.
func ReportSystem(p Places, opts ReportOptions, call RootCall, stdout, stderr io.Writer) int {
	w, lang := defaultWinLang(opts.Window, opts.Lang)
	clk := clock.New(nil, nil)
	if _, _, ok := reportWindowMax(w, clk.Wall(), time.Local, MaxCLIWindow); !ok {
		_, _ = fmt.Fprintf(stderr, "nmb-cli: report: invalid window %q (use day or 1h..365d)\n", w)
		return 2
	}
	if !dossier.Known(lang) {
		_, _ = fmt.Fprintf(stderr, "nmb-cli: report: unknown language %q\n", lang)
		return 2
	}
	opts.Window, opts.Lang = w, lang
	if call != nil {
		if code, tried := tryLiveReport(clk, opts, call, stdout, stderr); tried {
			return code
		}
	}
	return runOfflineReport(clk, p, opts, mail.Send, stdout, stderr)
}

func summaryOf(cat dossier.Catalogue, window, lang string, d *dossier.Data, source string) (ReportSummary, error) {
	subject, text, err := dossier.Summary(cat, lang, d)
	if err != nil {
		return ReportSummary{}, err
	}
	return ReportSummary{
		BoxID: d.BoxID, Provider: d.Provider, Window: window, Lang: lang,
		StartTS: d.Start, EndTS: d.End, Subject: cleanText(subject, mail.MaxSubject),
		Summary: text, PingMinutes: len(d.Minutes), SpeedTests: len(d.Speed),
		Outages: len(d.Outages), Source: source,
	}, nil
}

func sendCLIMail(ctx context.Context, cat dossier.Catalogue, mc mailConf, st *sqlite.Store, src ispConf,
	lang string, start, end int64, now time.Time, send mailSendFunc) error {
	c, err := mc.load()
	if err != nil || c.Host == "" || c.From == "" || len(c.To) == 0 {
		return errors.New("smtp_not_configured")
	}
	rep, err := mailReport(ctx, cat, lang, start, end, func(ctx context.Context, s, e int64) (*dossier.Data, error) {
		return loadDossier(ctx, st, src, s, e, now.UnixMilli())
	}, func(ctx context.Context, s, e int64, out *bytes.Buffer) error {
		return writeCSV(ctx, st, src, "ping", s, e, out)
	})
	if err != nil {
		return err
	}
	m := mail.Message{
		From: c.From, To: c.To, Subject: rep.Subject, Text: rep.Text, HTML: rep.HTML, Date: now,
		Attach: []mail.Attachment{
			{Name: rep.HTMLName, Type: "text/html", Data: rep.HTML},
			{Name: rep.CSVName, Type: "text/csv", Data: rep.CSV},
		},
	}
	if err := kernrand.Read(m.Boundary[:]); err != nil {
		return err
	}
	raw, err := mail.Build(m)
	if err != nil {
		return err
	}
	pw, err := mc.password()
	if err != nil {
		return err
	}
	defer clear(pw)
	return send(ctx, mail.Server{Host: c.Host, Port: c.Port, User: c.User, Password: pw}, c.From, c.To, raw)
}

func tryLiveReport(clk clock.Clock, opts ReportOptions, call RootCall, stdout, stderr io.Writer) (int, bool) {
	ctx, cancel := clk.WithTimeout(context.Background(), reportTimeout)
	defer cancel()
	sum, tried, err := runLiveExports(ctx, opts, call, stdout)
	if !tried {
		return 0, false
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-cli: report: %v\n", err)
		return 1, true
	}
	if opts.JSONSummary {
		return writeJSONLine(stdout, sum), true
	}
	return 0, true
}

func isLiveErr(connected bool, err error) bool {
	if connected {
		return true
	}
	var ie *ipc.Error
	return errors.As(err, &ie)
}

func runLiveExports(ctx context.Context, opts ReportOptions, call RootCall, stdout io.Writer) (ReportSummary, bool, error) {
	var sum ReportSummary
	connected := false
	if opts.JSONSummary {
		if err := call(ctx, verbReportSummary, reportArgs{Window: opts.Window, Lang: opts.Lang}, &sum); err != nil {
			return sum, isLiveErr(connected, err), err
		}
		connected = true
	}
	wantHTML := opts.HTMLPath != "" || (!opts.JSONSummary && opts.CSVDir == "" && !opts.SendEmail)
	if wantHTML {
		if err := exportLiveHTML(ctx, opts, call, stdout, &sum, &connected); err != nil {
			return sum, isLiveErr(connected, err), err
		}
	}
	if opts.CSVDir != "" {
		if err := exportLiveCSVs(ctx, opts, call, &connected); err != nil {
			return sum, isLiveErr(connected, err), err
		}
		sum.CSVDir = opts.CSVDir
	}
	if opts.SendEmail {
		var done emailDone
		if err := call(ctx, verbReportEmail, reportArgs{Window: opts.Window, Lang: opts.Lang}, &done); err != nil {
			return sum, isLiveErr(connected, err), err
		}
		connected = true
		sum.EmailSent = done.Sent
	}
	return sum, true, nil
}

func exportLiveHTML(ctx context.Context, opts ReportOptions, call RootCall, stdout io.Writer, sum *ReportSummary, connected *bool) error {
	var made ReportMade
	if err := call(ctx, verbReportCLIDossier, reportArgs{Window: opts.Window, Lang: opts.Lang}, &made); err != nil {
		return err
	}
	*connected = true
	b, err := readLiveParts(ctx, call, made)
	if err != nil {
		return err
	}
	if err := writeHTMLOutput(opts.HTMLPath, b, stdout); err != nil {
		return err
	}
	sum.HTMLPath = opts.HTMLPath
	return nil
}

func readLiveParts(ctx context.Context, call RootCall, made ReportMade) ([]byte, error) {
	out := make([]byte, 0, made.Size)
	for len(out) < made.Size {
		var part ReportPart
		if err := call(ctx, routerd.VerbReportPart, partArgs{Token: made.Token, Offset: len(out)}, &part); err != nil {
			return nil, err
		}
		out = append(out, part.Data...)
		if part.Last {
			break
		}
	}
	return out, nil
}

func exportLiveCSVs(ctx context.Context, opts ReportOptions, call RootCall, connected *bool) error {
	if err := os.MkdirAll(opts.CSVDir, 0o750); err != nil {
		return err
	}
	for _, kind := range csvKinds() {
		var made ReportMade
		if err := call(ctx, verbReportCSV, csvArgs{Window: opts.Window, Kind: kind}, &made); err != nil {
			return err
		}
		*connected = true
		b, err := readLiveParts(ctx, call, made)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(opts.CSVDir, kind+".csv"), b, 0o640); err != nil { // #nosec G304 G306 -- owner-requested CLI report output
			return err
		}
	}
	return nil
}

func runOfflineReport(clk clock.Clock, p Places, opts ReportOptions, send mailSendFunc, stdout, stderr io.Writer) int {
	st, err := sqlite.Open(sqlite.Options{Dir: filepath.Join(p.RunRoot, historyFolder),
		PersistDir: filepath.Join(p.StateRoot, historyFolder), Mode: sqlite.ModeReadonly,
		Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-cli: report: cannot open database: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()
	ctx, cancel := clk.WithTimeout(context.Background(), reportTimeout)
	defer cancel()
	sum, err := runOfflineWithStore(ctx, st, p, opts, clk.Wall(), send, stdout)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-cli: report: %v\n", err)
		return 1
	}
	if opts.JSONSummary {
		return writeJSONLine(stdout, sum)
	}
	return 0
}

func runOfflineWithStore(ctx context.Context, st *sqlite.Store, p Places, opts ReportOptions,
	now time.Time, send mailSendFunc, stdout io.Writer) (ReportSummary, error) {
	w, lang := defaultWinLang(opts.Window, opts.Lang)
	start, end, ok := reportWindowMax(w, now, time.Local, MaxCLIWindow)
	if !ok || !dossier.Known(lang) {
		return ReportSummary{}, errors.New("window or lang out of range")
	}
	cat, err := dossier.LoadCatalogue()
	if err != nil {
		return ReportSummary{}, err
	}
	src := ispConf{src: p.speedconfSource(), box: boxConf{p}}
	data, err := loadDossier(ctx, st, src, start, end, now.UnixMilli())
	if err != nil {
		return ReportSummary{}, err
	}
	s, serr := p.exportKey().Signer()
	if serr == nil {
		data.KeyFingerprint = s.Fingerprint()
	}
	sum, err := summaryOf(cat, w, lang, data, "offline")
	if err != nil {
		return ReportSummary{}, err
	}
	return finishOfflineExports(ctx, st, p, src, cat, data, s, serr == nil, opts, lang, start, end, now, send, sum, stdout)
}

func finishOfflineExports(ctx context.Context, st *sqlite.Store, p Places, src ispConf, cat dossier.Catalogue,
	data *dossier.Data, s *sign.Signer, signed bool, opts ReportOptions, lang string,
	start, end int64, now time.Time, send mailSendFunc, sum ReportSummary, stdout io.Writer) (ReportSummary, error) {
	wantHTML := opts.HTMLPath != "" || (!opts.JSONSummary && opts.CSVDir == "" && !opts.SendEmail)
	if wantHTML {
		b, err := dossier.Render(ctx, cat, lang, data)
		if err != nil {
			return sum, err
		}
		if signed {
			b = s.Seal(b, sign.HTML)
		}
		if err := writeHTMLOutput(opts.HTMLPath, b, stdout); err != nil {
			return sum, err
		}
		sum.HTMLPath = opts.HTMLPath
	}
	if opts.CSVDir != "" {
		if err := writeOfflineCSVs(ctx, st, src, s, signed, opts.CSVDir, start, end); err != nil {
			return sum, err
		}
		sum.CSVDir = opts.CSVDir
	}
	if opts.SendEmail {
		if err := sendCLIMail(ctx, cat, mailConf{p}, st, src, lang, start, end, now, send); err != nil {
			return sum, err
		}
		sum.EmailSent = true
	}
	return sum, nil
}

func writeOfflineCSVs(ctx context.Context, st *sqlite.Store, src ispConf, s *sign.Signer, signed bool, dir string, start, end int64) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	for _, kind := range csvKinds() {
		var buf bytes.Buffer
		if err := writeCSV(ctx, st, src, kind, start, end, &buf); err != nil {
			return err
		}
		out := buf.Bytes()
		if signed {
			out = s.Seal(out, sign.CSV)
		}
		if err := os.WriteFile(filepath.Join(dir, kind+".csv"), out, 0o640); err != nil { // #nosec G304 G306 -- owner-requested CLI report output
			return err
		}
	}
	return nil
}

func writeHTMLOutput(path string, b []byte, stdout io.Writer) error {
	if path == "" || path == "-" {
		_, err := stdout.Write(b)
		return err
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	return os.WriteFile(path, b, 0o640) // #nosec G304 G306 -- owner-requested CLI report output
}

func writeJSONLine(out io.Writer, v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return 1
	}
	if _, err := out.Write(append(b, '\n')); err != nil {
		return 1
	}
	return 0
}
