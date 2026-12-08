# shellcheck shell=bash
# The uplink part of hotplug-selftest.sh (sourced by it; R, T, HERE, ROOTFS and variant are its):
# brief RT-1043u 6.1 and 6.2, requirements U-R01 to U-R15.
#   in the rootfs copy   uplink-cases.sh with its two parts: both first-boot scripts under
#                        the image's uci, the result by its text, the walks, and what the image's
#                        fw4 prints for the result with no ubus to ask (fw-render)
#   on the PC            the print equals fw-render.golden; rules that hold whatever the text
#                        (render_rules); the print loaded with the PC's nft into a private network
#                        namespace gives the matrix fw-netns.want (fw-netns.sh); every firewall
#                        file a failed or cut boot left still lets ssh in on the cable; no file of
#                        the image names a resolver file or option (resolver_text)
# Then the planted scripts (uplink_plants): each drops or turns one rule of 91-nmb-uplink and must
# fail exactly the cases named for it; where a ruleset is printed for it, it must break exactly
# the rules and change exactly the lines of the matrix named for it.
# shellcheck disable=SC2016 # the sed texts are lines of the script
# sourced: the line repeats the strict mode the sourcing script has already set (tools/lib.sh rules)
set -euo pipefail

readonly UPLINK="$HERE/image-files/etc/uci-defaults/91-nmb-uplink"
readonly UPLINK_GOLDEN="$HERE/fw-render.golden"
readonly UPLINK_MATRIX="$HERE/fw-netns.want"

uplink_run() { unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/uplink.sh "/test/$1" "${@:2}"; }

# render_rules FILE: the rules a printed ruleset must keep whatever its text (brief RT-1043u 6.2;
# U-R08 to U-R11); prints one line per broken rule.
render_rules() {
	awk '
		# has22: the dport of the line names 22 alone, in a set, or inside a range (20-30, { 1-100 })
		function has22(line,   rest, items, n, i, a) {
			if (!match(line, /dport (\{[^}]*\}|[0-9]+(-[0-9]+)?)/)) return 0
			rest = substr(line, RSTART + 6, RLENGTH - 6)
			gsub(/[{} ]/, "", rest)
			n = split(rest, items, ",")
			for (i = 1; i <= n; i++) {
				if (split(items[i], a, "-") == 2) { if (a[1] + 0 <= 22 && a[2] + 0 >= 22) return 1 }
				else if (items[i] + 0 == 22) return 1
			}
			return 0
		}
		# maybe22: an accept of an uplink chain that may let TCP 22 in though it names no 22: no
		# protocol but TCP, and a port that is not a plain list (!=, <, >, a named set) or none
		function maybe22(line) {
			if (line !~ / accept( |$)/ || !tcp_possible(line)) return 0
			if (line !~ /dport /) return 1
			return line ~ /dport (!=|<|>|@)/
		}
		# tcp_possible: the protocol the line matches may be TCP: a tcp match, a protocol match whose
		# value is tcp (or 6), a set holding it, or a negation; or no protocol named at all
		function tcp_possible(line,   m) {
			if (line ~ /(^|[ \t])tcp /) return 1
			if (match(line, /(l4proto|ip protocol|ip6 nexthdr) (!= )?(\{[^}]*\}|[a-z0-9-]+)/)) {
				m = substr(line, RSTART, RLENGTH)
				return m ~ /!=/ || m ~ /(^|[ {,])(tcp|6)([ ,}]|$)/
			}
			return line !~ /(^|[ \t])(udp|icmp|icmpv6) /
		}
		/^\tchain [a-z_0-9]+ \{$/ { chain = $2; next }
		/^\t\}$/ { chain = ""; next }
		chain == "" { next }
		has22($0) { ssh++; if (chain != "input_wwan") print "TCP 22 is named in chain " chain }
		chain ~ /^input_(wan|wwan|mob)$/ && !has22($0) && maybe22($0) { ssh++; if (chain != "input_wwan") print "TCP 22 is named in chain " chain }
		(chain == "input_mob" || chain == "input_wan") && /tcp/ { print "chain " chain " names TCP" }
		/masquerade/ { print "chain " chain " masquerades" }
		chain ~ /^forward/ && /accept/ && !(chain == "forward" && /ct state established,related accept/) { print "chain " chain " accepts" }
		chain ~ /^input_(wan|wwan|mob)$/ && match($0, /udp dport [0-9]+/) {
			port = substr($0, RSTART + 10, RLENGTH - 10)
			if (port != 68 && port != 546) print "chain " chain " lets UDP " port " in"
		}
		chain ~ /^input_(wan|wwan|mob)$/ && $0 ~ ("^\t\tjump reject_from_" substr(chain, 7) "$") { rejects[chain] = 1 }
		chain == "input" && /policy accept;/ { policy = 1 }
		chain == "input" && /^\t\tiifname "[^"]*" jump input_/ { jumps = jumps $2 ">" $4 " " }
		END {
			if (ssh != 2) print "TCP 22 is named in " ssh + 0 " lines, not in 2"
			if (!policy) print "the input chain does not accept by policy"
			if (jumps != "\"br-lan\">input_lan \"eth0.2\">input_wan \"wlan0\">input_wwan \"mob0\">input_mob ") print "the input chain does not jump to the four zones by their devices"
			if (!rejects["input_wan"]) print "chain input_wan does not end in its reject"
			if (!rejects["input_wwan"]) print "chain input_wwan does not end in its reject"
			if (!rejects["input_mob"]) print "chain input_mob does not end in its reject"
		}' "$1" | LC_ALL=C sort -u
}

# render_range_plants: the golden print with one accept in chain input_mob that names 22 only
# through a range, a set with a range, a negation, a comparison, a named set, or names no port at
# all; render_rules must name each (needs no rootfs)
render_range_plants() {
	local p c out want
	for c in input_mob input_wwan input_wan; do
		# in input_wwan a third line about TCP 22 is the finding (two are the ssh rules)
		want="TCP 22 is named in chain $c"
		[ "$c" != input_wwan ] || want='TCP 22 is named in 3 lines, not in 2'
		for p in 'tcp dport 20-30' 'tcp dport { 1-100, 443 }' 'tcp dport { 80, 21-23 }' 'tcp dport != 80' \
			'tcp dport != { 80, 443 }' 'tcp dport >= 20' 'tcp dport < 100' 'tcp dport @nmb_ports' 'iifname "mob0"' \
			'meta l4proto tcp' 'ip saddr 192.0.2.0/24' 'meta l4proto { tcp, udp }' 'meta l4proto != udp' \
			'ip protocol { tcp, udp } th dport != 53' 'meta l4proto 6'; do
			awk -v c="$c" -v l="		$p accept" '$0 == "\tchain " c " {" { print; print l; next } { print }' "$UPLINK_GOLDEN" >"$T/range.nft"
			out=$(render_rules "$T/range.nft")
			case "$out" in
			*"$want"*) ;;
			*) echo "FAIL plant-ssh-port-range: render_rules does not see a possible TCP 22 in $c: $p accept: ${out:-nothing}"; return 1 ;;
			esac
		done
	done
	echo 'PASS plant-ssh-port-range (render_rules sees a possible TCP 22 in 15 kinds of accept in each of input_mob, input_wwan, input_wan: ranges, sets with ranges, !=, >=, <, a named set, no port, a protocol set with tcp, a protocol negation, protocol 6)'
}


# matrix_of FILE: the matrix of a printed ruleset (fw-netns.sh); "cannot run" ends the self-test
matrix_of() {
	local rc=0
	"$HERE/fw-netns.sh" "$1" >"$T/matrix" || rc=$?
	[ "$rc" -eq 0 ] || { echo "fw-netns.sh ended with $rc for $1" >&2; exit 2; }
}
# matrix_changes: how $T/matrix differs from the wanted one: the lines found instead, without the
# kind of source and counted ("in mob0 tcp/22: open x6"), joined by "; "
matrix_changes() {
	diff -- "$UPLINK_MATRIX" "$T/matrix" | sed -n 's/^> //p' | sed 's/ from [^:]*:/:/' | LC_ALL=C sort | uniq -c |
		awk '{ n = $1; sub(/^ *[0-9]+ /, ""); printf "%s%s x%d", sep, $0, n; sep = "; " }'
}
# resolver_text DIR: the lines of the image's files under DIR that name a resolver file or set a
# resolver option (U-R14: there must be none)
# usr/libexec/nmb-rcfg-areas is the one exception (RTUI3): the owner's static WAN sets its DNS
# servers from the router page; the probe's own uplinks still set none
resolver_text() { grep -rnE --exclude=nmb-rcfg-areas 'resolv\.conf|peerdns|dns_metric|\.dns(_search)?=' -- "$1" || true; }

# uplink_real: the cases with the script itself, then its print on the PC
uplink_real() {
	local f n=0 out bad=''
	uplink_run uplink.orig || return 1
	f="$R/test/out/uplink.orig.nft"
	if cmp -s -- "$f" "$UPLINK_GOLDEN"; then
		echo 'PASS fw-render-equals-golden'
	else
		echo 'FAIL fw-render-equals-golden: what fw4 prints is not tools/router/fw-render.golden (< golden, > printed):'
		diff -- "$UPLINK_GOLDEN" "$f" | grep '^[<>]' || true
		return 1
	fi
	out=$(render_rules "$f")
	[ -z "$out" ] || { printf 'FAIL fw-render-rules: %s\n' "$out"; return 1; }
	echo 'PASS fw-render-rules'
	render_range_plants || return 1
	matrix_of "$f"
	if ! cmp -s -- "$T/matrix" "$UPLINK_MATRIX"; then
		printf 'FAIL fw-netns-matrix: not tools/router/fw-netns.want: %s\n' "$(matrix_changes)"
		return 1
	fi
	echo "PASS fw-netns-matrix ($(wc -l <"$T/matrix") lines)"
	for f in "$R"/test/out/uplink.orig.walk-*.nft; do
		[ -e "$f" ] || break
		matrix_of "$f"
		n=$((n + 1))
		[ "$(grep '^in br-lan ' "$T/matrix")" = "$(grep '^in br-lan ' "$UPLINK_MATRIX")" ] || bad+=" ${f##*/}($(head -n 1 "$T/matrix"))"
	done
	if [ -n "$bad" ] || [ "$n" -lt 6 ]; then
		echo "FAIL fw-netns-cable-after-every-failed-boot: $n firewall files; the cable does not get everything in with:$bad"
		return 1
	fi
	echo "PASS fw-netns-cable-after-every-failed-boot ($n firewall files of failed and cut boots)"
	out=$(resolver_text "$HERE/image-files")
	[ -z "$out" ] || { printf 'FAIL resolver-text: %s\n' "$out"; return 1; }
	echo 'PASS resolver-text'
}

# planted_uplink NAME RUN WANT [RULES MATRIX]: the cases RUN with the planted script uplink.NAME:
# exactly the cases WANT (sorted, joined by blanks) must fail. With RULES and MATRIX (RUN then
# holds "render"): the ruleset fw4 prints for the planted first boot must break exactly the rules
# RULES (render_rules' lines joined by "; ", or "none") and change exactly the lines MATRIX of the
# matrix (matrix_changes, or "none"); it must never equal the golden text.
planted_uplink() {
	local out got f="$R/test/out/uplink.$1.nft" note=''
	# shellcheck disable=SC2086 # RUN is a list of case names
	out=$(uplink_run "uplink.$1" $2) || true
	got=$(printf '%s\n' "$out" | sed -n 's/^FAIL \([^:]*\):.*/\1/p' | LC_ALL=C sort | paste -sd' ' -)
	if [ "$got" != "$3" ]; then
		printf '%s\nFAIL plant-%s: not exactly these cases failed: %s\n' "$out" "$1" "$3"
		return 1
	fi
	if [ "$#" -gt 3 ]; then
		if cmp -s -- "$f" "$UPLINK_GOLDEN"; then
			echo "FAIL plant-$1: what fw4 prints for it is the golden text"
			return 1
		fi
		got=$(render_rules "$f" | paste -sd';' - | sed 's/;/; /g')
		if [ "${got:-none}" != "$4" ]; then
			echo "FAIL plant-$1: the printed ruleset breaks these rules: ${got:-none}; wanted: $4"
			return 1
		fi
		matrix_of "$f"
		got=$(matrix_changes)
		if [ "${got:-none}" != "$5" ]; then
			echo "FAIL plant-$1: the matrix changes in: ${got:-none}; wanted: $5"
			return 1
		fi
		note="; rules broken: $4; matrix: $5"
	fi
	echo "PASS plant-$1 (fails, as it must: ${3:-no case}$note)"
}

# uvariant NAME SEDEXPR: the planted script uplink.NAME
uvariant() { variant "uplink.$1" "$2" "$UPLINK"; }

# uplink_variants: the planted scripts. What each drops or turns:
#   guard-removed            the marker is set, and the script goes on all the same
#   identity-gate-removed    it does not ask whether 90-nmb-identity is done
#   lan-device-not-asked     it goes on without network.lan.device
#   no-log-line              an unfinished end writes nothing to the system log
#   marker-not-read-back     the marker is not read back from flash
#   no-read-back             a batch is not read back
#   interfaces-first         the interfaces are written before the firewall (the old order of 90)
#   zone-named-before-closed a new zone gets its name before its input REJECT
#   rule-source-first        the ssh rule gets its source zone before its list of sources
#   lanfix-rewritten         the network batch takes the address of lanfix away and sets it again
#   lan-metric-left-out, lanfix-metric-left-out, wan-metric-left-out, mob-below-wwan,
#   wwan6-device-removed, mob-device-removed, wan-not-asked: the values of brief 4.2
#   forwarding-kept, masq-kept, old-members-kept: what is taken out of the stock firewall stays
#   mob-input-accept         zone mob accepts input
#   default-input-reject     the default input policy is REJECT and zone lan names no device (why
#                            brief 4.5 point 2 keeps ACCEPT: the cable loses ssh)
#   mob-zone-without-device  zone mob names its networks only (finding F-2: open until netifd is asked)
#   ssh-from-mob, ssh-from-wan, ssh-from-any, ssh-source-list-removed: the ssh rule
#   helper-removed           zone mob lacks the ICMPv6 rule
#   bad-option               a zone has an option fw4 warns about
#   dropbear-interface, resolver-written, ntp-server-on, wpad-left-on: what must not be touched
#   wpad-rule-not-asked      the service is switched off whatever the Wi-Fi settings say
#   wpad-open-without-rules  without the rule file the service is left as it is
uplink_variants() {
	local before_marker='/^# the marker goes into flash after all of the above$/i'
	uvariant guard-removed '/^nmb_line "\$nmb_sys" "system\.nmb\.uplink=.1." && { nmb_wpad_follow; exit 0; }$/d'
	uvariant identity-gate-removed '/^nmb_line "\$nmb_sys" "system\.nmb\.identity=.1." && /,/^\tnmb_end .90-nmb-identity is not done/d'
	uvariant lan-device-not-asked '/^nmb_name_ok "\$nmb_dev" || nmb_end /d'
	uvariant no-log-line '/^\tlogger -t nmb-uplink /d'
	uvariant marker-not-read-back '/^\[ "\$(nmb_flash system get system\.nmb\.uplink)" = 1 \] || nmb_end /d'
	uvariant no-read-back 's/^\tnmb_got=\$(nmb_flash "\$1" show "\$1") || return 1$/\tnmb_got=$(uci -q show "$1")\n\treturn 0/'
	awk '
		/^# step 1, the firewall/ { part = 1 }
		/^# step 2, the interfaces/ { part = 2 }
		/^# step 3, the supplicant service/ { part = 3; printf "%s%s", two, one }
		part == 1 { one = one $0 "\n"; next }
		part == 2 { two = two $0 "\n"; next }
		{ print }' "$UPLINK" >"$R/test/uplink.interfaces-first"
	if cmp -s -- "$UPLINK" "$R/test/uplink.interfaces-first" || [ "$(sort "$UPLINK" | md5sum)" != "$(sort "$R/test/uplink.interfaces-first" | md5sum)" ]; then
		echo 'variant uplink.interfaces-first is not the script with two parts swapped' >&2
		exit 2
	fi
	uvariant zone-named-before-closed '/^set firewall\.nmb_\$1\.name=.\$1.$/d;s/^set firewall\.nmb_\$1=zone$/&\nset firewall.nmb_$1.name='"'"'$1'"'"'/'
	uvariant rule-source-first '/^set firewall\.nmb_wwan_ssh4\.src=.wwan.$/d;s/^set firewall\.nmb_wwan_ssh4=rule$/&\nset firewall.nmb_wwan_ssh4.src='"'"'wwan'"'"'/'
	uvariant lanfix-rewritten 's/^nmb_b="set network\.lan\.metric=.10.$/nmb_b="delete network.lanfix.ipaddr\nset network.lan.metric='"'10'"'/;s/^delete network\.globals\.ula_prefix"$/delete network.globals.ula_prefix\nset network.lanfix.ipaddr='"'192.168.243.1'"'"/'
	uvariant lan-metric-left-out 's/^nmb_b="set network\.lan\.metric=.10.$/nmb_b="set network.lan.hostname='"'nmb'"'/'
	uvariant lanfix-metric-left-out '/^nmb_line "\$nmb_net" .network\.lanfix=interface. && nmb_b="\$nmb_b$/,/^set network\.lanfix\.metric=.900."$/d'
	uvariant wan-metric-left-out '/^nmb_line "\$nmb_net" .network\.wan=interface. && nmb_b="\$nmb_b$/,/^set network\.wan\.metric=.20."$/d'
	uvariant wan-not-asked 's/^nmb_line "\$nmb_net" .network\.wan=interface. && nmb_b="\$nmb_b$/nmb_b="$nmb_b/'
	uvariant mob-below-wwan 's/^set network\.mob\.metric=.40.$/set network.mob.metric='"'25'"'/'
	uvariant wwan6-device-removed '/^set network\.wwan6\.device=.wlan0.$/d'
	uvariant mob-device-removed '/^set network\.mob\.device=.mob0.$/d'
	uvariant forwarding-kept 's/^\$(nmb_stock_gone)$/$(nmb_stock_gone | grep -v forwarding)/;s/^\*=forwarding"\$nmb_nl"\* | //'
	uvariant masq-kept '/^delete firewall\.@zone\[\$nmb_zw\]\.masq$/d;s/\*"\${nmb_nl}firewall\.@zone\[\$nmb_zw\]\.masq="\* | //'
	uvariant old-members-kept 's/^\(del_list firewall\.@zone\[\$nmb_zw\]\.network=\).\(mob\|wwan\)./\1'"'none'"'/;/^\tif nmb_has "\$nmb_fw" "firewall\.@zone\[\$nmb_zw\]\.network" ".mob."/,/^\tfi$/d'
	uvariant mob-input-accept 's/^\$(nmb_uplink_zone mob mob0)$/$(nmb_uplink_zone mob mob0 | sed "s\/input=.REJECT.\/input='"'ACCEPT'"'\/")/'
	uvariant default-input-reject 's/^nmb_b="set firewall\.@zone\[\$nmb_zl\]\.input=.ACCEPT.$/nmb_b="set firewall.@defaults[0].input='"'REJECT'"'/;/^\(del\|add\)_list firewall\.@zone\[\$nmb_zl\]\.device=/d'
	uvariant mob-zone-without-device 's/^\$(nmb_uplink_zone mob mob0)$/$(nmb_uplink_zone mob mob0 | grep -v "\\.device=")/'
	uvariant ssh-from-mob 's/^\(set firewall\.nmb_wwan_ssh[46]\.src=\).wwan./\1'"'mob'"'/'
	uvariant ssh-from-wan 's/^\(set firewall\.nmb_wwan_ssh[46]\.src=\).wwan./\1'"'wan'"'/'
	uvariant ssh-from-any 's/^\(set firewall\.nmb_wwan_ssh[46]\.src=\).wwan./\1'"'*'"'/'
	uvariant ssh-source-list-removed '/^add_list firewall\.nmb_wwan_ssh[46]\.src_ip=/d'
	uvariant helper-removed 's/^\$(nmb_helpers mob)$/$(nmb_helpers mob | grep -v nmb_mob_icmpv6)/'
	uvariant bad-option 's/^set firewall\.nmb_\$1\.name=.\$1.$/&\nset firewall.nmb_$1.bogus='"'1'"'/'
	uvariant dropbear-interface "$before_marker"'uci -q set dropbear.@dropbear[0].Interface=lan\nuci -q commit dropbear'
	uvariant resolver-written "$before_marker"'echo "nameserver 192.0.2.53" >/tmp/resolv.conf'
	uvariant ntp-server-on "$before_marker"'uci -q set system.ntp.enable_server=1'
	uvariant wpad-left-on '/^nmb_wpad_follow || nmb_end .the supplicant service (wpad) could not be switched off.$/d'
	uvariant wpad-rule-not-asked 's/^\t\t! nmb_ws_want || return 0$/\t\tnmb_ws_want || :/'
	uvariant wpad-open-without-rules 's/^\tif \[ -r \/usr\/libexec\/nmb-wifi-state \]; then$/\t[ -r \/usr\/libexec\/nmb-wifi-state ] || return 0\n\tif true; then/'
}

# uplink_plants: each planted script with the cases, rules and matrix lines it must fail
uplink_plants() {
	local tcp='in %s tcp/22: %s x%s; in %s tcp/8080: %s x%s' d out
	planted_uplink guard-removed runs-once runs-once-marker || return 1
	planted_uplink identity-gate-removed gate untouched-until-identity-is-done || return 1
	planted_uplink lan-device-not-asked no-lan-device no-lan-device-nothing-changed || return 1
	planted_uplink no-log-line 'gate no-lan-device' 'no-lan-device-nothing-changed untouched-until-identity-is-done' || return 1
	# the walks, each at the step its planted script goes wrong at (a batch by a text of its lines,
	# a cut by its number, the line walk by a range of lines)
	planted_uplink marker-not-read-back 'walk-uplink-fail:/system.nmb.uplink walk-uplink-silent:/system.nmb.uplink' 'walk-uplink-fail walk-uplink-silent' || return 1
	planted_uplink no-read-back 'walk-uplink-half:/firewall.nmb_wwan=zone walk-firewall-cut:60 walk-network-cut' \
		'walk-firewall-batch-cut walk-network-batch-cut walk-uplink-half' || return 1
	planted_uplink interfaces-first walk-uplink-kill:/firewall.nmb_wwan=zone walk-uplink-kill || return 1
	planted_uplink zone-named-before-closed walk-firewall-lines:16-36 walk-firewall-batch-lines || return 1
	planted_uplink rule-source-first walk-firewall-lines:148-161 walk-firewall-batch-lines || return 1
	planted_uplink lanfix-rewritten walk-network-lines walk-network-batch-lines || return 1
	planted_uplink lan-metric-left-out 'first-boot-exact lan metric-order' 'first-boot-exact lan-metric-and-lan6 metric-order' || return 1
	planted_uplink lanfix-metric-left-out 'lanfix metric-order' 'lanfix-kept-metric-900 metric-order' || return 1
	planted_uplink wan-metric-left-out 'wan metric-order' 'metric-order wan-stock-metric-20' || return 1
	planted_uplink wan-not-asked 'wan no-wan' board-without-wan || return 1
	planted_uplink mob-below-wwan 'mob metric-order' 'metric-order mob-on-mob0-metric-40' || return 1
	planted_uplink wwan6-device-removed wwan wwan-metric-30-wwan6-on-wlan0 || return 1
	planted_uplink mob-device-removed mob mob-on-mob0-metric-40 || return 1
	planted_uplink old-members-kept a3-3 from-an-a3-3-configuration || return 1
	planted_uplink forwarding-kept 'forward render' nothing-forwarded 'chain forward_lan accepts' \
		'forward br-lan to eth0.2 ping v4: answered x1; forward br-lan to eth0.2 ping v6: answered x1' || return 1
	planted_uplink masq-kept 'forward render' nothing-forwarded 'chain srcnat_wan masquerades' none || return 1
	# shellcheck disable=SC2059 # tcp is the format
	planted_uplink mob-input-accept 'input render' input-policy 'chain input_mob does not end in its reject' \
		"$(printf "$tcp" mob0 open 8 mob0 open 8)" || return 1
	# shellcheck disable=SC2059
	planted_uplink default-input-reject 'input devices render' 'input-policy zones-name-their-devices' \
		'the input chain does not accept by policy; the input chain does not jump to the four zones by their devices' \
		"in br-lan ping v4: none x1; in br-lan ping v6: none x1; $(printf "$tcp" br-lan closed 8 br-lan closed 8)" || return 1
	# shellcheck disable=SC2059
	planted_uplink mob-zone-without-device 'devices render' zones-name-their-devices \
		'the input chain does not jump to the four zones by their devices' "$(printf "$tcp" mob0 open 8 mob0 open 8)" || return 1
	planted_uplink ssh-from-mob 'ssh helpers render' 'helper-rules ssh-rules-wwan-only' 'TCP 22 is named in chain input_mob; chain input_mob names TCP' \
		'in mob0 tcp/22: open x6; in wlan0 tcp/22: closed x6' || return 1
	planted_uplink ssh-from-wan 'ssh render' ssh-rules-wwan-only 'TCP 22 is named in chain input_wan; chain input_wan names TCP' \
		'in eth0.2 tcp/22: open x6; in wlan0 tcp/22: closed x6' || return 1
	planted_uplink ssh-from-any 'ssh render' ssh-rules-wwan-only 'TCP 22 is named in chain input' \
		'in eth0.2 tcp/22: open x6; in mob0 tcp/22: open x6' || return 1
	planted_uplink ssh-source-list-removed 'ssh render' ssh-rules-wwan-only none 'in wlan0 tcp/22: open x2' || return 1
	planted_uplink helper-removed 'helpers render' helper-rules none 'in mob0 ping v6: none x1' || return 1
	planted_uplink bad-option render fw-render-no-warning || return 1
	planted_uplink dropbear-interface dropbear dropbear-untouched || return 1
	planted_uplink resolver-written resolver resolver-untouched || return 1
	planted_uplink ntp-server-on ntp ntp-stock || return 1
	planted_uplink wpad-left-on wpad wpad-off || return 1
	planted_uplink wpad-rule-not-asked 'wpad runs-once' 'runs-once-marker-credentials-kept runs-once-marker-follows-the-rule wpad-follows-kept-credentials' || return 1
	planted_uplink wpad-open-without-rules runs-once runs-once-marker-rule-file-missing || return 1
	# the text test of U-R14 against the image's files with the planted script in the place of 91
	d="$T/image-files.planted"
	cp -a -- "$HERE/image-files" "$d"
	cp -- "$R/test/uplink.resolver-written" "$d/etc/uci-defaults/91-nmb-uplink"
	out=$(resolver_text "$d")
	case "$out" in
	*'91-nmb-uplink:'*'/tmp/resolv.conf'*) echo 'PASS plant-resolver-written-text (resolver-text names the line, as it must)' ;;
	*) echo "FAIL plant-resolver-written-text: resolver-text found: ${out:-nothing}"; return 1 ;;
	esac
}

# uplink: the whole part. (The caller asks for its status, so no command here ends the run by
# itself: each step says "or return". -f: firstboot left a read-only firewall.orig in the copy.)
uplink() {
	mkdir -p -- "$R/test/out" &&
		cp -f -- "$HERE/uplink-cases.sh" "$R/test/uplink.sh" &&
		cp -f -- "$HERE/uplink-fw-cases.sh" "$R/test/uplink-fw.sh" &&
		cp -f -- "$HERE/uplink-walk-cases.sh" "$R/test/uplink-walk.sh" &&
		cp -f -- "$HERE/uplink-wpad-cases.sh" "$R/test/uplink-wpad.sh" &&
		cp -f -- "$HERE/uplink-first-boot.want" "$R/test/uplink.want" &&
		cp -f -- "$UPLINK" "$R/test/uplink.orig" &&
		cp -f -- "$HERE/image-files/etc/uci-defaults/90-nmb-identity" "$R/test/identity.orig" &&
		cp -f -- "$HERE/image-files/etc/config/dropbear" "$R/test/dropbear.orig" &&
		cp -f -- "$ROOTFS/etc/config/firewall" "$R/test/firewall.orig" || return 1
	uplink_variants || return 1
	uplink_real || return 1
	uplink_plants
}
