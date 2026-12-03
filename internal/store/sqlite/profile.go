package sqlite

import "time"

// Profile is the memory profile's tuning of the store (F-04b 3.2 last paragraph; brief 2.2):
// the figures of nmb/common/memory.py@ad3758c:109-159 until the owner answers F-04b Q8 and
// C-08's Effective(cfg, mem) replaces this table.
type Profile struct {
	Name              string
	CacheKiB          int64
	MmapBytes         int64
	WALAutoCheckpoint int64
	JournalSizeLimit  int64
	CapBytes          int64
	TempStoreMemory   bool
}

// Profiles are the three profiles of the Python code, by name.
var Profiles = map[string]Profile{
	"low":         {Name: "low", CacheKiB: 4096, MmapBytes: 16 << 20, WALAutoCheckpoint: 500, JournalSizeLimit: 8 << 20, CapBytes: 48 << 20},
	"standard":    {Name: "standard", CacheKiB: 16384, MmapBytes: 64 << 20, WALAutoCheckpoint: 1000, JournalSizeLimit: 16 << 20, CapBytes: 96 << 20, TempStoreMemory: true},
	"performance": {Name: "performance", CacheKiB: 65536, MmapBytes: 256 << 20, WALAutoCheckpoint: 2000, JournalSizeLimit: 32 << 20, CapBytes: 192 << 20, TempStoreMemory: true},
}

// Fixed settings of every store (F-04b 3.2, brief 2.14).
const (
	PageSize       = 4096
	AppID          = 0x4E4D4231
	SchemaVersion  = 2
	BusyTimeout    = 5000 * time.Millisecond
	ReadPoolSize   = 3
	ReaderCacheKiB = 2048
	WriterQueue    = 4096
	TxBudget       = 250 * time.Millisecond
	TxMaxRows      = 1000
	LiveName       = "live.db"
)
