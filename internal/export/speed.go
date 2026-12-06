package export

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"

	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// Stored codes the speed encoder looks at (speedstore check.go, F-04b 3.4).
const (
	statusOK      = "ok"
	statusError   = "error"
	reasonPartial = "partial"
	engineFastcom = "fastcom"
	ispLAN        = "LAN" // the ISP cell of a test against a server on the local network (KF-0107)
	sharePlaces   = 1     // share of the offered speed (csv_export.py@7b7b05b:223)
)

// hasValues reports whether the row's measured values are measurements: a completed test, or
// an error row that keeps the direction it measured (reason partial). A skipped or failed row
// has none; a stored placeholder 0 of such a row (imported Python data) is not written
// (KF-0407, KF-0070, REQ-CL-0202).
func hasValues(r *speedstore.Row) bool {
	if r.Status == statusOK {
		return true
	}
	return r.Status == statusError && r.ReasonCode != nil && *r.ReasonCode == reasonPartial
}

func text(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// speedRow writes one row of the speed CSV (csv_export.py@7b7b05b:229-272, corrected as the
// brief's 3.2 N1-N4, N8).
func speedRow(w *Writer, r *speedstore.Row, o *Options) {
	lan := statuscode.ScopeOf(*r, o.IsLocal) == statuscode.ScopeLAN
	w.Number(ISOTime(r.TS))
	w.Number(Int(r.TS))
	w.Text(r.Trigger)
	w.Text(r.Status)
	w.Text(r.Engine)
	w.Text(text(r.Colo))
	w.Text(text(r.ConnectionType))
	w.Text(text(r.ClientIP))
	w.Text(text(r.ClientIPv6))
	w.Text(ispCell(lan, o.ISPName))
	speedValues(w, r, o, lan)
	w.Number(OptInt(r.ServerID))
	w.Text(text(r.ServerName))
	w.Text(text(r.ServerHost))
	w.Text(text(r.ServerLocation))
	w.Text(text(r.ResultURL))
	w.Text(text(r.Error))
	speedAppended(w, r, o)
	w.EndRow()
}

// ispCell: "LAN" for a LAN test, else the configured name, else empty; never a made-up name
// (REQ-CL-0202, KF-0128).
func ispCell(lan bool, configured string) string {
	if lan {
		return ispLAN
	}
	return configured
}

// speedValues writes the eleven measured columns from down_mbps to up_loaded_lat_ms.
func speedValues(w *Writer, r *speedstore.Row, o *Options, lan bool) {
	if !hasValues(r) {
		for range 7 { // down_mbps .. loss_pct
			w.Number(Num{})
		}
		w.Text("") // bufferbloat_grade
		for range 3 {
			w.Number(Num{})
		}
		return
	}
	w.Number(MbpsFromBps(r.DownBps))
	w.Number(MbpsFromBps(r.UpBps))
	w.Number(offeredShare(r.DownBps, o.Contract.OfferedDown, lan))
	w.Number(offeredShare(r.UpBps, o.Contract.OfferedUp, lan))
	w.Number(MsFromUs(r.PingUs))
	w.Number(MsFromUs(r.JitterUs))
	w.Number(Float(r.LossPct))
	w.Text(text(r.BufferbloatGrade))
	w.Number(Float(r.BufferbloatDeltaMs))
	w.Number(Float(r.DownLoadedLatMs))
	w.Number(Float(r.UpLoadedLatMs))
}

// offeredShare is the measured speed as a share of the offered speed: only with an offered
// speed set, and never for a LAN test (KF-0107). Rounded once from the bit/s (Python rounded the
// already rounded Mbit/s, KF-0414).
func offeredShare(bps *int64, offered int64, lan bool) Num {
	if bps == nil || lan {
		return Num{}
	}
	return Percent(*bps, offered, sharePlaces)
}

// speedAppended writes the columns after "error": row_id to isp_seen.
func speedAppended(w *Writer, r *speedstore.Row, o *Options) {
	w.Number(Int(r.ID))
	w.Text(ZoneName)
	w.Number(OptISOTime(r.CycleTS))
	w.Number(SecondsFromMs(r.DurationMs))
	w.Text(text(r.BoundIface))
	w.Text(text(r.BoundIP))
	w.Number(OptInt(r.Retransmits))
	w.Text(text(r.TCPWindow))
	w.Text(boxID(r, o))
	w.Text(text(r.NMBVersion))
	w.Text(text(r.BoxMode))
	w.Text(text(r.ClientIPSource))
	w.Text(text(r.ServerIP))
	w.Text(serversAll(r))
	c := o.Setup.label(SetupCodes{Uplink: text(r.UplinkKind), ISPPath: text(r.ISPPath), Source: text(r.SetupSource)})
	w.Text(c.Uplink)
	w.Text(c.ISPPath)
	w.Text(c.Source)
	w.Text(text(r.ISPName))
	localCells(w, &r.TS)
}

// boxID: the id stored with the row, else the box's id given by the caller.
func boxID(r *speedstore.Row, o *Options) string {
	if r.BoxUID != nil && *r.BoxUID != "" {
		return *r.BoxUID
	}
	return o.BoxID
}

// Bounds of what is read from a row's raw data for servers_all. maxServerItems bounds the work
// on a list of other things than servers: the walk stops there whatever the size of the raw
// data, so a list of a million zeros costs no more than its first maxServerItems elements.
const (
	maxRawBytes    = 1 << 20
	maxServers     = 64
	maxServerItems = 256
	maxServerHost  = 255
)

// serversAll lists every server host a multi-server test used (Fast.com measures to several at
// once), space separated, from the row's stored raw data only (REQ-CL-0008;
// csv_export.py@7b7b05b:84-93). Member names are matched exactly, as Python's dict does, and the
// last of two equal members counts. A host that holds white space or a control is dropped, so
// one stored host never reads back as two. Anything that is not such a list gives an empty cell.
func serversAll(r *speedstore.Row) string {
	if r.Engine != engineFastcom || r.RawJSON == nil || len(*r.RawJSON) > maxRawBytes {
		return ""
	}
	var doc map[string]json.RawMessage // exact names; the values are copied, not decoded
	if json.Unmarshal([]byte(*r.RawJSON), &doc) != nil {
		return ""
	}
	list, ok := doc["servers"]
	if !ok {
		return ""
	}
	return strings.Join(serverHosts(list), " ")
}

// serverHosts walks the elements of a JSON list (known to be valid JSON) one at a time, at most
// maxServerItems of them, and keeps the plain hosts of the objects among them.
func serverHosts(list json.RawMessage) []string {
	d := json.NewDecoder(bytes.NewReader(list))
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return nil
	}
	var hosts []string
	for n := 0; n < maxServerItems && len(hosts) < maxServers && d.More(); n++ {
		var item json.RawMessage
		if d.Decode(&item) != nil {
			return hosts
		}
		if h, ok := plainHost(item); ok {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// plainHost reads the exact member "host" of an object: a non-empty string of at most
// maxServerHost bytes without white space or controls.
func plainHost(item json.RawMessage) (string, bool) {
	if len(item) == 0 || item[0] != '{' {
		return "", false
	}
	var obj map[string]json.RawMessage
	var h string
	if json.Unmarshal(item, &obj) != nil || json.Unmarshal(obj["host"], &h) != nil {
		return "", false
	}
	if h == "" || len(h) > maxServerHost || strings.IndexFunc(h, notInHost) >= 0 {
		return "", false
	}
	return h, true
}

// notInHost: white space, a control, or a line or paragraph separator.
func notInHost(c rune) bool {
	return unicode.IsSpace(c) || unicode.IsControl(c) || c == 0x2028 || c == 0x2029
}
