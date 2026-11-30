package config

import (
	"encoding/json"
	"strconv"
	"strings"
)

// pfNoOverlap is the check pf_no_overlap of R-PF (netd/port_forward.py@ad3758c): no two
// switched-on rules forward an overlapping external port range of the same protocol (both
// counts as tcp and udp). pf_not_box_port needs N-11's port list and stays unknown here.
func pfNoOverlap(a []string) verdict {
	var rules []struct {
		Proto string `json:"proto"`
		Ext   string `json:"ext"`
		On    bool   `json:"on"`
	}
	if a[0] == "" {
		return vTrue
	}
	if json.Unmarshal([]byte(a[0]), &rules) != nil {
		return vUnknown
	}
	type span struct {
		proto  string
		lo, hi int
	}
	var on []span
	for _, r := range rules {
		if !r.On {
			continue
		}
		lo, hi, ok := extRange(r.Ext)
		if !ok {
			return vUnknown
		}
		for _, o := range on {
			if protoOverlap(o.proto, r.Proto) && lo <= o.hi && o.lo <= hi {
				return vFalse
			}
		}
		on = append(on, span{r.Proto, lo, hi})
	}
	return vTrue
}

func protoOverlap(a, b string) bool { return a == b || a == "both" || b == "both" }

func extRange(s string) (int, int, bool) {
	a, b, isRange := strings.Cut(s, "-")
	lo, err := strconv.Atoi(a)
	if err != nil {
		return 0, 0, false
	}
	hi := lo
	if isRange {
		if hi, err = strconv.Atoi(b); err != nil {
			return 0, 0, false
		}
	}
	return lo, hi, true
}
