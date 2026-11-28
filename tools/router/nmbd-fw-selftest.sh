#!/usr/bin/env bash
# nmbd-fw (brief RT-1043b5, B5-R2..R10): the nmbd package's own fw4 include.
#   in a rootfs copy  nmbd-fw-cases.sh: the package's uci-defaults script and prerm under the image's
#                     uci, and what the image's fw4 prints (no ubus) for the stock firewall and for
#                     the image's first-boot firewall, without and with the section, with RT-1043u3's
#                     guard include before and after it
#   on the PC         the prints: no warning, the rule once, in chain input after the loopback accept
#                     and before the established accept and every zone jump; the image's print
#                     without the section equals fw-render.golden (the fixture is the image's) and
#                     with it differs by that include line alone; U-R11's rules (render_rules) hold;
#                     then the prints, the include files put in place of their include lines, loaded
#                     with the PC's nft into a private network namespace (fw-netns.sh): the stock
#                     firewall gives fw-nmbd-stock.want, the image's fw-nmbd-image.want (the image's
#                     fw-netns.want with TCP 8080 open from private sources on the uplinks: owner
#                     decision B of RT-WEB-1), whatever the
#                     order of the guard; the stock print without the include must open TCP 8080 on
#                     wlan0 and mob0 (the plant: a matrix that cannot see the include proves nothing)
# Usage: tools/router/nmbd-fw-selftest.sh --rootfs DIR
# Exit: 0 all cases passed, 1 a case failed, 2 usage or environment.
# shellcheck disable=SC2015,SC2016 # "a && pass || fail": pass is an echo; the inner shell expands its own text
set -euo pipefail

[ "$#" -eq 2 ] && [ "$1" = --rootfs ] || { echo 'usage: nmbd-fw-selftest.sh --rootfs DIR' >&2; exit 2; }
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly ROOTFS HERE
readonly FILES="$HERE/files"
readonly NFT="$FILES/etc/nmbd/fw4-ports.nft"
readonly STOCK_WANT="$HERE/fw-nmbd-stock.want"
readonly IMAGE_WANT="$HERE/fw-nmbd-image.want"
readonly PORTS_STOCK_WANT="$HERE/fw-nmbd-ports-stock.want"
readonly PORTS_IMAGE_WANT="$HERE/fw-nmbd-ports-image.want"
# the rule file as reviewed (round 2, F1): a narrowed or widened rule is a change of this copy too
readonly RULE_WANT="$HERE/fw4-ports.want"
readonly RULE_MARK='comment "nmbd-ports: '
# RT-1043u3's guard include (brief RT-1043u 4.7), as its nmb-ssh-guard writes it for br-lan
readonly GUARD_PATH=/etc/nmb-guard/lan-ssh.nft
readonly GUARD_RULE='iifname "br-lan" tcp dport 22 accept'
[ -x "$ROOTFS/bin/busybox" ] && [ -f "$ROOTFS/usr/share/firewall4/main.uc" ] || { echo "$ROOTFS is not the 22.03.7 rootfs" >&2; exit 2; }
unshare --map-auto --map-root-user true 2>/dev/null || { echo 'unshare --map-auto (subuid range) is needed' >&2; exit 2; }
# shellcheck source=tools/router/uplink-selftest.sh
. "$HERE/uplink-selftest.sh"

T=$(mktemp -d)
trap 'unshare --map-auto --map-root-user rm -rf -- "$T"' EXIT
R="$T/r"
failed=0
pass() { echo "PASS $1"; }
fail() {
	echo "FAIL $1: $2"
	failed=1
}

# uci_file: "uci show" lines (stdin) as a uci configuration file, sections in their order
uci_file() {
	awk '
		/^[a-z]+\.[^.=]+=[a-z]+$/ {
			name = $0; sub(/^[a-z]+\./, "", name); sub(/=.*/, "", name)
			type = $0; sub(/^[^=]*=/, "", type)
			printf "\nconfig %s", type
			if (name !~ /^@/) printf " \047%s\047", name
			printf "\n"
			next
		}
		{
			opt = $0; sub(/^[a-z]+\.[^.=]+\./, "", opt); sub(/=.*/, "", opt)
			val = $0; sub(/^[^=]*=/, "", val)
			n = split(val, parts, /\047 \047/)
			if (n == 1) { printf "\toption %s %s\n", opt, val; next }
			for (i = 1; i <= n; i++) {
				p = parts[i]
				if (i > 1) p = "\047" p
				if (i < n) p = p "\047"
				printf "\tlist %s %s\n", opt, p
			}
		}'
}

# fixtures: the rootfs copy, the package's files, the stub fw4, the firewall files
fixtures() {
	local d="$T/in"
	mkdir -p -- "$d/bin" "$d/out"
	cp -- "$HERE/nmbd-fw-cases.sh" "$d/cases.sh"
	cp -- "$FILES/etc/uci-defaults/95-nmbd-fw4" "$d/95-nmbd-fw4"
	cp -- "$HERE/control/prerm" "$d/prerm"
	printf '#!/bin/sh\necho "$*" >>/test/fw4.rec\n' >"$d/bin/fw4"
	chmod 0755 "$d/bin/fw4"
	# the devices netifd names for the zones (no ubus here): br-lan for lan, eth0.2 for wan
	awk '{ print } $1 == "option" && $2 == "name" && $3 == "lan" { print "\toption\tdevice\t\047br-lan\047" }
		$1 == "option" && $2 == "name" && $3 == "wan" { print "\toption\tdevice\t\047eth0.2\047" }' \
		"$ROOTFS/etc/config/firewall" >"$d/firewall.stock"
	[ "$(grep -c 'option	device' "$d/firewall.stock")" -eq 2 ] || { echo 'the stock firewall has no zones lan and wan' >&2; exit 2; }
	grep '^firewall\.' -- "$HERE/uplink-first-boot.want" | uci_file >"$d/firewall.image"
	printf '%s\n' 'set firewall.nmb_lanssh=include' "set firewall.nmb_lanssh.type='nftables'" \
		"set firewall.nmb_lanssh.path='$GUARD_PATH'" "set firewall.nmb_lanssh.position='chain-prepend'" \
		"set firewall.nmb_lanssh.chain='input'" >"$d/guard.batch"
	printf '%s\n' "$GUARD_RULE" >"$d/lan-ssh.nft"
	unshare --map-auto --map-root-user sh -c '
		set -e
		cp -a -- "$1" "$2"
		chmod u+w "$2/etc" "$2"
		mkdir -p "$2/etc/nmbd" "$2/etc/nmb-guard" "$2/proc" "$2/tmp/run"
		cp -- "$3" "$2/etc/nmbd/fw4-ports.nft"
		cp -- "$4/lan-ssh.nft" "$2$5"
		cp -a -- "$4" "$2/test"
	' sh "$ROOTFS" "$R" "$NFT" "$d" "$GUARD_PATH"
}

# inlined PRINT OUT: the print with each include of the package and of the guard replaced by the
# rules of its file (the paths are the router's, not the PC's)
inlined() {
	local rules
	rules=$(grep -v '^[[:space:]]*#' -- "$NFT" | grep .)
	awk -v nmbd="$rules" -v guard="$GUARD_RULE" -v gp="$GUARD_PATH" '
		$0 == "\t\tinclude \"/etc/nmbd/fw4-ports.nft\"" { print "\t\t" nmbd; next }
		$0 == "\t\tinclude \"" gp "\"" { print "\t\t" guard; next }
		{ print }' "$1" >"$2"
}

# placed FILE: one line about where the rules sit in chain input, or nothing when they are right:
# each once (as many marked lines as the rule file has rules), in chain input, after the loopback
# accept, before the established accept and every jump
placed() {
	local want
	want=$(grep -v '^[[:space:]]*#' -- "$NFT" | grep -c .)
	awk -v mark="$RULE_MARK" -v want="$want" '
		/^\tchain [a-z_0-9]+ \{$/ { chain = $2; next }
		/^\t\}$/ { chain = ""; next }
		index($0, mark) { n++; if (chain != "input") print "the rule is in chain " chain; if (!lo) print "the rule is before the loopback accept"; if (est || jump) print "the rule is after the established accept or a zone jump"; next }
		chain == "input" && /iifname "lo" accept/ { lo = 1 }
		chain == "input" && /ct state established,related accept/ { est = 1 }
		chain == "input" && / jump input_/ { jump = 1 }
		END { if (n != want) print "the rules are printed " n + 0 " times, the file has " want }' "$1"
}

# matrix_is NAME PRINT WANT: the inlined print enforced must give WANT
matrix_is() {
	local rc=0
	inlined "$2" "$T/$1.nft"
	"$HERE/fw-netns.sh" --want "$3" "$T/$1.nft" >"$T/$1.matrix" 2>&1 || rc=$?
	case "$rc" in
	0) pass "netns-$1" ;;
	1) fail "netns-$1" "not ${3##*/}: $(grep '^[<>]' "$T/$1.matrix" | sed 's/ from [^:]*:/:/' | sort | uniq -c | tr -s ' ' | tr '\n' ';')" ;;
	*) echo "fw-netns.sh cannot run ($rc): $(cat "$T/$1.matrix")" >&2; exit 2 ;;
	esac
}

fixtures
rc=0
unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/cases.sh || rc=$?
[ "$rc" -eq 0 ] || failed=1
O="$R/test/out"

# B5-R6: every print with the section: the rule where it must be
for p in stock-nmbd image-nmbd image-guard-first image-guard-last stock-guard-first stock-guard-last; do
	inlined "$O/$p.nft" "$T/$p.placed.nft"
	out=$(placed "$T/$p.placed.nft")
	[ -z "$out" ] && pass "placed-$p" || fail "placed-$p" "$out"
done
# the image fixture is the image: its print without the section is the golden one, and the section
# adds its include line and nothing else
if cmp -s -- "$O/image-none.nft" "$UPLINK_GOLDEN"; then pass fixture-is-the-image; else
	fail fixture-is-the-image "$(diff -- "$UPLINK_GOLDEN" "$O/image-none.nft" | grep '^[<>]' | head -5 | tr '\n' ' ')"
fi
d=$(diff -- "$O/image-none.nft" "$O/image-nmbd.nft" | grep '^[<>]' || true)
[ "$d" = $'> \t\tinclude "/etc/nmbd/fw4-ports.nft"' ] && pass render-image-one-line || fail render-image-one-line "$d"
# B5-R8: U-R11 and the other rules of RT-1043u 6.2 hold with the rule in place
inlined "$O/image-nmbd.nft" "$T/image-rules.nft"
out=$(render_rules "$T/image-rules.nft")
[ -z "$out" ] && pass render-rules-image || fail render-rules-image "$out"

# ports_is NAME PRINT WANT: the inlined print, every NMB port over TCP and UDP (fw-netns.sh
# --ports), must give WANT; ports_plant NAME PRINT LINE...: it must not, and each LINE (a line of
# the matrix found instead) must be in the difference
ports_is() {
	local rc=0
	inlined "$2" "$T/$1.p.nft"
	"$HERE/fw-netns.sh" --ports --want "$3" "$T/$1.p.nft" >"$T/$1.ports" 2>&1 || rc=$?
	case "$rc" in
	0) pass "ports-$1" ;;
	1) fail "ports-$1" "not ${3##*/}: $(grep '^[<>]' "$T/$1.ports" | sed 's/ from [^:]*:/:/' | sort | uniq -c | tr -s ' ' | tr '\n' ';')" ;;
	*) echo "fw-netns.sh --ports cannot run ($rc): $(cat "$T/$1.ports")" >&2; exit 2 ;;
	esac
}
ports_plant() {
	local name=$1 print=$2 rc=0 l miss=''
	shift 2
	"$HERE/fw-netns.sh" --ports --want "$PORTS_STOCK_WANT" "$print" >"$T/$name.ports" 2>&1 || rc=$?
	for l in "$@"; do grep -qxF -- "> $l" "$T/$name.ports" || miss="$miss [$l]"; done
	[ "$rc" -eq 1 ] && [ -z "$miss" ] && pass "plant-$name" || fail "plant-$name" "exit $rc; not seen:$miss"
}

# the rule file is the reviewed one
cmp -s -- "$NFT" "$RULE_WANT" && pass rule-file-exact || fail rule-file-exact "$NFT is not ${RULE_WANT##*/}"

# B5-R7..R9: enforced
matrix_is stock-nmbd "$O/stock-nmbd.nft" "$STOCK_WANT"
matrix_is image-nmbd "$O/image-nmbd.nft" "$IMAGE_WANT"
matrix_is image-guard-first "$O/image-guard-first.nft" "$IMAGE_WANT"
matrix_is image-guard-last "$O/image-guard-last.nft" "$IMAGE_WANT"
# the image's matrix with the include is the image's own (fw-netns.want, RT-1043u) but for TCP
# 8080 from the private kinds on the three uplinks: nothing else may differ
d=$( (diff -- "$UPLINK_MATRIX" "$IMAGE_WANT" || true) | grep '^[<>]' | sed -E 's/^([<>]) in (eth0\.2|wlan0|mob0) tcp\/8080 from (10\/8|172\.16\/12|192\.168\/16|169\.254\/16|unique-local-v6|link-local-v6): (closed|open)$/\1 \4/' | sort | uniq -c | tr -s ' ' | tr '\n' ';')
[ "$d" = ' 18 < closed; 18 > open;' ] && pass image-want-differs-by-8080 || fail image-want-differs-by-8080 "$d"
matrix_is stock-guard-first "$O/stock-guard-first.nft" "$STOCK_WANT"
matrix_is stock-guard-last "$O/stock-guard-last.nft" "$STOCK_WANT"
# every NMB port, TCP and UDP, from IPv4 and IPv6, in and across to the LAN side's addresses
ports_is stock-nmbd "$O/stock-nmbd.nft" "$PORTS_STOCK_WANT"
ports_is image-nmbd "$O/image-nmbd.nft" "$PORTS_IMAGE_WANT"
# the checker's plant (round 2, F1): the rule narrowed to TCP 8080; UDP and the other TCP ports
# must be seen open on the uplinks of the stock firewall
inlined "$O/stock-nmbd.nft" "$T/narrow.nft"
sed -i 's/meta l4proto { tcp, udp } th dport { 80, 5201, 8080, 8443 }/tcp dport 8080/' "$T/narrow.nft"
if cmp -s "$T/narrow.nft" "$T/stock-nmbd.p.nft"; then fail plant-narrow 'the sed changed nothing'; else
	ports_plant narrow "$T/narrow.nft" 'in wlan0 udp/5201 from public-v4: open' 'in mob0 tcp/80 from public-v6: open' \
		'cross wlan0 to br-lan udp/8443 from public-v4: open' 'in wlan0 udp/80 from link-local-v6: open'
fi
# the checker's plant (RT-WEB-1 round 2): the web accept rules widened to every source; TCP 8080
# from a public source must then be seen open on the uplinks
inlined "$O/stock-nmbd.nft" "$T/wide.nft"
sed -i -E 's/ip6? saddr \{ [^}]* \} accept comment "nmbd-ports: web/accept comment "nmbd-ports: web/' "$T/wide.nft"
if cmp -s "$T/wide.nft" "$T/stock-nmbd.p.nft"; then fail plant-wide 'the sed changed nothing'; else
	ports_plant wide "$T/wide.nft" 'in eth0.2 tcp/8080 from public-v4: open' 'in wlan0 tcp/8080 from public-v6: open' \
		'in mob0 tcp/8080 from public-v4: open'
fi
# the plant: the stock print without the include; TCP 8080 must be seen open on wlan0 and mob0
inlined "$O/stock-none.nft" "$T/plant.nft"
prc=0
"$HERE/fw-netns.sh" --want "$STOCK_WANT" "$T/plant.nft" >"$T/plant.matrix" 2>&1 || prc=$?
if [ "$prc" -eq 1 ] && grep -q '^> in wlan0 tcp/8080 from public-v4: open$' "$T/plant.matrix" &&
	grep -q '^> in mob0 tcp/8080 from public-v4: open$' "$T/plant.matrix"; then
	pass plant-no-include
else
	fail plant-no-include "exit $prc; the matrix did not see TCP 8080 open on wlan0 and mob0 without the include"
fi
exit "$failed"
