package migrate

// Fixed texts pass A recognises (corrections.py GENERIC_RESULT_URLS, PLACEHOLDER_LOCATIONS,
// PLACEHOLDER_WINDOW_PREFIXES).
var (
	genericResultURLs = []string{"https://speed.cloudflare.com", "https://speed.cloudflare.com/",
		"https://www.netztest.at", "https://www.netztest.at/"}
	placeholderLocations = []string{"Vienna, Austria (BEREC Cluster)", "Anycast Edge"}
	placeholderWindows   = []string{"Block:", "MSS:", "Auto (TCP Autotuning)"}
)

const rtrJitterFixedUs = 500

// PassA is corrections_for: the first pass, one change per field, the first reason wins.
func PassA(r Row, a AddrRules) ([]Change, error) {
	if !a.ok() {
		return nil, ErrNoAddrRules
	}
	c := &collector{row: r}
	eng, raw := r.engine(), decodeRaw(r["raw_json"])
	passALoss(c, eng, raw)
	if eng == "rtr" {
		passARTR(c, raw)
	}
	if r["down_loaded_lat_ms"].IsNull() && r["up_loaded_lat_ms"].IsNull() && eng != "rtr" {
		c.fix("bufferbloat_grade", NullV(), "graded without any latency sample under load")
		c.fix("bufferbloat_delta_ms", NullV(), "graded without any latency sample under load")
	}
	if eng == "iperf3" {
		if err := passAIperf(c); err != nil {
			return nil, err
		}
	}
	passAPlaces(c, eng)
	passAAddrs(c, a)
	if Equal(r["ping_us"], IntV(0)) {
		c.fix("ping_us", NullV(), "0 ms was stored for a missing ping")
	}
	return firstPerField(c.out), nil
}

func passALoss(c *collector, eng string, raw rawJSON) {
	if eng == "cloudflare" || eng == "rtr" {
		c.fix("loss_pct", NullV(), eng+" does not measure packet loss; 0 % was a placeholder")
	} else if eng == "ookla" && !c.row["loss_pct"].IsNull() && len(raw) > 0 && !raw.has("packetLoss") {
		c.fix("loss_pct", NullV(), "Ookla did not report packet loss for this test; 0 % was a placeholder")
	}
}

func passARTR(c *collector, raw rawJSON) {
	r := c.row
	if Equal(r["jitter_us"], IntV(rtrJitterFixedUs)) && raw.strIs("engine", "rtr-nettest-native-c") &&
		!raw.has("ping_count") {
		c.fix("jitter_us", NullV(), "RTR jitter 0.5 ms was a fixed value of the old wrapper")
	} else if raw.strIs("engine", "rtr-nettest") && !raw.has("ping_count") {
		c.fix("jitter_us", NullV(), "RTR fallback 'jitter' was median minus minimum, not jitter")
	}
	for _, f := range []string{"down_loaded_lat_ms", "up_loaded_lat_ms", "bufferbloat_grade", "bufferbloat_delta_ms"} {
		c.fix(f, NullV(), "RTR does not measure latency under load; the value was estimated")
	}
	if r.is("colo", "VIE") {
		c.fix("colo", NullV(), "RTR colo 'VIE' was a fixed value")
	}
}

func passAIperf(c *collector) error {
	r := c.row
	if r.hasPrefix("tcp_window", placeholderWindows...) {
		c.fix("tcp_window", NullV(), "the iPerf3 block size / MSS was stored as the TCP window")
	}
	if !r["ping_us"].IsNull() {
		c.fix("ping_us", NullV(), "iPerf3 RTT is the TCP RTT under upload load, not an idle ping")
		if !r["up_bps"].IsNull() && r["up_loaded_lat_ms"].IsNull() {
			ms, err := r.idleMS()
			if err != nil {
				return err
			}
			c.direct("up_loaded_lat_ms", FloatV(Round2(ms)),
				"iPerf3 TCP RTT under upload load moved to the loaded-latency column")
		}
	}
	if r.hasPrefix("colo", "Port ") {
		c.fix("colo", NullV(), "the iPerf3 port was stored as the colo")
	}
	return nil
}

func passAPlaces(c *collector, eng string) {
	r := c.row
	if inTexts(r["server_location"], placeholderLocations) {
		c.fix("server_location", NullV(), "fixed placeholder, not the server's place")
	} else if eng == "cloudflare" && r["server_location"].Truthy() && r["colo"].Truthy() &&
		!r.strHasPrefix("server_location", "Cloudflare ") {
		colo, _ := r["colo"].Str()
		c.fix("server_location", TextV("Cloudflare "+colo),
			"Cloudflare's city/country headers describe the client, not the server")
	}
	if inTexts(r["result_url"], genericResultURLs) {
		c.fix("result_url", NullV(), "a home page, not a result page")
	}
}

func passAAddrs(c *collector, a AddrRules) {
	r := c.row
	if ip := r["client_ip"]; ip.Truthy() && !a.IsGlobal(r.text("client_ip")) {
		c.fix("client_ip", NullV(), "not a public address (LAN, CGNAT or invalid)")
		if r.Has("bound_ip") && !r["bound_ip"].Truthy() {
			c.direct("bound_ip", ip, "the local address kept as the bound address")
		}
	}
	if r["client_ipv6"].Truthy() && !a.IsGlobal(r.text("client_ipv6")) {
		c.fix("client_ipv6", NullV(), "not a public address (link-local, ULA or invalid)")
	}
}

// strHasPrefix is Python's str(row[f]).startswith(p) on a truthy cell.
func (r Row) strHasPrefix(f, p string) bool {
	s := r.text(f)
	return len(s) >= len(p) && s[:len(p)] == p
}

func inTexts(v Value, set []string) bool {
	for _, s := range set {
		if Equal(v, TextV(s)) {
			return true
		}
	}
	return false
}

func firstPerField(in []Change) []Change {
	seen := make(map[string]bool, len(in))
	out := make([]Change, 0, len(in))
	for _, ch := range in {
		if !seen[ch.Field] {
			seen[ch.Field] = true
			out = append(out, ch)
		}
	}
	return out
}
