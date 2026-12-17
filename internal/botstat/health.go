package botstat

import "math"

// VerbHealth reads the box's CPU temperature and state disk health for the bot's alerts.
const VerbHealth = "health.status"

// Health is the read-only box health summary returned to the bot over IPC:
// CPU temperature (°C), data disk capacity and free space, and the configured min_free_mb.
type Health struct {
	CPUTempKnown bool    `json:"cpu_temp_known"`
	CPUTempC     float64 `json:"cpu_temp_c,omitempty"`
	DiskKnown    bool    `json:"disk_known"`
	DiskTotalMB  int64   `json:"disk_total_mb,omitempty"`
	DiskFreeMB   int64   `json:"disk_free_mb,omitempty"`
	DiskFreePct  float64 `json:"disk_free_pct,omitempty"`
	MinFreeMB    int64   `json:"min_free_mb,omitempty"`
}

const (
	minTempC  = -40.0
	maxTempC  = 150.0
	maxDiskMB = int64(1) << 40
	maxMinMB  = int64(100000)
)

// Check holds Health to bounded numbers and rejects NaN or Inf values.
func (h Health) Check() bool {
	if math.IsNaN(h.CPUTempC) || math.IsInf(h.CPUTempC, 0) {
		return false
	}
	if math.IsNaN(h.DiskFreePct) || math.IsInf(h.DiskFreePct, 0) {
		return false
	}
	if h.CPUTempKnown && (h.CPUTempC < minTempC || h.CPUTempC > maxTempC) {
		return false
	}
	if h.DiskFreePct < 0 || h.DiskFreePct > 100 {
		return false
	}
	return in(h.DiskTotalMB, maxDiskMB) && in(h.DiskFreeMB, maxDiskMB) && in(h.MinFreeMB, maxMinMB)
}
