//go:build !router

package netdsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"nmb/internal/netd/geoip"
	"os"
	"slices"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/config/value"
	"nmb/internal/netd/lan"
	"nmb/internal/netd/topo"
	"nmb/internal/netd/usbwan"
	wanplan "nmb/internal/netd/wan"
	"nmb/internal/netd/wifi"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/netd/uplink"
)

// The network settings from the web (orchestrator 2026-12-04, after N-07): the LAN with its DHCP
// service and the WAN with PPPoE, as nmb-netd applies them. Root's file stays the authority: a
// key it sets is locked (locked_by_file); any other key may be set here. The values live in
// netd's own state folder (NetFile, 0600, never root's file), and every change is timed: it is
// applied at once and undone after 300 s, also by a restart, unless it is confirmed, so a change
// that cuts the owner off comes back by itself.
const (
	OpNetGet     = "net.get"
	OpNetSet     = "net.set"
	OpNetConfirm = "net.confirm"
	// OpNetRevert undoes a pending change at once (the guided self test's restore step).
	OpNetRevert = "net.revert"
	// ScenarioPrefix marks the guided self test's changes: only they may ask for a confirm time
	// up to ScenarioDeadline (the Python scenario's 45-minute restore service).
	ScenarioPrefix   = "selftest-"
	ScenarioDeadline = 45 * time.Minute
	// NetFile holds the values set from the web; NetPendingFile the values before an unconfirmed
	// change.
	NetFile        = "/var/lib/nmb-netd/network.json"
	NetPendingFile = "/var/lib/nmb-netd/network.pending.json"
	netFileMax     = 16 << 10
	// SecretSet stands for a password that is set; it is never the password.
	SecretSet = "set"
)

// NetKeys are the [network] keys the web may set: the ones netd applies.
var NetKeys = slices.Concat(lan.Keys, wanplan.Keys, DNSKeys, wifi.KeysNetwork, uplink.WebKeys, ModeKeys, usbwan.Keys, ShareKeys, topo.Keys)

// netSecret are the keys whose value is never answered.
var netSecret = map[string]bool{"pppoe_password": true, "wifi_psk": true}

// NetRequest is one verb. Values holds only the keys to change; "" puts a key back to its
// default.
type NetRequest struct {
	Op       string            `json:"op"`
	ChangeID string            `json:"change_id,omitempty"`
	Values   map[string]string `json:"values,omitempty"`
	// DeadlineS is the confirm time in seconds (0: the default 300 s); other than 0 only for a
	// ScenarioPrefix change, between 60 s and ScenarioDeadline.
	DeadlineS int `json:"deadline_s,omitempty"`
}

// netDeadline is a request's confirm time; false: the request may not ask for it.
func netDeadline(r NetRequest) (time.Duration, bool) {
	if r.DeadlineS == 0 {
		return mode.DefaultDeadline, true
	}
	d := time.Duration(r.DeadlineS) * time.Second
	return d, strings.HasPrefix(r.ChangeID, ScenarioPrefix) && d >= mode.MinDeadline && d <= ScenarioDeadline
}

// NetReply answers a verb.
type NetReply struct {
	Applied   bool              `json:"applied,omitempty"`
	Code      string            `json:"reason,omitempty"`
	Key       string            `json:"key,omitempty"` // the key a refusal names
	ConfirmBy int64             `json:"confirm_by_ts,omitempty"`
	Values    map[string]string `json:"values,omitempty"` // net.get: the effective values
	Locked    []string          `json:"locked,omitempty"` // net.get: set in root's file
	Pending   string            `json:"pending_change,omitempty"`
	MAC       *MACView          `json:"mac,omitempty"`   // net.mac
	Ports     []PortView        `json:"ports,omitempty"` // net.ports
	Wired     []string          `json:"wired,omitempty"` // net.wired: the ports given the wired route
	DNS       []DNSCheck        `json:"dns,omitempty"`   // net.dns_test
}

// Codes of the verbs, beside mode's.
const (
	CodeLockedByFile = "locked_by_file"
	CodeUnknownKey   = "unknown_key"
	CodeBadValue     = "invalid_value"
)

// netStore is the web's values and the pending record.
type netStore struct {
	file, pending string
}

type netPending struct {
	ChangeID string            `json:"change_id"`
	Previous map[string]string `json:"previous"`
	Created  int64             `json:"created"`
	Deadline int64             `json:"deadline"`       // wall seconds (information; the timer is netd's own)
	Mode     string            `json:"mode,omitempty"` // the running mode before the change (network.mode may switch it)
}

func (s netStore) values() map[string]string {
	out := map[string]string{}
	if s.file == "" {
		return out
	}
	b, err := readBounded(s.file, netFileMax)
	if err != nil || json.Unmarshal(b, &out) != nil {
		return map[string]string{}
	}
	for k := range out {
		if !slices.Contains(NetKeys, k) {
			delete(out, k)
		}
	}
	return out
}

func writeJSON(path string, v any) error {
	b, _ := json.Marshal(v) // plain types
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s netStore) save(v map[string]string) error {
	if s.file == "" {
		return nil
	}
	return writeJSON(s.file, v)
}

func (s netStore) loadPending() *netPending {
	if s.pending == "" {
		return nil
	}
	b, err := readBounded(s.pending, netFileMax)
	if err != nil {
		return nil
	}
	var p netPending
	if json.Unmarshal(b, &p) != nil {
		return &netPending{} // unreadable: still a change nobody confirmed
	}
	return &p
}

func (s netStore) savePending(p *netPending) error {
	if s.pending == "" {
		return nil
	}
	if p == nil {
		err := os.Remove(s.pending)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return writeJSON(s.pending, p)
}

// netValues are the [network] keys of root's file, with the web's values for the keys root's
// file does not set. locked are the keys root's file sets.
func netValues(root speedconf.Source, st netStore, keys []string) (vals map[string]string, locked []string, err error) {
	raw, err := rootValues(root, keys)
	if err != nil {
		return nil, nil, err
	}
	web := st.values()
	for _, k := range keys {
		if _, ok := raw[k]; ok {
			locked = append(locked, k)
			continue
		}
		if v, ok := web[k]; ok {
			raw[k] = v
		}
	}
	return raw, locked, nil
}

// netCtl is the settings part of ModeCtl; the loop's goroutine runs it.
type netCtl struct {
	store    netStore
	root     speedconf.Source // root's settings file
	wall     func() int64
	logf     func(string, ...any)
	pending  *netPending
	deadline clock.Mono
	undoMode string       // the running mode before the change being applied or undone
	geo      *geoip.Cache // the public address's country for wifi_country_code "auto"
}

// WithNet gives the mode part the web's network values (store paths "" : not kept).
func (m *ModeCtl) WithNet(root speedconf.Source, file, pending string) *ModeCtl {
	logf := m.sw.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	wall := m.sw.Wall
	if wall == nil {
		wall = func() int64 { return 0 }
	}
	m.net = &netCtl{store: netStore{file: file, pending: pending}, root: root, wall: wall, logf: logf, geo: newGeo()}
	m.ap.dnsPlan = m.net.dnsPlan
	return m
}

// lanPlan and wanPlan read root's file with the web's values.
func (n *netCtl) lanPlan() (lan.Config, error) {
	raw, _, err := netValues(n.root, n.store, lan.Keys)
	if err != nil {
		return lan.Config{}, err
	}
	return lan.Load(raw)
}

func (n *netCtl) wanPlan() (wanplan.Config, error) {
	raw, _, err := netValues(n.root, n.store, wanplan.Keys)
	if err != nil {
		return wanplan.Config{}, err
	}
	return wanplan.Load(raw)
}

// uplinkPlan is the uplink settings from root's file with the web's values (package G5).
func (n *netCtl) uplinkPlan() (uplink.Config, error) {
	raw, _, err := netValues(n.root, n.store, uplink.Keys)
	if err != nil {
		return uplink.Config{}, err
	}
	return uplink.Load(raw)
}

// restoreAtStart puts back the values of a change left unconfirmed by a restart (before the
// mode converges, so the mode comes up with them).
func (n *netCtl) restoreAtStart() string {
	p := n.store.loadPending()
	if p == nil {
		return ""
	}
	n.logf("netd net: change %s was not confirmed before the restart: reverting", p.ChangeID)
	if p.Previous != nil {
		_ = n.store.save(p.Previous)
	}
	_ = n.store.savePending(nil)
	return p.Mode
}

func (n *netCtl) get() NetReply {
	vals, locked, err := netValues(n.root, n.store, NetKeys)
	if err != nil {
		return NetReply{Code: mode.CodeInvalid}
	}
	for k := range netSecret {
		if vals[k] != "" {
			vals[k] = SecretSet
		}
	}
	r := NetReply{Values: vals, Locked: locked}
	if n.pending != nil {
		r.Pending = n.pending.ChangeID
	}
	return r
}

// check refuses a key that is not the web's, one root's file sets, or a value the schema does
// not take; then the whole new plan must load.
func (n *netCtl) check(vals map[string]string) NetReply {
	_, locked, err := netValues(n.root, n.store, NetKeys)
	if err != nil {
		return NetReply{Code: mode.CodeInvalid}
	}
	t := schema.Load()
	for _, k := range sortedKeys(vals) {
		switch {
		case !slices.Contains(NetKeys, k):
			return NetReply{Code: CodeUnknownKey, Key: k}
		case slices.Contains(locked, k):
			return NetReply{Code: CodeLockedByFile, Key: k}
		}
		if vals[k] == "" {
			continue
		}
		if k == "mode" { // the native words; the spec still lists Python's mode_a and mode_b
			if !slices.Contains(modeChoices, vals[k]) {
				return NetReply{Code: CodeBadValue, Key: k}
			}
			continue
		}
		sec, short := splitKey(k)
		key, ok := t.Lookup(sec + "." + short)
		if !ok || !value.Check(key, vals[k]).OK {
			return NetReply{Code: CodeBadValue, Key: k}
		}
	}
	return NetReply{}
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// set applies a change with a timed confirm.
func (m *ModeCtl) netSet(ctx context.Context, r NetRequest, now clock.Mono) NetReply {
	n := m.net
	dl, dlOK := netDeadline(r)
	switch {
	case !mode.ValidChangeID(r.ChangeID) || len(r.Values) == 0 || !dlOK:
		return NetReply{Code: mode.CodeInvalid}
	case n.pending != nil || m.sw.Status(now).Pending != nil:
		return NetReply{Code: mode.CodePending}
	}
	if a := n.check(r.Values); a.Code != "" {
		return a
	}
	prev := n.store.values()
	next := map[string]string{}
	for k, v := range prev {
		next[k] = v
	}
	for k, v := range r.Values {
		if v == "" {
			delete(next, k)
		} else {
			next[k] = v
		}
	}
	created := n.wall()
	p := &netPending{ChangeID: r.ChangeID, Previous: prev, Created: created, Deadline: created + int64(dl/time.Second),
		Mode: m.sw.Active()}
	n.undoMode = p.Mode
	if n.store.savePending(p) != nil || n.store.save(next) != nil {
		_ = n.store.save(prev)
		_ = n.store.savePending(nil)
		return NetReply{Code: mode.CodeApplyFailed}
	}
	if !n.plansLoad() {
		return m.netUndo(ctx, prev, mode.CodeInvalid)
	}
	if code := m.topoRefusal(); code != "" {
		a := m.netUndo(ctx, prev, mode.CodeInvalid)
		a.Key = code // the first refusal of the topology (topo.Code*)
		return a
	}
	if err := m.reapply(ctx); err != nil {
		return m.netUndo(ctx, prev, mode.CodeApplyFailed)
	}
	n.pending, n.deadline = p, now.Add(dl)
	n.logf("netd net: change %s applied; confirm within %d s", r.ChangeID, int64(dl/time.Second))
	return NetReply{Applied: true, ConfirmBy: p.Deadline}
}

// plansLoad: every plan loads with the stored values (the uplinks: the backup is not the
// primary; the access point's values pass).
func (n *netCtl) plansLoad() bool {
	_, errL := n.lanPlan()
	_, errW := n.wanPlan()
	_, errD := n.dnsPlan()
	_, errU := n.uplinkPlan()
	p, errA := n.wifiPlan()
	raw, _, errB := netValues(n.root, n.store, usbwan.Keys)
	if errB == nil {
		_, errB = usbwan.Load(raw)
	}
	return errB == nil && errL == nil && errW == nil && errD == nil && errU == nil && (errA != nil || p.APErr == "")
}

func (m *ModeCtl) netUndo(ctx context.Context, prev map[string]string, code string) NetReply {
	_ = m.net.store.save(prev)
	_ = m.net.store.savePending(nil)
	_ = m.reapply(ctx)
	if m.choice() == ChoiceManual && mode.Valid(m.net.undoMode) && m.net.undoMode != m.sw.Active() {
		_ = m.enter(ctx, m.net.undoMode, mode.ReasonRevert) // network.mode taken back: its mode too
	}
	return NetReply{Code: code}
}

// reapply builds the running mode again with the current values (router mode reads the LAN,
// DHCP and WAN plans; standalone mode uses none of them).
func (m *ModeCtl) reapply(ctx context.Context) error {
	if code := m.applyChoice(ctx); code != "" {
		return errors.New(code)
	}
	defer m.shareSync(ctx) // a share turned on or off by the change
	if m.ap.clk != nil {
		defer m.topoSync(ctx, m.ap.clk.Mono()) // passthrough or aggregation changed
	}
	if m.sw.Active() != link.ModeRouter {
		return nil
	}
	return m.ap.Apply(ctx, link.ModeRouter)
}

func (m *ModeCtl) netConfirm(r NetRequest) NetReply {
	n := m.net
	if n.pending == nil || n.pending.ChangeID != r.ChangeID {
		return NetReply{Code: mode.CodeUnknownChange}
	}
	n.pending = nil
	_ = n.store.savePending(nil)
	return NetReply{Applied: true}
}

// netRevert undoes the pending change r names at once.
func (m *ModeCtl) netRevert(ctx context.Context, r NetRequest) NetReply {
	n := m.net
	if n.pending == nil || n.pending.ChangeID != r.ChangeID {
		return NetReply{Code: mode.CodeUnknownChange}
	}
	n.logf("netd net: change %s reverted on request", r.ChangeID)
	m.netRestore(ctx)
	return NetReply{Applied: true}
}

// netTick reverts a change whose confirm time ran out.
func (m *ModeCtl) netTick(ctx context.Context, now clock.Mono) {
	n := m.net
	if n == nil || n.pending == nil || now.Before(n.deadline) {
		return
	}
	n.logf("netd net: change %s not confirmed in time: reverting", n.pending.ChangeID)
	m.netRestore(ctx)
}

// netRestore puts the values and the mode from before the pending change back.
func (m *ModeCtl) netRestore(ctx context.Context) {
	n := m.net
	prev := n.pending.Previous
	n.undoMode = n.pending.Mode
	n.pending = nil
	m.netUndo(ctx, prev, "")
}

func (m *ModeCtl) netCall(ctx context.Context, r NetRequest, now clock.Mono) NetReply {
	if m.net == nil {
		return NetReply{Code: CodeUnsupported}
	}
	switch r.Op {
	case OpNetGet:
		return m.net.get()
	case OpNetSet:
		return m.netSet(ctx, r, now)
	case OpNetConfirm:
		return m.netConfirm(r)
	case OpNetRevert:
		return m.netRevert(ctx, r)
	case OpNetMAC:
		return m.macView()
	case OpNetPorts:
		return m.portsView()
	case OpNetWired:
		return m.wiredPriority(ctx)
	}
	return NetReply{Code: mode.CodeInvalid}
}

// NetCall hands a settings verb to the loop and waits for its answer.
func (m *ModeCtl) NetCall(ctx context.Context, r NetRequest) NetReply {
	c := modeCall{net: &r, nreply: make(chan NetReply, 1), reply: make(chan ModeReply, 1)}
	select {
	case m.calls <- c:
	case <-ctx.Done():
		return NetReply{Code: CodeBusy}
	}
	select {
	case a := <-c.nreply:
		return a
	case <-ctx.Done():
		return NetReply{Code: CodeBusy}
	}
}

// netVerb answers a settings verb: a strict JSON object of NetRequest's members.
func (s *Server) netVerb(line []byte) []byte {
	var r NetRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.Net == nil || d.Decode(&r) != nil || d.More() || len(r.Values) > len(NetKeys) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), modeBound)
	defer cancel()
	if r.Op == OpNetDNSTest { // network I/O: here, never in the loop
		if s.DNSTest == nil {
			return []byte(`{"refused":"bad_request"}`)
		}
		b, _ := json.Marshal(s.DNSTest(ctx)) // plain types
		return b
	}
	b, _ := json.Marshal(s.Net(ctx, r)) // plain types
	return b
}

// CallNet sends one settings verb and reads netd's answer.
func CallNet(ctx context.Context, dial Dial, clk clock.Clock, r NetRequest) (NetReply, error) {
	c, err := dial(ctx)
	if err != nil {
		return NetReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(modeBound + ioBound))
	b, _ := json.Marshal(r)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return NetReply{}, err
	}
	var a struct {
		NetReply
		Refused string `json:"refused"`
	}
	if err := json.NewDecoder(c).Decode(&a); err != nil {
		return NetReply{}, err
	}
	if a.Refused != "" {
		return NetReply{}, ErrRefused
	}
	return a.NetReply, nil
}
