package librespeed

// builtinList is the public servers.php list as read on 2026-11-30 from
// https://librespeed.org/backend-servers/servers.php (23 entries, fields the engine uses). It is
// parsed with ParseList like the fetched list, so the same checks apply. Refreshed with releases.
const builtinList = `[
{"id": 51, "name": "Amsterdam, Netherlands (Clouvider)", "server": "https://ams.speedtest.clouvider.net/backend", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "Clouvider"},
{"id": 94, "name": "Amsterdam, Netherlands (Sharktech)", "server": "https://amsspeed.sharktech.net", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "Sharktech"},
{"id": 104, "name": "Argalasti, Magnesia, Greece (Cosmote)", "server": "https://argalasti.skoultsos.eu/", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "skoultsos.eu"},
{"id": 53, "name": "Atlanta, United States (Clouvider)", "server": "https://atl.speedtest.clouvider.net/backend", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "Clouvider"},
{"id": 106, "name": "Belgrade, Serbia (SOX)", "server": "https://speedtest1.sox.rs/librespeed/", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "Serbian Open eXchange"},
{"id": 93, "name": "Chicago, USA (Sharktech)", "server": "https://chispeed.sharktech.net", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "Sharktech"},
{"id": 92, "name": "Denver, USA (Sharktech)", "server": "https://denspeed.sharktech.net", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "Sharktech"},
{"id": 109, "name": "Detroit, Michigan (RackGenius)", "server": "https://librespeed-dtw.rackgenius.com", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "RackGenius"},
{"id": 50, "name": "Frankfurt, Germany (Clouvider)", "server": "https://fra.speedtest.clouvider.net/backend", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "Clouvider"},
{"id": 105, "name": "Frankfurt, Germany (FS IT-Systeme GmbH)", "server": "https://speed.fs-it.systems/", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "FS IT-Systeme GmbH"},
{"id": 100, "name": "Grand Rapids, Michigan (RackGenius)", "server": "https://mispeed.rackgenius.com/", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "RackGenius"},
{"id": 101, "name": "Helsinki, Finland (Hetzner)", "server": "https://www.librespeed.fi/", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "Pekka Jalonen"},
{"id": 90, "name": "Las Vegas, USA (Sharktech)", "server": "https://lasspeed.sharktech.net", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "Sharktech"},
{"id": 49, "name": "London, England (Clouvider)", "server": "https://lon.speedtest.clouvider.net/backend", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "Clouvider"},
{"id": 54, "name": "Los Angeles, United States (1) (Clouvider)", "server": "https://la.speedtest.clouvider.net/backend", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "Clouvider"},
{"id": 91, "name": "Los Angeles, USA (Sharktech)", "server": "https://laxspeed.sharktech.net", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "Sharktech"},
{"id": 52, "name": "New York, United States (2) (Clouvider)", "server": "https://nyc.speedtest.clouvider.net/backend", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "Clouvider"},
{"id": 103, "name": "Novi Sad, Vojvodina, Serbia (E-CAPS.net)", "server": "https://speed1.e-caps.net", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "E-CAPS.net"},
{"id": 74, "name": "Poznan, Poland (INEA)", "server": "https://speedtest.kamilszczepanski.com", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "Kamil Szczepa?ski"},
{"id": 79, "name": "Prague, Czech Republic (CESNET)", "server": "https://speedtest.cesnet.cz", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "CESNET"},
{"id": 85, "name": "Prague, Czech Republic (Turris)", "server": "https://librespeed.turris.cz", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "Turris"},
{"id": 35, "name": "Roma, Italy (GARR)", "server": "https://st-be-rm2.infra.garr.it", "dlURL": "garbage.php", "ulURL": "empty.php", "pingURL": "empty.php", "getIpURL": "getIP.php", "sponsorName": "Consortium GARR"},
{"id": 82, "name": "Tokyo, Japan (A573)", "server": "https://librespeed.a573.net/", "dlURL": "backend/garbage.php", "ulURL": "backend/empty.php", "pingURL": "backend/empty.php", "getIpURL": "backend/getIP.php", "sponsorName": "A573"}
]`

// httpOKIDs are the entries that answered their ping URL over plain HTTP with 200 on 2026-11-30
// (RT-SPD-2 3.2: Clouvider Amsterdam, Atlanta, Frankfurt, London, Los Angeles; SOX Belgrade;
// CESNET Prague; Turris Prague).
func httpOKIDs() map[int]bool {
	return map[int]bool{51: true, 53: true, 50: true, 49: true, 54: true, 106: true, 79: true, 85: true}
}

// builtin returns the built-in table with the plain-HTTP marks.
func builtin() []Server {
	list, _, err := ParseList([]byte(builtinList))
	if err != nil {
		return nil
	}
	ok := httpOKIDs()
	for i := range list {
		list[i].HTTPOK = ok[list[i].ID]
	}
	return list
}
