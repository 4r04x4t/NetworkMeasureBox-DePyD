//go:build !router

package llmbundle

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Section 2: the measuring link's state and counters from /sys/class/net (Python ran ethtool).
// EEE, pause frames, the partner's modes and the offloads need the ethtool ioctl, which the
// daemon's system call filter does not allow; the section says so instead of guessing.

const (
	sysNet      = "/sys/class/net"
	maxIfName   = 15
	noEthtool   = "not available (needs the ethtool interface, which the daemon's system call filter does not allow)"
	cleanVerdct = "> **Physical Layer Health Verdict**: 🟢 Physical Ethernet link is clean. 0 receive errors and 0 CRC errors."
)

var errNoIface = errors.New("no measuring interface known")

// validIface: a kernel interface name, so that it cannot leave /sys/class/net.
func validIface(s string) bool {
	if s == "" || len(s) > maxIfName || s == "." || s == ".." {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.:@-") == ""
}

// sysValue is one attribute of a link; false when it cannot be read.
func sysValue(f Files, iface, attr string) (string, bool) {
	return readText(f, path.Join(sysNet, iface, attr))
}

// counter is one statistics counter; false when missing.
func counter(f Files, iface, name string) (uint64, bool) {
	s, ok := sysValue(f, iface, "statistics/"+name)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 10, 64)
	return v, err == nil
}

func writePHY(_ context.Context, in *input) ([]string, error) {
	iface := measuringIface(in)
	if !validIface(iface) {
		return nil, errNoIface
	}
	f := in.d.Files
	get := func(attr string) string { return orNA(sysValue(f, iface, attr)) }
	speed := get("speed")
	if speed != "N/A" && !strings.HasPrefix(speed, "-") {
		speed += " Mb/s"
	}
	out := []string{"### 2.1 Interface Link State & PHY Parameters (" + code(iface) + ")",
		"- **Link Speed**: " + code(speed) + " | **Duplex**: " + code(get("duplex")) + " | **Operational State**: " +
			code(get("operstate")) + " | **Carrier**: " + code(get("carrier")) + " | **MTU**: " + code(get("mtu")),
		"- **Carrier Transitions**: " + code(get("carrier_changes")) +
			" (Frequent carrier transitions indicate faulty cabling, switch negotiation mismatch, or PHY link flapping)",
		"- **Auto-Negotiation, EEE, Flow Control (Pause Frames), Switch Partner Modes**: " + noEthtool, ""}
	return append(out, counterLines(f, iface)...), nil
}

// counterLines are section 2.2: the counters and the verdict on them.
func counterLines(f Files, iface string) []string {
	c := func(n string) string {
		if v, ok := counter(f, iface, n); ok {
			return strconv.FormatUint(v, 10)
		}
		return dash
	}
	out := []string{"### 2.2 Interface Hardware Counters (" + code(iface) + ")"}
	out = append(out, header("Direction", "Packets", "Bytes", "Errors", "Dropped", "Framing / CRC / Carrier")...)
	out = append(out,
		row("**RX (Inbound)**", c("rx_packets"), c("rx_bytes"), "**"+c("rx_errors")+"**", "**"+c("rx_dropped")+"**",
			"CRC: "+c("rx_crc_errors")+", Frame: "+c("rx_frame_errors")),
		row("**TX (Outbound)**", c("tx_packets"), c("tx_bytes"), "**"+c("tx_errors")+"**", "**"+c("tx_dropped")+"**",
			"Carrier: "+c("tx_carrier_errors")+", Collisions: "+c("collisions")), "")
	rxErr, ok1 := counter(f, iface, "rx_errors")
	crc, ok2 := counter(f, iface, "rx_crc_errors")
	switch {
	case !ok1 && !ok2:
		out = append(out, "> **Physical Layer Health Verdict**: unknown (the counters cannot be read).")
	case rxErr == 0 && crc == 0:
		out = append(out, cleanVerdct)
	default:
		out = append(out, fmt.Sprintf("> **Physical Layer Health Verdict**: 🔴 **PHYSICAL LAYER ISSUE DETECTED**: "+
			"%d receive errors, %d CRC errors. Inspect or replace the Ethernet cable.", rxErr, crc))
	}
	return out
}

func writeSteering(_ context.Context, in *input) ([]string, error) {
	iface := measuringIface(in)
	if !validIface(iface) {
		return nil, errNoIface
	}
	return steeringLines(in.d.Files, iface), nil
}

// steeringLines are section 2.4: packet steering of the first queues.
func steeringLines(f Files, iface string) []string {
	rps, ok := sysValue(f, iface, "queues/rx-0/rps_cpus")
	desc := "not available (no receive queue file)"
	if ok {
		desc = "🟢 spread over several cores"
		if strings.Trim(rps, "0,") == "" {
			desc = "⚠️ Disabled (0 - CPU0 bottleneck risk during gigabit traffic)"
		}
	}
	return []string{"- **Interface**: " + code(iface),
		"- **Receive Packet Steering (RPS)**: " + code(orNA(rps, ok)) + " (" + desc + ")",
		"- **Transmit Packet Steering (XPS)**: " + code(orNA(sysValue(f, iface, "queues/tx-0/xps_cpus"))),
		"- **IRQ Balance Daemon**: not available (the daemon asks no service manager)",
		"- **Hardware NIC Offloads**: " + noEthtool}
}
