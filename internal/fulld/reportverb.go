//go:build !router

package fulld

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/report/dossier"
	"nmb/internal/report/sign"
	"nmb/internal/routerd"
	"nmb/internal/web/api/report"
)

// The bot's /report (package R-03b): report.dossier makes the dossier of a window in the asked
// language and keeps it under a random token; report.part gives it in parts (an IPC answer frame
// holds 64 KiB). One document is kept, for reportKeep, so a bot that stops reading leaves
// nothing behind for long.

const (
	reportKeep    = 10 * time.Minute
	reportPart    = 32 << 10 // bytes per part (base64 in JSON: about 43 KiB)
	reportMax     = 8 << 20  // a document above this is not kept (Telegram takes 50 MB; the box stays small)
	reportTimeout = 2 * time.Minute
	tokenBytes    = 16
)

// reportCache is the one kept document.
type reportCache struct {
	mu    sync.Mutex
	token string
	name  string
	data  []byte
	at    time.Time
}

type reportArgs struct {
	Window string `json:"window"`
	Lang   string `json:"lang"`
}

// ReportMade is report.dossier's answer.
type ReportMade struct {
	Token  string `json:"token"`
	Name   string `json:"name"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

type partArgs struct {
	Token  string `json:"token"`
	Offset int    `json:"offset"`
}

// ReportPart is report.part's answer: bytes from the offset; Last when they end the document.
type ReportPart struct {
	Data []byte `json:"data"`
	Last bool   `json:"last"`
}

// Verbs are the report verbs (routerd asks a history for its verbs; root and the bot may call).
func (h *History) Verbs() []ipc.Verb {
	callers := ipc.Callers{Components: []string{routerd.RootComponent}}
	verbs := []ipc.Verb{
		{Spec: ipc.Spec{Name: routerd.VerbReport, Callers: callers}, Handle: h.makeReport},
		{Spec: ipc.Spec{Name: routerd.VerbReportPart, Callers: callers}, Handle: h.reportPart},
		{Spec: ipc.Spec{Name: routerd.VerbDiag, Callers: callers}, Handle: h.makeDiag},
		{Spec: ipc.Spec{Name: routerd.VerbLLM, Callers: callers, AnswerTimeout: llmVerbTimeout}, Handle: h.makeLLM},
	}
	if h.bot != nil {
		verbs = append(verbs, botConfVerb(*h.bot)) // package BOTCONF
	}
	verbs = append(verbs, h.upd...)   // package P-02
	verbs = append(verbs, h.botst...) // package BOTP
	return append(verbs, h.cliReportVerbs()...)
}

func (h *History) cacheReport(name string, b []byte) (ReportMade, error) {
	if len(b) > reportMax {
		return ReportMade{}, ipc.NewError(ipc.CodeUnavailable, "the report exceeds size limit")
	}
	tok := make([]byte, tokenBytes)
	if _, err := rand.Read(tok); err != nil {
		return ReportMade{}, ipc.NewError(ipc.CodeInternal, "no random token")
	}
	sum := sha256.Sum256(b)
	m := ReportMade{Token: hex.EncodeToString(tok), Name: name, Size: len(b), SHA256: hex.EncodeToString(sum[:])}
	c := &h.reports
	c.mu.Lock()
	c.token, c.name, c.data, c.at = m.Token, m.Name, b, h.clk.Wall()
	c.mu.Unlock()
	return m, nil
}

func (h *History) makeReportBounded(ctx context.Context, w, lang string, maxWin time.Duration) (ReportMade, error) {
	now := h.clk.Wall()
	start, end, ok := reportWindowMax(w, now, time.Local, maxWin)
	if !ok || !dossier.Known(lang) || h.db == nil {
		return ReportMade{}, ipc.NewError(ipc.CodeInvalid, "window or lang out of range")
	}
	cat, err := dossier.LoadCatalogue()
	if err != nil {
		return ReportMade{}, ipc.NewError(ipc.CodeInternal, "no texts")
	}
	ctx, cancel := h.clk.WithTimeout(ctx, reportTimeout)
	defer cancel()
	data, err := loadDossier(ctx, h.db, h.conf, start, end, now.UnixMilli())
	if err != nil {
		return ReportMade{}, ipc.NewError(ipc.CodeUnavailable, "the stored measurements cannot be read")
	}
	s, serr := h.key.Signer()
	if serr == nil {
		data.KeyFingerprint = s.Fingerprint()
	}
	b, err := dossier.Render(ctx, cat, lang, data)
	if err == nil && serr == nil {
		b = s.Seal(b, sign.HTML)
	}
	if err != nil {
		return ReportMade{}, ipc.NewError(ipc.CodeUnavailable, "the report could not be made")
	}
	return h.cacheReport(report.FileName(data.BoxID, start, end, lang), b)
}

func (h *History) makeReport(ctx context.Context, req *ipc.Request) (any, error) {
	var a reportArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	return h.makeReportBounded(ctx, a.Window, a.Lang, report.MaxWebWindow)
}

func (h *History) reportPart(_ context.Context, req *ipc.Request) (any, error) {
	var a partArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	c := &h.reports
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == "" || a.Token != c.token || h.clk.Wall().Sub(c.at) > reportKeep {
		c.token, c.data = "", nil
		return nil, ipc.NewError(ipc.CodeInvalid, "no such report")
	}
	if a.Offset < 0 || a.Offset > len(c.data) {
		return nil, ipc.NewError(ipc.CodeInvalid, "offset out of range")
	}
	end := min(a.Offset+reportPart, len(c.data))
	p := ReportPart{Data: c.data[a.Offset:end], Last: end == len(c.data)}
	if p.Last {
		c.token, c.data = "", nil // read once
	}
	return p, nil
}

// DayWindow is the report window "day" (package B11): the previous calendar day in the box's
// zone, 23, 24 or 25 hours at a DST change (brief R-03 4.15, R03-R07).
const DayWindow = "day"

// reportWindow is the window's start and end (ms): "day", else a window of report.ParseWindow
// (at most report.MaxWebWindow) ending now.
func reportWindow(w string, now time.Time, loc *time.Location) (start, end int64, ok bool) {
	return reportWindowMax(w, now, loc, report.MaxWebWindow)
}

func reportWindowMax(w string, now time.Time, loc *time.Location, maxWin time.Duration) (start, end int64, ok bool) {
	if w == DayWindow {
		l := now.In(loc)
		today := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
		return today.AddDate(0, 0, -1).UnixMilli(), today.UnixMilli(), true
	}
	d, ok := report.ParseWindow(w, maxWin)
	if !ok {
		return 0, 0, false
	}
	return now.UnixMilli() - d.Milliseconds(), now.UnixMilli(), true
}
