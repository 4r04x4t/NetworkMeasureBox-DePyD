//go:build !router

package fulld

import (
	"time"

	"nmb/internal/speedstore"
	"nmb/internal/store"
)

// The speed result store's row and the history's speedtest row have the same columns (F-04b
// 3.5.5; speedstore.Columns): a field that is absent in the one is NULL in the other, never 0.

func optOf[T any](p *T) store.Opt[T] {
	if p == nil {
		return store.None[T]()
	}
	return store.Some(*p)
}

func optTime(p *int64) store.Opt[time.Time] {
	if p == nil {
		return store.None[time.Time]()
	}
	return store.Some(time.UnixMilli(*p).UTC())
}

// optBool reads the 0/1 integer columns (gate_visible, user_agent_custom).
func optBool(p *int64) store.Opt[bool] {
	if p == nil {
		return store.None[bool]()
	}
	return store.Some(*p != 0)
}

// speedRow maps one result-store row to the history's speedtest row.
func speedRow(r speedstore.Row) store.Speedtest {
	x := store.Speedtest{TS: time.UnixMilli(r.TS).UTC(), Trigger: r.Trigger, Status: r.Status, Engine: r.Engine,
		ServerID: optOf(r.ServerID), ServerName: optOf(r.ServerName), ServerHost: optOf(r.ServerHost),
		ServerLocation: optOf(r.ServerLocation), ServerIP: optOf(r.ServerIP), Colo: optOf(r.Colo),
		DownBps: optOf(r.DownBps), UpBps: optOf(r.UpBps), PingUs: optOf(r.PingUs), JitterUs: optOf(r.JitterUs),
		LossPct: optOf(r.LossPct), DownLoadedLatMS: optOf(r.DownLoadedLatMs), UpLoadedLatMS: optOf(r.UpLoadedLatMs),
		BufferbloatGrade: optOf(r.BufferbloatGrade), BufferbloatDeltaMS: optOf(r.BufferbloatDeltaMs),
		ResultURL: optOf(r.ResultURL), Error: optOf(r.Error),
		ConnectionType: optOf(r.ConnectionType), ConnectionTypeSource: optOf(r.ConnectionTypeSource),
		ClientIP: optOf(r.ClientIP), ClientIPv6: optOf(r.ClientIPv6), ClientIPSource: optOf(r.ClientIPSource),
		ClientIPCheckedTS: optTime(r.ClientIPCheckedTS), BoundIface: optOf(r.BoundIface), BoundIP: optOf(r.BoundIP),
		Retransmits: optOf(r.Retransmits), TCPWindow: optOf(r.TCPWindow), CycleTS: optTime(r.CycleTS),
		DurationMS: optOf(r.DurationMs), NMBVersion: optOf(r.NMBVersion),
		Setup: store.Setup{BoxMode: optOf(r.BoxMode), UplinkKind: optOf(r.UplinkKind), ISPPath: optOf(r.ISPPath),
			SetupSource: optOf(r.SetupSource)},
		ReasonCode: optOf(r.ReasonCode), EngineVersion: optOf(r.EngineVersion), BytesDown: optOf(r.BytesDown),
		BytesUp: optOf(r.BytesUp), StreamsDown: optOf(r.StreamsDown), StreamsUp: optOf(r.StreamsUp),
		IPVersion: optOf(r.IPVersion), GateVisible: optBool(r.GateVisible), GatePeakKbps: optOf(r.GatePeakKbps),
		CPUPeakPct: optOf(r.CPUPeakPct), BoxUID: optOf(r.BoxUID), ISPName: optOf(r.ISPName),
		ISPNameSource: optOf(r.ISPNameSource), UserAgentCustom: optBool(r.UserAgentCustom)}
	if r.RawJSON != nil {
		x.RawJSON = []byte(*r.RawJSON)
	}
	return x
}
