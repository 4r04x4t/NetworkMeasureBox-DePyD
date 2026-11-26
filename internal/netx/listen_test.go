package netx

import (
	"testing"
)

const tcpTable = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1451 00000000:0000 0A 00000000:00000000 00:00000000 00000000   372        0 1111 1 0 100 0 0 10 0
   1: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 2222 1 0 100 0 0 10 0
   2: 0100007F:1451 0100007F:9C40 01 00000000:00000000 00:00000000 00000000   372        0 3333 1 0 20 4 30 10 -1
`

// SPD1-R3 (round 2, F4): the guard counts nmbd's own listening sockets (LISTEN for TCP, not
// connected for UDP) and nobody else's; a missing table is an error, never 0.
func TestListeningSockets(t *testing.T) {
	if n := CountListening([]byte(tcpTable), "0A", 372); n != 1 {
		t.Fatalf("tcp: %d", n)
	}
	if n := CountListening([]byte(tcpTable), "0A", 0); n != 1 {
		t.Fatalf("root's: %d", n)
	}
	header := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops\n"
	udp := header + "  7: 00000000:14E9 00000000:0000 07 00000000:00000000 00:00000000 00000000   372        0 4444 2 0 0\n"
	dir := t.TempDir()
	for name, text := range map[string]string{"tcp": tcpTable, "tcp6": header, "udp": udp, "udp6": header} {
		writeFile(t, dir, name, text)
	}
	n, err := ListeningSockets(Sources{ProcNet: dir}, 372)
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := ListeningSockets(Sources{ProcNet: dir + "/none"}, 372); err == nil {
		t.Fatal("no tables, no error")
	}
}

func FuzzCountListening(f *testing.F) {
	f.Add([]byte(tcpTable))
	f.Fuzz(func(t *testing.T, data []byte) {
		if n := CountListening(data, "0A", 372); n < 0 || n > len(data) {
			t.Fatalf("%d", n)
		}
	})
}
