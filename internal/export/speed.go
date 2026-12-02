package export

import (
	"encoding/json"
	"strings"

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
}

// boxID: the id stored with the row, else the box's id given by the caller.
func boxID(r *speedstore.Row, o *Options) string {
	if r.BoxUID != nil && *r.BoxUID != "" {
		return *r.BoxUID
	}
	return o.BoxID
}

// Bounds of what is read from a row's raw data for servers_all.
const (
	maxRawBytes   = 1 << 20
	maxServers    = 64
	maxServerHost = 255
)

// serversAll lists every server host a multi-server test used (Fast.com measures to several at
// once), space separated, from the row's stored raw data only (REQ-CL-0008;
// csv_export.py@7b7b05b:84-93). Anything that is not such a list gives an empty cell.
func serversAll(r *speedstore.Row) string {
	if r.Engine != engineFastcom || r.RawJSON == nil || len(*r.RawJSON) > maxRawBytes {
		return ""
	}
	var doc struct {
		Servers []json.RawMessage `json:"servers"`
	}
	if json.Unmarshal([]byte(*r.RawJSON), &doc) != nil {
		return ""
	}
	var hosts []string
	for _, raw := range doc.Servers {
		var s struct {
			Host string `json:"host"`
		}
		if json.Unmarshal(raw, &s) != nil || s.Host == "" || len(s.Host) > maxServerHost {
			continue
		}
		if hosts = append(hosts, s.Host); len(hosts) == maxServers {
			break
		}
	}
	return strings.Join(hosts, " ")
}
