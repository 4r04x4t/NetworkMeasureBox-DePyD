package nmbdctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"time"

	"nmb/internal/bot/watch"
	"nmb/internal/ipc"
)

// The report verbs (internal/routerd/botverbs_general.go; a test keeps the names equal).
const (
	VerbReport     = "report.dossier"
	VerbReportPart = "report.part"
	VerbDiag       = "diag.markdown"
	VerbLLM        = "diag.llm"
)

// Report bounds: the document's size (tgapi.MaxDocument), the parts read, the wait for nmbd to
// make it.
const (
	maxReportBytes = 8 << 20
	maxReportParts = 512
	reportTimeout  = 3 * time.Minute
)

var (
	tokenForm = regexp.MustCompile(`^[0-9a-f]{32}$`)
	nameForm  = regexp.MustCompile(`^nmb-dossier_[A-Za-z0-9._-]{1,120}\.html$`)
	hashForm  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	diagForm  = regexp.MustCompile(`^nmb-diagnostics\.md$`)
	llmForm   = regexp.MustCompile(`^nmb-llm-summary\.md$`)
)

// Report asks nmbd for the SLA dossier of the window ("24h", "7d", "31d") in lang and reads it
// in parts. The answer's size, name and hash are checked; the bytes are nmbd's.
func (l Link) Report(ctx context.Context, window, lang string) ([]byte, string, error) {
	return l.document(ctx, VerbReport, struct {
		Window string `json:"window"`
		Lang   string `json:"lang"`
	}{window, lang}, nameForm)
}

// Diagnostics asks nmbd for the diagnostics Markdown (package GAPS-4) and reads it in parts as
// Report does.
func (l Link) Diagnostics(ctx context.Context) ([]byte, string, error) {
	return l.document(ctx, VerbDiag, struct{}{}, diagForm)
}

// LLM asks nmbd for a fresh AI summary (package LLMB) and reads it in parts as Report does.
func (l Link) LLM(ctx context.Context) ([]byte, string, error) {
	return l.document(ctx, VerbLLM, struct{}{}, llmForm)
}

// document makes one document with verb and reads it with report.part; its name must match form.
func (l Link) document(ctx context.Context, verb string, args any, form *regexp.Regexp) ([]byte, string, error) {
	cl, err := l.dial(ctx, []ipc.Spec{{Name: verb, AnswerTimeout: reportTimeout}, {Name: VerbReportPart, AnswerTimeout: runTimeout}})
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = cl.Close() }()
	var made struct {
		Token  string `json:"token"`
		Name   string `json:"name"`
		Size   int    `json:"size"`
		SHA256 string `json:"sha256"`
	}
	if err := cl.Call(ctx, verb, args, &made); err != nil {
		return nil, "", callError(err)
	}
	if !tokenForm.MatchString(made.Token) || !form.MatchString(made.Name) || !hashForm.MatchString(made.SHA256) ||
		made.Size < 1 || made.Size > maxReportBytes {
		return nil, "", ErrBadAnswer
	}
	out, err := readParts(ctx, cl, made.Token, made.Size)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(out)
	if len(out) != made.Size || hex.EncodeToString(sum[:]) != made.SHA256 {
		return nil, "", ErrBadAnswer
	}
	return out, made.Name, nil
}

// readParts reads the made report's parts, at most size bytes in all.
func readParts(ctx context.Context, cl *ipc.Client, token string, size int) ([]byte, error) {
	out := make([]byte, 0, size)
	for range maxReportParts {
		var p struct {
			Data []byte `json:"data"`
			Last bool   `json:"last"`
		}
		if err := cl.Call(ctx, VerbReportPart, struct {
			Token  string `json:"token"`
			Offset int    `json:"offset"`
		}{token, len(out)}, &p); err != nil {
			return nil, callError(err)
		}
		if len(p.Data) == 0 && !p.Last || len(out)+len(p.Data) > size {
			return nil, ErrBadAnswer
		}
		out = append(out, p.Data...)
		if p.Last {
			break
		}
	}
	return out, nil
}

// VerbBotSettings is nmbd's bot settings verb (internal/routerd/botverbs_general.go).
const VerbBotSettings = "bot.settings"

// maxBotSettings bounds the answer's keys and texts.
const (
	maxBotKeys  = 16
	maxBotValue = 64
)

// BotSettings asks nmbd for the bot's settings set from the web page or the CLI (package
// BOTCONF): the set keys and their texts, bounded; nmbd has checked them.
func (l Link) BotSettings(ctx context.Context) (map[string]string, error) {
	cl, err := l.dial(ctx, []ipc.Spec{{Name: VerbBotSettings, AnswerTimeout: runTimeout}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = cl.Close() }()
	var ans struct {
		Values map[string]string `json:"values"`
	}
	if err := cl.Call(ctx, VerbBotSettings, nil, &ans); err != nil {
		return nil, callError(err)
	}
	if len(ans.Values) > maxBotKeys {
		return nil, ErrBadAnswer
	}
	for k, v := range ans.Values {
		if len(k) > maxBotValue || len(v) > maxBotValue {
			return nil, ErrBadAnswer
		}
	}
	if ans.Values == nil {
		ans.Values = map[string]string{}
	}
	return ans.Values, nil
}

// VerbPaused is nmbd's list of engines in a refusal pause (runner.VerbPaused).
const VerbPaused = "speed.paused"

// maxPaused bounds the answer's list (the general build has five engines).
const maxPaused = 16

// Paused is one engine in a refusal pause: its code, when the pause ends and why.
type Paused struct {
	Engine  string    `json:"engine"`
	UntilMs int64     `json:"until_ms"`
	Reason  string    `json:"reason"`
	Until   time.Time `json:"-"`
}

// Paused asks nmbd which engines are in a refusal pause. Codes that are not plain words and
// ends that are not positive are refused as a bad answer.
func (l Link) Paused(ctx context.Context) ([]Paused, error) {
	cl, err := l.dial(ctx, []ipc.Spec{{Name: VerbPaused, AnswerTimeout: runTimeout}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = cl.Close() }()
	var ans struct {
		Paused []Paused `json:"paused"`
	}
	if err := cl.Call(ctx, VerbPaused, nil, &ans); err != nil {
		return nil, callError(err)
	}
	if len(ans.Paused) > maxPaused {
		return nil, ErrBadAnswer
	}
	for i := range ans.Paused {
		p := &ans.Paused[i]
		if !watch.Code(p.Engine) || !watch.Code(p.Reason) || p.UntilMs <= 0 {
			return nil, ErrBadAnswer
		}
		p.Until = time.UnixMilli(p.UntilMs).UTC()
	}
	return ans.Paused, nil
}
