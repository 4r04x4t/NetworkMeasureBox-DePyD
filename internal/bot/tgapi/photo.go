package tgapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"strconv"

	"nmb/internal/bot/tg"
)

// Limits of a photo (brief N-13 4.10: a QR code of a client profile).
const (
	maxPhoto   = 512 << 10
	maxCaption = 1024
	photoCall  = 30 // seconds: an upload takes longer than a text
)

// SendPhoto uploads a PNG with a caption and an inline keyboard. The message is protected:
// Telegram's clients do not forward or save it. The answer's message id is returned so the
// message can be deleted later; nothing of the image is kept here.
func (c *Client) SendPhoto(ctx context.Context, chatID int64, png []byte, caption string, kb Keyboard) (int64, tg.Result) {
	if len(png) == 0 || len(png) > maxPhoto || len([]rune(caption)) > maxCaption || !kb.valid() {
		return 0, tg.Result{Outcome: tg.BadAnswer}
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	_ = w.WriteField("caption", caption)
	_ = w.WriteField("protect_content", "true")
	if len(kb) > 0 {
		m, _ := json.Marshal(struct {
			Inline Keyboard `json:"inline_keyboard"`
		}{kb})
		_ = w.WriteField("reply_markup", string(m))
	}
	part, err := w.CreateFormFile("photo", "qr.png")
	if err != nil {
		return 0, tg.Result{Outcome: tg.BadAnswer}
	}
	_, _ = part.Write(png)
	if w.Close() != nil {
		return 0, tg.Result{Outcome: tg.BadAnswer}
	}
	r := c.post(ctx, "sendPhoto", w.FormDataContentType(), buf.Bytes(), photoCall*1e9)
	clear(buf.Bytes())
	var m struct {
		ID int64 `json:"message_id"`
	}
	if r.Outcome == tg.OK && (json.Unmarshal(r.result, &m) != nil || m.ID <= 0) {
		r.Outcome = tg.BadAnswer
	}
	return m.ID, r.Result
}

// DeleteMessage deletes one of the bot's messages.
func (c *Client) DeleteMessage(ctx context.Context, chatID, messageID int64) tg.Result {
	if messageID <= 0 {
		return tg.Result{Outcome: tg.BadAnswer}
	}
	return c.call(ctx, "deleteMessage", struct {
		ChatID int64 `json:"chat_id"`
		ID     int64 `json:"message_id"`
	}{chatID, messageID}, callTimeout).Result
}
