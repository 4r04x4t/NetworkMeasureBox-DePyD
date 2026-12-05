package store

import "net/netip"

// NormalizeEvent checks an event (F-04b 3.5.8): typed severity (KF-0123), source and kind as
// codes, detail cut, params one JSON object of at most 2,000 bytes.
func NormalizeEvent(e Event) (Event, error) {
	if err := Severity.Check(e.Severity); err != nil {
		return e, err
	}
	if Token(e.Source, limSource) != nil {
		return e, Invalid("source")
	}
	if Token(e.Kind, limKind) != nil {
		return e, Invalid("kind")
	}
	if e.Params != nil && JSONObject(e.Params, MaxParamsJSON) != nil {
		return e, Invalid("params")
	}
	e.Detail = freeOpt(e.Detail, limDetail)
	return e, nil
}

// NormalizeOwnAction checks the start of an own action (F-04b 3.5.12).
func NormalizeOwnAction(a OwnAction) (OwnAction, error) {
	if Token(a.Kind, limKind) != nil {
		return a, Invalid("kind")
	}
	if Token(a.Source, limSource) != nil {
		return a, Invalid("source")
	}
	if err := EndReason.CheckOpt(a.EndReason); err != nil {
		return a, err
	}
	a.Detail = freeOpt(a.Detail, limOwnDetail)
	return a, nil
}

// NormalizeNetworkState checks a setup row (F-04b 3.5.13).
func NormalizeNetworkState(n NetworkState) (NetworkState, error) {
	if err := StateSource.Check(n.Source); err != nil {
		return n, err
	}
	for _, c := range []struct {
		l CodeList
		o Opt[string]
	}{{BoxMode, n.BoxMode}, {UplinkKind, n.UplinkKind}, {ISPPath, n.ISPPath}} {
		if err := c.l.CheckOpt(c.o); err != nil {
			return n, err
		}
	}
	if tokenOpt(n.Iface, limIfname) != nil {
		return n, Invalid("iface")
	}
	n.Detail = freeOpt(n.Detail, limNSDetail)
	return n, nil
}

// NormalizePortCheck checks a port check (F-04b 3.5.7).
func NormalizePortCheck(p PortCheck) (PortCheck, error) {
	if err := PortProto.Check(p.Proto); err != nil {
		return p, err
	}
	if err := PortVerdict.Check(p.Verdict); err != nil {
		return p, err
	}
	if p.Port < 1 || p.Port > 65535 {
		return p, Invalid("port")
	}
	if Token(p.Endpoint, limEndpoint) != nil {
		return p, Invalid("endpoint")
	}
	if nonNeg(p.Bps, "bps") != nil || nonNeg(p.BaselineBps, "baseline_bps") != nil {
		return p, Invalid("bps")
	}
	return p, nil
}

// CheckIfaceStat checks an interface reading (F-04b 3.5.10).
func CheckIfaceStat(s IfaceStat) error {
	if Token(s.Iface, limIfname) != nil {
		return Invalid("iface")
	}
	if s.RxBps < 0 || s.TxBps < 0 {
		return Invalid("bps")
	}
	return nil
}

// NormalizeAlert checks an alert (F-04b 3.5.11).
func NormalizeAlert(a Alert) (Alert, error) {
	if err := AlertState.Check(a.State); err != nil {
		return a, err
	}
	if Token(a.Rule, limKind) != nil {
		return a, Invalid("rule")
	}
	a.Message = freeOpt(a.Message, limMessage)
	return a, nil
}

// CheckZone checks a time zone row (F-04b 3.5.14).
func CheckZone(z Zone) error {
	if err := ZoneSource.Check(z.Source); err != nil {
		return err
	}
	if Token(z.Zone, limZone) != nil {
		return Invalid("zone")
	}
	return nil
}

// CanonicalAddr checks a target address: an IP literal in its canonical form (F-04b 3.5.2).
func CanonicalAddr(addr string) error {
	if len(addr) > limAddr {
		return Invalid("addr")
	}
	a, err := netip.ParseAddr(addr)
	if err != nil || a.Zone() != "" || a.String() != addr {
		return Invalid("addr")
	}
	return nil
}

// CheckTargetLabel checks a target label (F-04b 3.5.2: not translated, at most 64 bytes).
func CheckTargetLabel(label string) error {
	if Token(label, limLabel) != nil {
		return Invalid("label")
	}
	return nil
}

// CheckOutageText cuts an outage cause text (F-04b 3.5.9).
func CheckOutageText(s string) string { return FreeText(s, limCause) }
