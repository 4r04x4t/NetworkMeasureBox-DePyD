package log

import "math/bits"

// Rotation budget (F-04c 3.6.5; brief 3.5.3, O-F04-327): a pure function shared with the
// installer (P-11) and the storage guard (C-08), integer arithmetic only, so its vectors are
// byte-identical everywhere (spec/vectors/log/budget.json, T-C03-10, T-C03-62).
const (
	SharePct       = 40        // the log files' share of their file system
	ShareMixedPct  = 20        // while Python's developer log shares the file system (mixed state)
	FileMinBytes   = 256 << 10 // the smallest file the budget gives
	shrunkBackups  = 2         // at most this many copies once the budget shrinks the rotation
	OversizedBytes = 1 << 20   // log.purge scope oversized empties an active file above this
)

// Reasons a sink is off (status file_off, the log_file_off line).
const (
	OffFsUnknown    = "fs_unknown"    // the size of LOG is not known
	OffTooSmall     = "too_small"     // 40 % divided by the writers is below one 256 KiB file
	OffPersistentFS = "persistent_fs" // LOG is not on a RAM file system (Q4, provisional)
	OffNoRoot       = "no_root"       // the path table has no LOG (or PERSIST) root
	OffDisabled     = "disabled"      // [logging] file_enabled = false
)

// FsSize is the size of a file system as statvfs reports it; Known is false when statvfs
// failed, reported 0 blocks or a size that overflows.
type FsSize struct {
	TotalBytes uint64
	Known      bool
}

// FsSizeOf computes the size from statvfs's f_frsize and f_blocks, whose Go types differ by
// architecture (Frsize is int32 on linux/arm and linux/mips, int64 on amd64; Blocks is uint64),
// with an overflow check (brief 5.4).
func FsSizeOf(frsize int64, blocks uint64) FsSize {
	if frsize <= 0 || blocks == 0 {
		return FsSize{}
	}
	hi, lo := bits.Mul64(uint64(frsize), blocks)
	if hi != 0 {
		return FsSize{}
	}
	return FsSize{TotalBytes: lo, Known: true}
}

// BudgetResult is the rotation the budget allows.
type BudgetResult struct {
	FileBytes int64
	Backups   int
	Enabled   bool
	OffReason string
}

// MixedShare is share_pct (brief 3.5.3, review round 2 finding 8): 20 while the bridge state
// lists a Python unit and LOG shares one file system with Python's /var/log/nmb, so both
// together stay at 60 % and the guard's 20 % free holds; 40 otherwise.
func MixedShare(pythonUnits int, sameFS bool) int {
	if pythonUnits > 0 && sameFS {
		return ShareMixedPct
	}
	return SharePct
}

// Budget fits max_bytes × (backups + 1) to share_pct of the file system divided by the writers:
// kept when it fits; otherwise at most two copies, then fewer, each file at least 256 KiB and at
// most max_bytes; off with too_small when not even one such file fits, and off with fs_unknown
// when the size is unknown or there is no writer. Never a file below 256 KiB, never above the
// share.
func Budget(fs FsSize, writers int, maxBytes int64, backups, sharePct int) BudgetResult {
	if !fs.Known || fs.TotalBytes == 0 || writers <= 0 || maxBytes <= 0 || backups < 0 || sharePct <= 0 {
		return BudgetResult{OffReason: OffFsUnknown}
	}
	share := uint64(sharePct) // #nosec G115 -- checked above: positive
	budget := (fs.TotalBytes/100*share + fs.TotalBytes%100*share/100) / uint64(writers)
	mb := uint64(maxBytes)
	if want, hi := mulSat(mb, uint64(backups)+1); !hi && want <= budget {
		return BudgetResult{FileBytes: maxBytes, Backups: backups, Enabled: true}
	}
	for b := min(backups, shrunkBackups); b >= 0; b-- {
		size := budget / uint64(b+1)
		if size >= FileMinBytes {
			return BudgetResult{FileBytes: int64(min(size, mb)), Backups: b, Enabled: true} // #nosec G115 -- at most maxBytes
		}
	}
	return BudgetResult{OffReason: OffTooSmall}
}

// mulSat multiplies and reports an overflow.
func mulSat(a, b uint64) (uint64, bool) {
	hi, lo := bits.Mul64(a, b)
	return lo, hi != 0
}

// TailCap is the persistent tail's cap per component for both generations together (brief 3.5.4,
// O-F04-326): min(256 KiB, ⌊1 MiB / n⌋ rounded down to 4 KiB), n the components that keep a tail
// on the target, so 1 MiB in all always holds and the floor of 32 KiB holds while n ≤ 32. A
// target with more than 32 tail keepers is refused (vector log/tail-cap-32; speccheck refuses
// such a unit list).
func TailCap(n int) (int64, bool) {
	if n > 32 {
		return 0, false
	}
	n = max(n, 1)
	c := int64(1<<20) / int64(n) / 4096 * 4096
	return min(c, 256<<10), true
}
