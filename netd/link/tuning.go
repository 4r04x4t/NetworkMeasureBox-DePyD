package link

import (
	"nmb/platform/linux/tune"
)

// LowMemory is the RAM boundary of the memory profile's auto choice (until C-08 lands).
const LowMemory = 512 << 20

// MemoryProfile maps system.memory_profile: low and standard are kept; auto (or anything else)
// is chosen by the installed RAM, low up to 512 MiB.
func MemoryProfile(setting string, ramBytes uint64) string {
	switch setting {
	case tune.MemoryLow, tune.MemoryStandard:
		return setting
	}
	if ramBytes != 0 && ramBytes <= LowMemory {
		return tune.MemoryLow
	}
	return tune.MemoryStandard
}

// Tuner is the part of tune.Sysctl netd uses.
type Tuner interface {
	Apply(profile []tune.Setting) tune.Applied
	Get(n tune.Name) (string, error)
}

// StartTune applies Required and Basic at netd start (brief 3.10). linkdownFailed is true when a
// Required key failed: then the reaper removes NMB's own linkdown routes (NF-N01-4).
func StartTune(t Tuner, memory string) (applied tune.Applied, linkdownFailed bool) {
	cc, _ := t.Get(tune.Name{Path: "net/ipv4/tcp_available_congestion_control"})
	req := t.Apply(tune.Required())
	basic := t.Apply(tune.Basic(memory, cc))
	applied.Changed = append(req.Changed, basic.Changed...)
	applied.Failed = append(req.Failed, basic.Failed...)
	return applied, len(req.Failed) > 0
}

// LinkTune is the per-link part on link_new: the link's own ignore_routes_with_linkdown keys
// (conf/all covers new links in current kernels; the per-link keys make it explicit).
func LinkTune(t Tuner, link string) tune.Applied {
	return t.Apply([]tune.Setting{
		{Name: tune.Name{Path: "net/ipv4/conf/{link}/ignore_routes_with_linkdown", Link: link}, Value: "1"},
		{Name: tune.Name{Path: "net/ipv6/conf/{link}/ignore_routes_with_linkdown", Link: link}, Value: "1"},
	})
}
