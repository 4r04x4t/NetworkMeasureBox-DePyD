package migrate

import "strings"

// Pass C's tolerance around the truncated idle latency (corrections.py corrections_c_for).
const (
	passCLow  = -0.006
	passCHigh = 0.0061
	rtrPingMS = 15.0
)

var loadedLatFields = []string{"down_loaded_lat_ms", "up_loaded_lat_ms"}

// PassB is corrections_b_for. Its fix() also fires on a NULL old value; no first-per-field step.
func PassB(r Row, a AddrRules) ([]Change, error) {
	if !a.ok() {
		return nil, ErrNoAddrRules
	}
	c := &collector{row: r, nullOldFires: true}
	eng, raw := r.engine(), decodeRaw(r["raw_json"])
	if eng == "cloudflare" && Equal(r["jitter_us"], IntV(0)) {
		c.fix("jitter_us", NullV(), "Cloudflare stored 0 ms jitter when it had fewer than two latency samples")
	}
	if eng == "rtr" && raw.strIs("engine", "rtr-nettest") && !raw.has("ping_count") &&
		raw.numIs("ping_min_ms", rtrPingMS) && raw.numIs("ping_median_ms", rtrPingMS) {
		c.fix("ping_us", NullV(), "RTR fallback invented 15 ms when no ping came back")
	}
	if eng == "cloudflare" {
		if err := passBIdle(c); err != nil {
			return nil, err
		}
	}
	passBLocal(c, eng, a)
	return c.out, nil
}

func passBIdle(c *collector) error {
	r := c.row
	before, err := r.tsBefore(CloudflareFixMS)
	if err != nil || !before || r["ping_us"].IsNull() {
		return err
	}
	ms, err := r.idleMS()
	if err != nil {
		return err
	}
	idle := Round2(ms)
	var same []string
	for _, f := range loadedLatFields {
		if r[f].IsNull() {
			continue
		}
		v, err := r[f].Float64()
		if err != nil {
			return err
		}
		if Round2(v) == idle {
			same = append(same, f)
		}
	}
	clearSame(c, same, "the idle latency was stored as the latency under load (no sample under load)",
		"graded from the idle latency stored as the loaded one")
	return nil
}

func passBLocal(c *collector, eng string, a AddrRules) {
	r := c.row
	host := r.text("server_host")
	if strings.Count(host, ":") == 1 {
		host, _, _ = strings.Cut(host, ":")
	}
	if eng != "iperf3" || !a.IsLocal(host) || !r.Has("client_ip_source") || r.is("client_ip_source", "local") {
		return
	}
	c.fix("client_ip_source", TextV("local"), "a test against a server on the local network (it measured the LAN)")
	if !r["client_ip"].Truthy() && r["bound_ip"].Truthy() && a.IsLocal(r.text("bound_ip")) {
		c.fix("client_ip", r["bound_ip"], "a LAN test keeps the box's local address")
	}
}

// clearSame clears the matched loaded latencies, then grade and delta when the grade is set.
func clearSame(c *collector, same []string, why, gradeWhy string) {
	for _, f := range same {
		c.fix(f, NullV(), why)
	}
	if len(same) > 0 && !c.row["bufferbloat_grade"].IsNull() {
		c.fix("bufferbloat_grade", NullV(), gradeWhy)
		c.fix("bufferbloat_delta_ms", NullV(), gradeWhy)
	}
}

// PassC is corrections_c_for: it writes only NULLs.
func PassC(r Row) ([]Change, error) {
	c := &collector{row: r, nullOldFires: true}
	if r.engine() == "cloudflare" {
		if err := passCIdle(c); err != nil {
			return nil, err
		}
	}
	if r.is("status", "ok") {
		for _, f := range []string{"down_bps", "up_bps"} {
			if Equal(r[f], IntV(0)) {
				c.fix(f, NullV(), "0 bit/s was stored for a direction that was not measured")
			}
		}
	}
	return c.out, nil
}

func passCIdle(c *collector) error {
	r := c.row
	before, err := r.tsBefore(CloudflareFixMS)
	if err != nil || !before || r["ping_us"].IsNull() {
		return err
	}
	idle, err := r.idleMS()
	if err != nil {
		return err
	}
	var same []string
	for _, f := range loadedLatFields {
		if r[f].IsNull() {
			continue
		}
		v, err := r[f].Float64()
		if err != nil {
			return err
		}
		if d := v - idle; passCLow <= d && d <= passCHigh {
			same = append(same, f)
		}
	}
	clearSame(c, same, "the idle latency was stored as the latency under load (no sample under load)",
		"graded from the idle latency stored as the loaded one")
	return nil
}
