//go:build !router

package fulld

import "testing"

// HEAL-STORE: stored [storage] keys are shown as stored; not set or out of range is absent.
func TestStorageSettings(t *testing.T) {
	s := storageSettings(map[string]string{"storage.keep_days": "30", "storage.min_free_mb": "-1", "storage.auto_cleanup": "false"})
	if s.KeepDays == nil || *s.KeepDays != 30 || s.MinFreeMB != nil || s.AutoCleanup == nil || *s.AutoCleanup {
		t.Fatalf("%+v", s)
	}
	s = storageSettings(map[string]string{"storage.keep_days": "99999", "storage.auto_cleanup": "maybe"})
	if s.KeepDays != nil || s.AutoCleanup != nil {
		t.Fatalf("%+v", s)
	}
	if s := storageSettings(nil); s.KeepDays != nil || s.MinFreeMB != nil || s.AutoCleanup != nil {
		t.Fatalf("%+v", s)
	}
}
