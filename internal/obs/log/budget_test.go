package log

import (
	"encoding/json"
	"math"
	"math/big"
	"testing"
)

// budgetInput is the input of op budget.
type budgetInput struct {
	FsBytes  uint64 `json:"fs_bytes"`
	FsKnown  bool   `json:"fs_known"`
	Writers  int    `json:"writers"`
	MaxBytes int64  `json:"max_bytes"`
	Backups  int    `json:"backups"`
	SharePct int    `json:"share_pct"`
}

// withinShare: the files of one writer fit its part of the share (big.Int: no conversion can
// wrap).
func (in budgetInput) withinShare(r BudgetResult) bool {
	files := new(big.Int).Mul(big.NewInt(r.FileBytes), big.NewInt(int64(r.Backups)+1))
	share := new(big.Int).Mul(new(big.Int).SetUint64(in.FsBytes), big.NewInt(int64(in.SharePct)))
	share.Quo(share, big.NewInt(100))
	share.Quo(share, big.NewInt(int64(in.Writers)))
	return files.Cmp(share) <= 0
}

// T-C03-10 (T-LOG-5): the budget vectors of spec/vectors/log/budget.json, Python's cases among
// them (the unknown size marked python_wrong, PF-32).
func TestBudgetVectors(t *testing.T) {
	for _, v := range loadVectors(t, "budget.json", "budget") {
		var in budgetInput
		var want struct {
			Enabled   bool   `json:"enabled"`
			FileBytes int64  `json:"file_bytes"`
			Backups   int    `json:"backups"`
			Off       string `json:"off"`
		}
		if json.Unmarshal(v.Input, &in) != nil || json.Unmarshal(v.Expect, &want) != nil {
			t.Fatalf("%s: bad vector", v.ID)
		}
		got := Budget(FsSize{TotalBytes: in.FsBytes, Known: in.FsKnown}, in.Writers, in.MaxBytes, in.Backups, in.SharePct)
		if got.Enabled != want.Enabled || got.FileBytes != want.FileBytes || got.Backups != want.Backups ||
			got.OffReason != want.Off {
			t.Errorf("%s: %s\n got %+v\nwant %+v", v.ID, v.Desc, got, want)
		}
		if got.Enabled && (got.FileBytes < FileMinBytes || !in.withinShare(got)) {
			t.Errorf("%s: %+v leaves the share or the floor", v.ID, got)
		}
	}
}

// T-C03-10 and T-C03-62: the size from statvfs on the 32-bit field types, with the overflow
// check (brief 5.4).
func TestFsSizeOf(t *testing.T) {
	var frsize32 int32 = 4096 // Frsize is int32 on linux/arm and linux/mips
	if got := FsSizeOf(int64(frsize32), 12288); got != (FsSize{TotalBytes: 48 << 20, Known: true}) {
		t.Errorf("48 MiB: %+v", got)
	}
	for _, c := range []struct {
		frsize int64
		blocks uint64
	}{{0, 10}, {-1, 10}, {4096, 0}, {math.MaxInt64, math.MaxUint64}, {4096, math.MaxUint64}} {
		if got := FsSizeOf(c.frsize, c.blocks); got.Known {
			t.Errorf("frsize %d blocks %d: %+v, want unknown", c.frsize, c.blocks, got)
		}
	}
}

// T-C03-93 (review round 2, finding 8): the mixed state's share.
func TestMixedShare(t *testing.T) {
	cases := []struct {
		units  int
		same   bool
		expect int
	}{{1, true, 20}, {2, true, 20}, {1, false, 40}, {0, true, 40}, {0, false, 40}}
	for _, c := range cases {
		if got := MixedShare(c.units, c.same); got != c.expect {
			t.Errorf("python units %d, one file system %v: %d, want %d", c.units, c.same, got, c.expect)
		}
	}
}

// T-C03-17 (part): the tail caps of spec/vectors/log/tail-cap.json, the refusal of 33 keepers.
func TestTailCapVectors(t *testing.T) {
	for _, v := range loadVectors(t, "tail-cap.json", "tail_cap") {
		var in struct {
			Keepers int `json:"keepers"`
		}
		var want struct {
			Cap     int64 `json:"cap"`
			Refused bool  `json:"refused"`
		}
		if json.Unmarshal(v.Input, &in) != nil || json.Unmarshal(v.Expect, &want) != nil {
			t.Fatalf("%s: bad vector", v.ID)
		}
		got, ok := TailCap(in.Keepers)
		if ok == want.Refused || ok && got != want.Cap {
			t.Errorf("%s: cap %d ok %v, want %+v", v.ID, got, ok, want)
		}
		if ok && (got*int64(in.Keepers) > 1<<20 || got < 32<<10) {
			t.Errorf("%s: %d × %d leaves 1 MiB in all or the 32 KiB floor", v.ID, got, in.Keepers)
		}
	}
}

// T-C03-87 (O-F04-299, PF-34): the level names of spec/vectors/log/level-config.json.
func TestLevelConfigVectors(t *testing.T) {
	for _, v := range loadVectors(t, "level-config.json", "level_config") {
		var in struct {
			Given string `json:"given"`
		}
		var want struct {
			Level   string `json:"level"`
			Written string `json:"written"`
			Note    string `json:"note"`
		}
		if json.Unmarshal(v.Input, &in) != nil || json.Unmarshal(v.Expect, &want) != nil {
			t.Fatalf("%s: bad vector", v.ID)
		}
		l, note := ParseConfigLevel(in.Given)
		if l.String() != want.Level || l.ConfigName() != want.Written || string(note) != want.Note {
			t.Errorf("%s: %q → %s %s %s, want %+v", v.ID, in.Given, l, l.ConfigName(), note, want)
		}
	}
}
