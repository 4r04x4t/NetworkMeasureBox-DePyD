package tg

import (
	"io"
	"strconv"
	"unicode/utf8"

	"nmb/internal/bot/secret"
)

// Host is the one server (the Host header; internal/bot/tlsdial dials the same name).
const Host = "api.telegram.org"

// userAgent is the fixed User-Agent (brief 5.6).
const userAgent = "NetworkMeasureBox"

// The methods used (Bot API 10.5, read 2026-11-30).
const (
	methodSend    = "sendMessage"
	methodUpdates = "getUpdates"
)

// MaxTextBytes is the longest message text sent (brief 5.5; Telegram's own limit is 4,096
// characters): a longer one is refused before anything is written.
const MaxTextBytes = 1024

// writeRequest writes one request: "POST /bot<token>/<method>" with a JSON body. This function
// is the only place where the token's bytes are read (secret.Token.AppendPath); the buffer that
// held them is cleared after the write, whatever the write did.
func writeRequest(w io.Writer, token secret.Token, method string, body []byte) error {
	buf := make([]byte, 0, 256+len(body))
	buf = append(buf, "POST /bot"...)
	buf = token.AppendPath(buf)
	buf = append(buf, '/')
	buf = append(buf, method...)
	buf = append(buf, " HTTP/1.1\r\nHost: "+Host+"\r\nUser-Agent: "+userAgent+"\r\nContent-Type: application/json\r\nContent-Length: "...)
	buf = strconv.AppendInt(buf, int64(len(body)), 10)
	buf = append(buf, "\r\n\r\n"...)
	buf = append(buf, body...)
	_, err := w.Write(buf)
	clear(buf)
	return err
}

// sendBody is the body of sendMessage: the chat, the text as plain text (no parse_mode, so no
// markup of the text is read by Telegram) and link previews off.
func sendBody(chatID int64, text string) []byte {
	b := append([]byte(`{"chat_id":`), strconv.AppendInt(nil, chatID, 10)...)
	b = appendText(append(b, `,"text":`...), text)
	return append(b, `,"link_preview_options":{"is_disabled":true}}`...)
}

// updatesBody is the body of the one getUpdates of --pair (brief 5.2): no offset, so nothing is
// confirmed or lost; no waiting; messages only.
func updatesBody(limit int) []byte {
	b := append([]byte(`{"timeout":0,"limit":`), strconv.AppendInt(nil, int64(limit), 10)...)
	return append(b, `,"allowed_updates":["message"]}`...)
}

// appendText appends s as a JSON string: quotes, backslashes and control characters escaped,
// bytes that are not UTF-8 replaced by U+FFFD.
func appendText(b []byte, s string) []byte {
	const hex = "0123456789abcdef"
	b = append(b, '"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b = append(b, '\\', byte(r))
		case r < 0x20 || r == 0x7f:
			b = append(b, '\\', 'u', '0', '0', hex[r>>4], hex[r&0xf])
		default:
			b = utf8.AppendRune(b, r)
		}
	}
	return append(b, '"')
}
