#!/usr/bin/env bash
# fw-netns (brief RT-1043u 6.2, "as enforced"): a ruleset as the image's fw4 prints it is loaded
# with the PC's nft into a private network namespace (unshare -rn, no privilege), and real
# connections say what it lets in. The namespace is "the router": four cable ends named as the
# zones of the design name their devices (br-lan, eth0.2, wlan0, mob0), each with a peer in a
# namespace of its own, a listener on TCP 22 (where dropbear listens) and one on TCP 8080 (any
# other service). From every peer: both ports from eight kinds of source address, ping over IPv4
# and IPv6, and a ping to every other peer, which the router would have to forward.
# Addresses: documentation ranges stand for public ones (192.0.2.0/24, 198.51.100.0/24,
# 203.0.113.0/24, 2001:db8::/32); the private and link-local ones are those the ssh rule names.
# Before the ruleset is loaded the whole matrix is asked once and every probe must find the router
# open and forwarding: a probe that cannot see "open" proves nothing, and whatever is closed
# afterwards is closed by the ruleset. A ruleset nft refuses is said so in the first line and the
# matrix is then that of a router without rules (fw4 loads all or nothing).
# The limit of this test: the PC's kernel and nft, not the image's nft 1.0.2 on its 5.10 kernel.
# --ports (brief RT-1043b5, the nmbd package's include): the matrix of NMB's ports instead: TCP 22
# and TCP and UDP 80, 5201, 8080, 8443 (listeners of fw-netns-udp.py) on every side from a public,
# a private and a link-local IPv4/IPv6 source, and from each uplink's peer to the LAN side's
# public-like addresses (cross); a UDP probe is open when its datagram arrived within UDP_WAIT.
# --wg: a fifth cable nmbwg0 (the WireGuard zone of nmb-wg), for either matrix.
# Usage: fw-netns.sh [--wg] [--ports] [--want FILE] RULESET
#   prints the matrix, one line per probe; with --want it must equal FILE.
# Exit: 0 printed (and equal), 1 not equal to FILE, 2 usage or "cannot run" (never a silent pass).
# shellcheck disable=SC2015,SC2016 # "a && b || cannot"; the inner shell expands its own text
set -euo pipefail

IFACES=(br-lan eth0.2 wlan0 mob0)
# --wg (RTFINAL): a fifth cable nmbwg0, the device of nmb-wg's zone nmbwg (a veth stands for the
# WireGuard link: the ruleset sees only the device name); FW_NETNS_WG carries it into --inner
if [ "${1:-}" = --wg ] || [ "${FW_NETNS_WG:-}" = 1 ]; then
	IFACES+=(nmbwg0)
fi
readonly IFACES
readonly DOC4_ROUTER=(192.0.2.1 198.51.100.1 203.0.113.1 192.0.2.129 198.51.100.129)
readonly DOC4_PEER=(192.0.2.2 198.51.100.2 203.0.113.2 192.0.2.130 198.51.100.130)
readonly DOC4_BITS=25
# the kinds of source address, in the order of the matrix
readonly KINDS=(public-v4 10/8 172.16/12 192.168/16 169.254/16 public-v6 unique-local-v6 link-local-v6)
readonly PORTS=(22 8080)
readonly PEER_IF=up0
readonly CONNECT_LIMIT=2
# --ports: the ports, the kinds of source address, the UDP wait (tenths of 0.05 s)
readonly NMB_PORTS=(80 5201 8080 8443)
readonly NMB_TCP=(22 80 5201 8080 8443)
readonly NMB_KINDS=(public-v4 192.168/16 public-v6 link-local-v6)
readonly CROSS_KINDS=(public-v4 public-v6)
readonly UDP_WAIT=20
UDP_PY="$(dirname -- "${BASH_SOURCE[0]}")/fw-netns-udp.py"
readonly UDP_PY

usage() {
	echo 'usage: fw-netns.sh [--wg] [--ports] [--want FILE] RULESET' >&2
	exit 2
}
cannot() {
	printf 'fw-netns: cannot run: %s\n' "$1" >&2
	exit 2
}

# addr WHO KIND K: the address of the router or the peer (WHO) on cable K (0-4) for a source kind
addr() {
	local host=1 n=$(($3 + 1))
	[ "$1" = router ] || host=2
	case "$2" in
	public-v4) if [ "$1" = router ]; then echo "${DOC4_ROUTER[$3]}"; else echo "${DOC4_PEER[$3]}"; fi ;;
	10/8) echo "10.0.$n.$host" ;;
	172.16/12) echo "172.16.$n.$host" ;;
	192.168/16) echo "192.168.$n.$host" ;;
	169.254/16) echo "169.254.$n.$host" ;;
	public-v6) echo "2001:db8:$n::$host" ;;
	unique-local-v6) echo "fd00:db8:$n::$host" ;;
	link-local-v6) echo "fe80::$host" ;;
	esac
}
bits() {
	case "$1" in
	public-v4) echo "$DOC4_BITS" ;;
	*v6) echo 64 ;;
	*) echo 24 ;;
	esac
}

# peer K CMD...: CMD inside the namespace of peer K
peer() {
	local k=$1
	shift
	nsenter -t "${peer_pid[$k]}" -n -- "$@"
}

# cable K: a peer namespace, the veth pair, every address on both ends, the peer's default routes
cable() {
	local k=$1 dev=${IFACES[$1]} kind a n=0
	unshare -n sh -c 'echo "$$" >"$1"; exec sleep 300' sh "$work/pid$k" &
	until [ -s "$work/pid$k" ]; do
		n=$((n + 1))
		[ "$n" -lt 200 ] || cannot 'a second network namespace was not made'
		sleep 0.05
	done
	peer_pid[k]=$(cat "$work/pid$k")
	ip link add name "$dev" type veth peer name "$PEER_IF" netns "${peer_pid[$k]}"
	ip link set "$dev" up
	peer "$k" ip link set lo up
	peer "$k" ip link set "$PEER_IF" up
	for kind in "${KINDS[@]}"; do
		a=''
		case "$kind" in *v6) a=nodad ;; esac
		# shellcheck disable=SC2086 # nodad or nothing
		ip addr add "$(addr router "$kind" "$k")/$(bits "$kind")" dev "$dev" $a
		# shellcheck disable=SC2086
		peer "$k" ip addr add "$(addr peer "$kind" "$k")/$(bits "$kind")" dev "$PEER_IF" $a
	done
	peer "$k" ip route add default via "$(addr router public-v4 "$k")"
	peer "$k" ip -6 route add default via "$(addr router public-v6 "$k")"
}

# connect K KIND PORT: open, or closed (refused, reset, no answer within CONNECT_LIMIT seconds, or
# no answer to the neighbour question that comes before the connection over IPv6)
connect() {
	local k=$1 src dst out
	src=$(addr peer "$2" "$k")
	dst=$(addr router "$2" "$k")
	if [ "$2" = link-local-v6 ]; then
		src="$src%$PEER_IF"
		dst="$dst%$PEER_IF"
	fi
	if out=$(peer "$k" nc -z -v -w "$CONNECT_LIMIT" -s "$src" "$dst" "$3" 2>&1); then
		echo open
		return 0
	fi
	case "$out" in
	*refused* | *'timed out'* | *'No route to host'*) echo closed ;;
	*) echo "error(${out##*: })" ;;
	esac
}
# pinged K FAMILY DESTINATION: answered or none
pinged() {
	if peer "$1" ping "-$2" -c 1 -W 1 -q "$3" >/dev/null 2>&1; then echo answered; else echo none; fi
}

listeners() {
	local p n=0
	for p in "${PORTS[@]}"; do
		# one socket for both families (the namespace's bindv6only is 0)
		nc -6 -l -k :: "$p" </dev/null >/dev/null 2>&1 &
		listener_pid+=("$!")
	done
	until [ "$(connect 0 public-v4 22)" = open ] && [ "$(connect 0 public-v6 8080)" = open ]; do
		n=$((n + 1))
		[ "$n" -lt 100 ] || cannot 'the listeners on TCP 22 and 8080 do not answer'
		sleep 0.05
	done
}

# control: without rules every probe of the matrix must find the router open and forwarding, or
# no "closed" below means anything
control() {
	matrix >"$work/control"
	if grep -qv -e ': open$' -e ': answered$' -- "$work/control"; then
		grep -v -e ': open$' -e ': answered$' -- "$work/control" >&2
		cannot 'without any rule not every probe finds the router open and forwarding'
	fi
}

matrix() {
	local k j kind p
	local -a late=()
	# The link-local probes run beside the others: where a rule refuses them, the PC's kernel
	# sends its reset to no link-local peer and each waits its whole time limit. (Not all probes
	# at once: the ruleset's own SYN limit, 25 a second, would then drop some.)
	for k in "${!IFACES[@]}"; do
		for p in "${PORTS[@]}"; do
			connect "$k" link-local-v6 "$p" >"$work/late.$k.$p" &
			late+=("$!")
		done
	done
	for k in "${!IFACES[@]}"; do
		for p in "${PORTS[@]}"; do
			for kind in "${KINDS[@]}"; do
				if [ "$kind" = link-local-v6 ]; then
					wait "${late[@]}"
					printf 'in %s tcp/%s from %s: %s\n' "${IFACES[$k]}" "$p" "$kind" "$(cat "$work/late.$k.$p")"
				else
					printf 'in %s tcp/%s from %s: %s\n' "${IFACES[$k]}" "$p" "$kind" "$(connect "$k" "$kind" "$p")"
				fi
			done
		done
		printf 'in %s ping v4: %s\n' "${IFACES[$k]}" "$(pinged "$k" 4 "$(addr router public-v4 "$k")")"
		printf 'in %s ping v6: %s\n' "${IFACES[$k]}" "$(pinged "$k" 6 "$(addr router public-v6 "$k")")"
	done
	for k in "${!IFACES[@]}"; do
		for j in "${!IFACES[@]}"; do
			[ "$j" != "$k" ] || continue
			printf 'forward %s to %s ping v4: %s\n' "${IFACES[$k]}" "${IFACES[$j]}" "$(pinged "$k" 4 "$(addr peer public-v4 "$j")")"
			printf 'forward %s to %s ping v6: %s\n' "${IFACES[$k]}" "${IFACES[$j]}" "$(pinged "$k" 6 "$(addr peer public-v6 "$j")")"
		done
	done
}

# ends K KIND DSTCABLE: "SRC DST" for a probe from peer K to the router's address on DSTCABLE
ends() {
	local src dst
	src=$(addr peer "$2" "$1")
	dst=$(addr router "$2" "$3")
	if [ "$2" = link-local-v6 ]; then
		src="$src%$PEER_IF"
		dst="$dst%$PEER_IF"
	fi
	echo "$src $dst"
}
# udp_probe K KIND PORT DSTCABLE: open when the datagram's token reached the listener
udp_probe() {
	local tok n=0
	# shellcheck disable=SC2046 # two words
	set -- "$@" $(ends "$1" "$2" "$4")
	tok="u-$1-$2-$3-$4-$RANDOM$RANDOM"
	peer "$1" python3 -I "$UDP_PY" send "$5" "$6" "$3" "$tok" 2>/dev/null || { echo 'error(send)'; return 0; }
	while [ "$n" -lt "$UDP_WAIT" ]; do
		grep -qxF -- "$tok" "$work/udp.rx" && { echo open; return 0; }
		sleep 0.05
		n=$((n + 1))
	done
	echo closed
}
# tcp_probe K KIND PORT DSTCABLE: open when the connection was made
tcp_probe() {
	# shellcheck disable=SC2046 # two words
	set -- "$@" $(ends "$1" "$2" "$4")
	if peer "$1" nc -z -w "$CONNECT_LIMIT" -s "$5" "$6" "$3" >/dev/null 2>&1; then echo open; else echo closed; fi
}
ports_listeners() {
	local n=0
	: >"$work/udp.rx"
	python3 -I "$UDP_PY" listen "$work/udp.rx" "${NMB_PORTS[@]}" </dev/null >/dev/null 2>&1 &
	listener_pid+=("$!")
	nc -6 -l -k :: 22 </dev/null >/dev/null 2>&1 &
	listener_pid+=("$!")
	until [ "$(tcp_probe 0 public-v4 22 0)" = open ] && [ "$(tcp_probe 0 public-v6 8443 0)" = open ]; do
		n=$((n + 1))
		[ "$n" -lt 100 ] || cannot 'the listeners of --ports do not answer'
		sleep 0.05
	done
}
# ports_cable K: the lines of cable K (in, then for an uplink cross)
ports_cable() {
	local k=$1 kind p dev=${IFACES[$1]}
	for p in "${NMB_PORTS[@]}"; do
		for kind in "${NMB_KINDS[@]}"; do
			printf 'in %s udp/%s from %s: %s\n' "$dev" "$p" "$kind" "$(udp_probe "$k" "$kind" "$p" "$k")"
		done
	done
	for p in "${NMB_TCP[@]}"; do
		for kind in "${NMB_KINDS[@]}"; do
			printf 'in %s tcp/%s from %s: %s\n' "$dev" "$p" "$kind" "$(tcp_probe "$k" "$kind" "$p" "$k")"
		done
	done
	[ "$k" -ne 0 ] || return 0
	for p in "${NMB_PORTS[@]}"; do
		for kind in "${CROSS_KINDS[@]}"; do
			printf 'cross %s to %s udp/%s from %s: %s\n' "$dev" "${IFACES[0]}" "$p" "$kind" "$(udp_probe "$k" "$kind" "$p" 0)"
		done
	done
	for p in "${NMB_TCP[@]}"; do
		for kind in "${CROSS_KINDS[@]}"; do
			printf 'cross %s to %s tcp/%s from %s: %s\n' "$dev" "${IFACES[0]}" "$p" "$kind" "$(tcp_probe "$k" "$kind" "$p" 0)"
		done
	done
}
# ports_matrix: the cables side by side (each probe waits for its own answer), printed in order
ports_matrix() {
	local k
	local -a run=()
	for k in "${!IFACES[@]}"; do
		ports_cable "$k" >"$work/ports.$k" &
		run+=("$!")
	done
	wait "${run[@]}"
	for k in "${!IFACES[@]}"; do cat -- "$work/ports.$k"; done
}
ports_lines() {
	local up=$((${#IFACES[@]} - 1))
	echo $((1 + ${#IFACES[@]} * (${#NMB_PORTS[@]} + ${#NMB_TCP[@]}) * ${#NMB_KINDS[@]} + up * (${#NMB_PORTS[@]} + ${#NMB_TCP[@]}) * ${#CROSS_KINDS[@]}))
}

# inner WORK RULESET [ports]: runs inside the private namespace
inner() {
	local k
	work=$1
	peer_pid=()
	listener_pid=()
	trap 'for p in "${listener_pid[@]}" "${peer_pid[@]}"; do kill "$p" 2>/dev/null || true; done' EXIT
	ip link set lo up || cannot 'the loopback of the private namespace cannot be set up'
	sysctl -q -w net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1 >/dev/null || cannot 'forwarding cannot be switched on in the private namespace'
	for k in "${!IFACES[@]}"; do
		cable "$k" || cannot "the cable ${IFACES[$k]} cannot be made (veth)"
	done
	if [ "$3" = ports ]; then
		ports_listeners
		ports_matrix >"$work/control"
		if grep -qv ': open$' -- "$work/control"; then
			grep -v ': open$' -- "$work/control" >&2
			cannot 'without any rule not every probe of --ports finds the router open'
		fi
	else
		listeners
		control
	fi
	# the image's own include line names a folder of the router, not of the PC
	grep -v '^[[:space:]]*include "/etc/nftables\.d/\*\.nft"$' -- "$2" >"$work/ruleset.nft" || true
	if [ -s "$work/ruleset.nft" ] && nft -f "$work/ruleset.nft" 2>"$work/nft.err"; then
		echo 'ruleset: loaded'
	else
		echo 'ruleset: refused by nft, no rule is loaded'
	fi
	if [ "$3" = ports ]; then ports_matrix; else matrix; fi
}

if [ "${1:-}" = --inner ]; then
	[ "$#" -eq 4 ] || usage
	inner "$2" "$3" "$4"
	exit 0
fi
if [ "${1:-}" = --wg ]; then
	export FW_NETNS_WG=1
	shift
fi
mode=zones
if [ "${1:-}" = --ports ]; then
	mode=ports
	shift
fi
want=''
if [ "${1:-}" = --want ]; then
	[ "$#" -eq 3 ] || usage
	want=$2
	shift 2
	[ -r "$want" ] || usage
fi
[ "$#" -eq 1 ] && [ -r "$1" ] || usage
[ "$mode" = zones ] || command -v python3 >/dev/null || cannot 'python3 is not on this PC (--ports)'
for t in unshare nsenter ip nft nc ping sysctl; do
	command -v "$t" >/dev/null || cannot "$t is not on this PC"
done
unshare -rn true 2>/dev/null || cannot 'unshare -rn (user and network namespace) is refused'
unshare -rn nft list tables >/dev/null 2>&1 || cannot 'nft does not work in a private namespace (nf_tables)'
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
rc=0
unshare -rn "${BASH_SOURCE[0]}" --inner "$work" "$1" "$mode" >"$work/matrix" || rc=$?
[ "$rc" -eq 0 ] || { [ "$rc" -eq 2 ] && exit 2 || cannot "the run inside the namespace ended with $rc"; }
lines=$((1 + ${#IFACES[@]} * (${#PORTS[@]} * ${#KINDS[@]} + 2) + ${#IFACES[@]} * (${#IFACES[@]} - 1) * 2))
[ "$mode" = zones ] || lines=$(ports_lines)
[ "$(wc -l <"$work/matrix")" -eq "$lines" ] || cannot 'the matrix is not complete'
cat -- "$work/matrix"
! grep -q ': error' -- "$work/matrix" || cannot 'a probe ended with an error of its own (see the matrix)'
if [ -n "$want" ] && ! diff -- "$want" "$work/matrix" >"$work/diff"; then
	printf 'fw-netns: the matrix is not that of %s (< wanted, > found):\n' "$want" >&2
	grep '^[<>]' "$work/diff" >&2
	exit 1
fi
exit 0
