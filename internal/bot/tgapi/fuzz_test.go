package tgapi

import (
	"encoding/json"
	"testing"
)

// The updates parser takes any bytes without a panic; what it accepts has growing ids in range.
func FuzzDecodeUpdates(f *testing.F) {
	f.Add([]byte(`[{"update_id":1,"message":{"message_id":1,"date":1,"chat":{"id":1,"type":"private"},"text":"/x"}}]`))
	f.Add([]byte(`[{"update_id":2},{"update_id":1}]`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		ups, err := decodeUpdates(json.RawMessage(data))
		if err != nil {
			return
		}
		last := int64(-1)
		for _, u := range ups {
			if u.ID <= last || u.ID > maxSafeID {
				t.Fatalf("accepted id %d after %d", u.ID, last)
			}
			last = u.ID
		}
	})
}
