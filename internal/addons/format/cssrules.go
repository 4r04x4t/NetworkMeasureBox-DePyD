package format

import (
	"bytes"
	"encoding/base64"
	"strings"
)

// The closed lists of the style sheet check (package P-09t).

func allowedAt(name string) bool {
	switch name {
	case "media", "supports", "keyframes", "container":
		return true
	}
	return false
}

// cssFunctions is the closed list of functions a theme may call (selector functions included).
func cssFunctions() []string {
	return []string{
		"var", "calc", "min", "max", "clamp", "rgb", "rgba", "hsl", "hsla", "hwb", "color-mix",
		"linear-gradient", "radial-gradient", "conic-gradient", "repeating-linear-gradient", "repeating-radial-gradient",
		"url", "translate", "translatex", "translatey", "rotate", "scale", "scalex", "scaley", "skew", "skewx", "skewy",
		"matrix", "polygon", "inset", "circle", "ellipse", "cubic-bezier", "steps", "repeat", "minmax", "fit-content",
		"drop-shadow", "blur", "brightness", "contrast", "grayscale", "saturate", "opacity", "hue-rotate", "invert", "sepia",
		"not", "is", "where", "has", "nth-child", "nth-of-type", "nth-last-child", "nth-last-of-type",
	}
}

func allowedFunction(name string) bool {
	for _, f := range cssFunctions() {
		if f == name {
			return true
		}
	}
	return false
}

// bannedWord: words that only old engines' script hooks use, in any case and any part of a word.
func bannedWord(lower string) bool {
	for _, w := range []string{"binding", "behavior", "expression", "javascript"} {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

// imageTypes are the data URI image types and the magic number their bytes start with.
type imageType struct{ mime, magic string }

func imageTypes() []imageType {
	return []imageType{
		{"image/png", "\x89PNG\r\n\x1a\n"},
		{"image/jpeg", "\xff\xd8\xff"},
		{"image/gif", "GIF8"},
		{"image/webp", "RIFF"},
	}
}

// dataImage checks a url() value: "data:<type>;base64,<data>" of a listed image type, strict
// base64, at most ImageLimit decoded bytes starting with the type's magic number (WebP also
// "WEBP" at byte 8). It returns the value re-encoded and the decoded size.
func dataImage(s string) (string, int, bool) {
	rest, ok := strings.CutPrefix(s, "data:")
	if !ok {
		return "", 0, false
	}
	mime, data, ok := strings.Cut(rest, ";base64,")
	if !ok || len(data) > (ImageLimit+2)/3*4 {
		return "", 0, false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil || len(raw) == 0 || len(raw) > ImageLimit {
		return "", 0, false
	}
	for _, it := range imageTypes() {
		if it.mime != mime || !bytes.HasPrefix(raw, []byte(it.magic)) {
			continue
		}
		if mime == "image/webp" && (len(raw) < 12 || string(raw[8:12]) != "WEBP") {
			return "", 0, false
		}
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw), len(raw), true
	}
	return "", 0, false
}
