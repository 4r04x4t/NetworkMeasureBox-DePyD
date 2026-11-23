package netx

import (
	"errors"
	"testing"
)

// SPD1-R10: rx_bytes and tx_bytes as uint64; a missing or malformed file is an error, never 0.
func TestLinkCounters(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "eth0/statistics/rx_bytes", "18446744073709551615\n")
	writeFile(t, dir, "eth0/statistics/tx_bytes", "0\n")
	writeFile(t, dir, "bad0/statistics/rx_bytes", "12\n")
	writeFile(t, dir, "bad0/statistics/tx_bytes", "-1\n")
	src := Sources{ClassNet: dir}
	c, err := LinkCounters(src, "eth0")
	if err != nil || c != (Counters{RxBytes: 1<<64 - 1, TxBytes: 0}) {
		t.Fatalf("eth0: %+v %v", c, err)
	}
	for _, link := range []string{"bad0", "none0"} {
		if c, err := LinkCounters(src, link); err == nil {
			t.Errorf("%s: %+v without an error", link, c)
		}
	}
	if _, err := LinkCounters(src, "../eth0"); !errors.Is(err, ErrBadLink) {
		t.Errorf("a path as link: %v", err)
	}
	writeFile(t, dir, "big0/statistics/rx_bytes", "1"+string(make([]byte, 40))+"\n")
	if _, err := LinkCounters(src, "big0"); err == nil {
		t.Error("an oversized file was read")
	}
}

// SPD1-R10: the one-line form only.
func TestParseCounter(t *testing.T) {
	for _, bad := range []string{"", "\n", "12", "12\n\n", " 12\n", "1e3\n", "+1\n", "18446744073709551616\n", "0x10\n", "٣\n"} {
		if n, err := ParseCounter([]byte(bad)); err == nil {
			t.Errorf("%q: %d", bad, n)
		}
	}
	if n, err := ParseCounter([]byte("42\n")); err != nil || n != 42 {
		t.Fatalf("42: %d %v", n, err)
	}
}

func FuzzParseCounter(f *testing.F) {
	f.Add([]byte("42\n"))
	f.Add([]byte("x"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if _, err := ParseCounter(data); err == nil && (len(data) < 2 || data[len(data)-1] != '\n') {
			t.Fatalf("%q accepted", data)
		}
	})
}
