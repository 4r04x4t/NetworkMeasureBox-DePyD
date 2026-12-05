//go:build !router

package fulld

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"

	"nmb/internal/ipc"
	"nmb/internal/web/api/devlog"
)

// The bot's /diag, /ai and /llm (package GAPS-4; Python's LLM diagnostic bundle): diag.markdown
// makes the same scrubbed Markdown the web's /api/dev/diagnostics.md serves and keeps it in the
// report cache under a random token; the bot reads it with report.part. Without the web area's
// scrubber nothing is made (fail closed).

func (h *History) makeDiag(ctx context.Context, _ *ipc.Request) (any, error) {
	text, ok := h.md.text(ctx)
	if !ok || text == "" {
		return nil, ipc.NewError(ipc.CodeUnavailable, "the diagnostics could not be made")
	}
	tok := make([]byte, tokenBytes)
	if _, err := rand.Read(tok); err != nil {
		return nil, ipc.NewError(ipc.CodeInternal, "no random token")
	}
	b := []byte(text)
	sum := sha256.Sum256(b)
	m := ReportMade{Token: hex.EncodeToString(tok), Name: devlog.MarkdownName, Size: len(b), SHA256: hex.EncodeToString(sum[:])}
	c := &h.reports
	c.mu.Lock()
	c.token, c.name, c.data, c.at = m.Token, m.Name, b, h.clk.Wall()
	c.mu.Unlock()
	return m, nil
}
