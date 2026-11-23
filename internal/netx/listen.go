package netx

import (
	"bufio"
	"bytes"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// The listening-socket guard (SPD-1 round 2, F4): the router filter cannot tell an inet socket
// from a unix one at bind, listen and accept4, so a fault could make nmbd listen on the network.
// The kernel's socket tables show it: a TCP socket in state LISTEN, or a UDP socket that is not
// connected (state CLOSE, every bound datagram socket that takes datagrams from anyone), owned by
// nmbd's user.

// socketTable is one table of /proc/self/net and the state that counts as listening in it.
type socketTable struct {
	name  string
	state string
}

func socketTables() []socketTable {
	const tcpListen, udpUnconnected = "0A", "07"
	return []socketTable{{"tcp", tcpListen}, {"tcp6", tcpListen}, {"udp", udpUnconnected}, {"udp6", udpUnconnected}}
}

// tableLimit bounds one table file.
const tableLimit = 1 << 20

// ListeningSockets counts the listening sockets of uid in the tables below src.ProcNet. A table
// that cannot be read is an error (the count would be a guess).
func ListeningSockets(src Sources, uid uint32) (int, error) {
	n := 0
	for _, tb := range socketTables() {
		data, err := readLimited(filepath.Join(src.ProcNet, tb.name), tableLimit)
		if err != nil {
			return 0, fmt.Errorf("netx: socket table %s: %w", tb.name, err)
		}
		n += CountListening(data, tb.state, uid)
	}
	return n, nil
}

// CountListening counts the lines of one table (a header, then "sl local rem st ... uid timeout
// inode") in the state state and of uid.
func CountListening(data []byte, state string, uid uint32) int {
	n := 0
	want := strconv.FormatUint(uint64(uid), 10)
	sc := bufio.NewScanner(bytes.NewReader(data))
	for first := true; sc.Scan(); first = false {
		f := strings.Fields(sc.Text())
		if !first && len(f) >= 10 && f[3] == state && f[7] == want {
			n++
		}
	}
	return n
}
