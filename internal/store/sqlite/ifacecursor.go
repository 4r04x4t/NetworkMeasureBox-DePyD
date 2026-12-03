package sqlite

import (
	"strings"

	"nmb/internal/store"
)

// decodeIfaceCursor reads "<ms>:<iface>"; "" is the first page.
func decodeIfaceCursor(c store.Cursor) (ts int64, iface string, more bool, err error) {
	if c == "" {
		return 0, "", false, nil
	}
	head, name, ok := strings.Cut(string(c), ":")
	if !ok || store.Token(name, 16) != nil {
		return 0, "", false, store.Invalid("cursor")
	}
	v, _, err := decodeCursor(store.Cursor(head), 1)
	if err != nil {
		return 0, "", false, err
	}
	return v[0], name, true, nil
}
