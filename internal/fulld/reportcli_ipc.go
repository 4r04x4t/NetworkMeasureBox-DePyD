//go:build !router

package fulld

import (
	"bytes"
	"context"
	"slices"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/mail"
	"nmb/internal/report/dossier"
	"nmb/internal/report/sign"
	"nmb/internal/routerd"
	"nmb/internal/web/api/report"
)

// Root-only IPC verbs supporting live nmb-cli report exports up to MaxCLIWindow.
const (
	MaxCLIWindow         = 365 * 24 * time.Hour
	verbReportCLIDossier = "report.cli_dossier"
	verbReportCSV        = "report.csv"
	verbReportSummary    = "report.summary"
	verbReportEmail      = "report.email"
)

type csvArgs struct {
	Window string `json:"window"`
	Kind   string `json:"kind"`
}

type emailDone struct {
	Sent bool `json:"sent"`
}

func (h *History) cliReportVerbs() []ipc.Verb {
	callers := ipc.Callers{Components: []string{routerd.RootComponent}}
	return []ipc.Verb{
		{Spec: ipc.Spec{Name: verbReportCLIDossier, Callers: callers, AnswerTimeout: reportTimeout}, Handle: h.makeCLIDossier},
		{Spec: ipc.Spec{Name: verbReportCSV, Callers: callers, AnswerTimeout: reportTimeout}, Handle: h.makeReportCSV},
		{Spec: ipc.Spec{Name: verbReportSummary, Callers: callers, AnswerTimeout: reportTimeout}, Handle: h.makeReportSummary},
		{Spec: ipc.Spec{Name: verbReportEmail, Callers: callers, AnswerTimeout: reportTimeout}, Handle: h.sendReportEmail},
	}
}

func (h *History) makeCLIDossier(ctx context.Context, req *ipc.Request) (any, error) {
	var a reportArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	w, lang := defaultWinLang(a.Window, a.Lang)
	return h.makeReportBounded(ctx, w, lang, MaxCLIWindow)
}

func (h *History) makeReportCSV(ctx context.Context, req *ipc.Request) (any, error) {
	var a csvArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	if a.Window == "" {
		a.Window = "7d"
	}
	now := h.clk.Wall()
	start, end, ok := reportWindowMax(a.Window, now, time.Local, MaxCLIWindow)
	if !ok || !slices.Contains(csvKinds(), a.Kind) || h.db == nil {
		return nil, ipc.NewError(ipc.CodeInvalid, "window or kind out of range")
	}
	ctx, cancel := h.clk.WithTimeout(ctx, reportTimeout)
	defer cancel()
	var buf bytes.Buffer
	if err := writeCSV(ctx, h.db, h.conf, a.Kind, start, end, &buf); err != nil {
		return nil, ipc.NewError(ipc.CodeUnavailable, "the stored measurements cannot be read")
	}
	out := buf.Bytes()
	if s, err := h.key.Signer(); err == nil {
		out = s.Seal(out, sign.CSV)
	}
	return h.cacheReport(a.Kind+".csv", out)
}

func (h *History) makeReportSummary(ctx context.Context, req *ipc.Request) (any, error) {
	var a reportArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	w, lang := defaultWinLang(a.Window, a.Lang)
	now := h.clk.Wall()
	start, end, ok := reportWindowMax(w, now, time.Local, MaxCLIWindow)
	if !ok || !dossier.Known(lang) || h.db == nil {
		return nil, ipc.NewError(ipc.CodeInvalid, "window or lang out of range")
	}
	cat, err := dossier.LoadCatalogue()
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInternal, "no texts")
	}
	ctx, cancel := h.clk.WithTimeout(ctx, reportTimeout)
	defer cancel()
	data, err := loadDossier(ctx, h.db, h.conf, start, end, now.UnixMilli())
	if err != nil {
		return nil, ipc.NewError(ipc.CodeUnavailable, "the stored measurements cannot be read")
	}
	sum, err := summaryOf(cat, w, lang, data, "live")
	if err != nil {
		return nil, ipc.NewError(ipc.CodeUnavailable, "summary failed")
	}
	return sum, nil
}

func (h *History) sendReportEmail(ctx context.Context, req *ipc.Request) (any, error) {
	var a reportArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	w, lang := defaultWinLang(a.Window, a.Lang)
	now := h.clk.Wall()
	start, end, ok := reportWindowMax(w, now, time.Local, MaxCLIWindow)
	if !ok || !dossier.Known(lang) || h.db == nil {
		return nil, ipc.NewError(ipc.CodeInvalid, "window or lang out of range")
	}
	cat, err := dossier.LoadCatalogue()
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInternal, "no texts")
	}
	ctx, cancel := h.clk.WithTimeout(ctx, reportTimeout)
	defer cancel()
	if err := sendCLIMail(ctx, cat, h.mail, h.db, h.conf, lang, start, end, now, mail.Send); err != nil {
		return nil, ipc.NewError(ipc.CodeUnavailable, err.Error())
	}
	return emailDone{Sent: true}, nil
}

func defaultWinLang(w, lang string) (string, string) {
	if w == "" {
		w = "7d"
	}
	if lang == "" {
		lang = "en"
	}
	return w, lang
}

func csvKinds() []string {
	return []string{report.KindPing, report.KindSpeed, report.KindOutages, report.KindSpeedDetailed, report.KindEvents}
}
