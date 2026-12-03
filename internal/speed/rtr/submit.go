//go:build !router

package rtr

import (
	"strconv"

	"nmb/internal/speed/rtr/rmbt"
)

// The result body (brief 3.4 #15; CTL ResultRequest): the measured values in RTR's units, the
// pings and the speed detail thinned to one record per 40 ms and thread.
type resultBody struct {
	ClientLanguage  string    `json:"client_language"`
	ClientName      string    `json:"client_name"`
	ClientUUID      string    `json:"client_uuid"`
	ClientVersion   string    `json:"client_version"`
	SoftwareVersion string    `json:"client_software_version"`
	NetworkType     int       `json:"network_type"`
	Platform        string    `json:"platform"`
	Product         string    `json:"product"`
	Type            string    `json:"type"`
	Timezone        string    `json:"timezone"`
	Time            int64     `json:"time"`
	Token           string    `json:"test_token"`
	TestUUID        string    `json:"test_uuid"`
	PortRemote      int       `json:"test_port_remote"`
	BytesDown       uint64    `json:"test_bytes_download"`
	BytesUp         uint64    `json:"test_bytes_upload"`
	NsecDown        int64     `json:"test_nsec_download"`
	NsecUp          int64     `json:"test_nsec_upload"`
	ThreadsDown     int       `json:"test_num_threads"`
	ThreadsUp       int       `json:"num_threads_ul"`
	PingShortest    int64     `json:"test_ping_shortest"`
	SpeedDown       uint64    `json:"test_speed_download"`
	SpeedUp         uint64    `json:"test_speed_upload"`
	Pings           []pingJ   `json:"pings"`
	SpeedDetail     []detailJ `json:"speed_detail"`
	Status          string    `json:"test_status"`
	UserServer      bool      `json:"user_server_selection"`
}

type pingJ struct {
	Value       int64 `json:"value"`
	ValueServer int64 `json:"value_server"`
	TimeNS      int64 `json:"time_ns"`
}

type detailJ struct {
	Direction string `json:"direction"`
	Thread    int    `json:"thread"`
	Time      int64  `json:"time"`
	Bytes     int64  `json:"bytes"`
}

// detailStep thins the speed detail (RTR's rmbtws measurementPointsTimespan).
const detailStep = int64(40_000_000)

func (r *run) resultBody(uuid string, p params, o testOut, rec *record) resultBody {
	b := resultBody{ClientLanguage: languageEnglish, ClientName: serverTypeRMBT, ClientUUID: uuid,
		ClientVersion: o.version, SoftwareVersion: r.e.deps.Version, NetworkType: networkUnknown,
		Platform: platformName, Product: productName, Type: clientType, Timezone: timezoneUTC,
		Time: rec.beginMs, Token: p.token, TestUUID: p.testUUID, PortRemote: p.port,
		BytesDown: o.down.bytes, BytesUp: o.up.bytes, NsecDown: o.down.tstar, NsecUp: o.up.tstar,
		ThreadsDown: o.down.threads, ThreadsUp: o.up.threads, Status: "0", UserServer: r.e.cfg.ServerUUID != ""}
	b.SpeedDown = rmbt.KbitPerSecond(o.down.bytes, o.down.tstar)
	b.SpeedUp = rmbt.KbitPerSecond(o.up.bytes, o.up.tstar)
	for i, pg := range o.pings {
		b.Pings = append(b.Pings, pingJ{Value: pg.Client, ValueServer: pg.Server, TimeNS: pg.At})
		if i == 0 || pg.Server < b.PingShortest {
			b.PingShortest = pg.Server
		}
	}
	b.SpeedDetail = append(detail("download", o.down.records), detail("upload", o.up.records)...)
	return b
}

// detail is one direction's records, at most one per 40 ms and thread, the last always kept.
func detail(dir string, threads [][]rmbt.Record) []detailJ {
	var out []detailJ
	for th, recs := range threads {
		next := int64(0)
		for i, rc := range recs {
			if rc.T >= next || i == len(recs)-1 {
				out = append(out, detailJ{Direction: dir, Thread: th, Time: rc.T, Bytes: rc.B})
				next = rc.T + detailStep
			}
		}
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }
