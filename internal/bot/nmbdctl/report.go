package nmbdctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"time"

	"nmb/internal/ipc"
)

// The report verbs (internal/routerd/botverbs_general.go; a test keeps the names equal).
const (
	VerbReport     = "report.dossier"
	VerbReportPart = "report.part"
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
)

// Report asks nmbd for the SLA dossier of the window ("24h", "7d", "31d") in lang and reads it
// in parts. The answer's size, name and hash are checked; the bytes are nmbd's.
func (l Link) Report(ctx context.Context, window, lang string) ([]byte, string, error) {
	cl, err := l.dial(ctx, []ipc.Spec{{Name: VerbReport, AnswerTimeout: reportTimeout}, {Name: VerbReportPart, AnswerTimeout: runTimeout}})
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
	if err := cl.Call(ctx, VerbReport, struct {
		Window string `json:"window"`
		Lang   string `json:"lang"`
	}{window, lang}, &made); err != nil {
		return nil, "", callError(err)
	}
	if !tokenForm.MatchString(made.Token) || !nameForm.MatchString(made.Name) || !hashForm.MatchString(made.SHA256) ||
		made.Size < 1 || made.Size > maxReportBytes {
		return nil, "", ErrBadAnswer
	}
	out := make([]byte, 0, made.Size)
	for range maxReportParts {
		var p struct {
			Data []byte `json:"data"`
			Last bool   `json:"last"`
		}
		if err := cl.Call(ctx, VerbReportPart, struct {
			Token  string `json:"token"`
			Offset int    `json:"offset"`
		}{made.Token, len(out)}, &p); err != nil {
			return nil, "", callError(err)
		}
		if len(p.Data) == 0 && !p.Last || len(out)+len(p.Data) > made.Size {
			return nil, "", ErrBadAnswer
		}
		out = append(out, p.Data...)
		if p.Last {
			break
		}
	}
	sum := sha256.Sum256(out)
	if len(out) != made.Size || hex.EncodeToString(sum[:]) != made.SHA256 {
		return nil, "", ErrBadAnswer
	}
	return out, made.Name, nil
}
