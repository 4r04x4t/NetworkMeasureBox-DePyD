package tgapi

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/textproto"
	"strconv"
	"time"

	"nmb/internal/bot/tg"
)

// Document limits: a document the box sends (the SLA dossier, package R-03b) is at most
// MaxDocument bytes (Telegram's bots take 50 MB; the box keeps it far smaller); its name is
// [A-Za-z0-9._-] only.
const (
	MaxDocument     = 8 << 20
	maxDocName      = 128
	documentTimeout = 2 * time.Minute
)

func docNameOK(n string) bool {
	if n == "" || len(n) > maxDocName || n[0] == '.' {
		return false
	}
	for _, c := range n {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// SendDocument sends one file with a plain caption (sendDocument, multipart).
func (c *Client) SendDocument(ctx context.Context, chatID int64, name, caption string, data []byte) tg.Result {
	if !docNameOK(name) || len(data) == 0 || len(data) > MaxDocument || (caption != "" && checkText(caption) != nil) {
		return tg.Result{Outcome: tg.BadAnswer}
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	if caption != "" {
		_ = w.WriteField("caption", caption)
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="document"; filename="`+name+`"`)
	h.Set("Content-Type", "text/html; charset=utf-8")
	part, err := w.CreatePart(h)
	if err != nil {
		return tg.Result{Outcome: tg.BadAnswer}
	}
	_, _ = part.Write(data)
	if w.Close() != nil {
		return tg.Result{Outcome: tg.BadAnswer}
	}
	return c.post(ctx, "sendDocument", w.FormDataContentType(), body.Bytes(), documentTimeout).Result
}
