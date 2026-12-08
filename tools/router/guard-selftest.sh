#!/usr/bin/env bash
# The tethering hook, the boot guard and the boot text (brief RT-1043u 6.4; U-R26 to U-R30):
#   in a rootfs copy   mob-cases.sh (etc/hotplug.d/net/50-nmb-mob) and guard-cases.sh
#                      (usr/libexec/nmb-ssh-guard) under the 22.03.7 rootfs's busybox, uci and
#                      fw4, chroot in a user namespace, MIPS binaries through the host's
#                      qemu-mips binfmt entry; then /etc/init.d/nmb-guard enable there: its rc.d link
#   on the PC          what the image's fw4 printed after the guard ran (guard-cases.sh, render
#                      cases: zone lan REJECT, the LAN device in a REJECT zone that comes first,
#                      zone lan disabled with defaults input REJECT, a lowercase accept), with the
#                      guard's include put in its place, loaded with the PC's nft in a private
#                      network namespace (fw-netns.sh): TCP 22 open on br-lan from every source,
#                      closed on eth0.2, wlan0 and mob0; the boot text test over every file of
#                      image-files that runs at boot or from hotplug (U-R29) and the START number
#                      (U-R30)
# Then planted copies, each of which must fail exactly the cases named for it (the hook of
# RT-1043a3-3 put back, each check of the hook and of the guard removed, repairs that touch what
# is not theirs, a guard that never writes the include: its rulesets must close ssh on the cable),
# and planted boot texts, each of which the boot text test must see.
# Run by hotplug-selftest.sh and on its own.
# Usage: tools/router/guard-selftest.sh --rootfs DIR
# Exit: 0 all cases passed, 1 a case failed, 2 usage or environment.
# shellcheck disable=SC2016,SC2015,SC2012 # sed texts are lines of the scripts; "a && b || c"; rc.d names are fixed
set -euo pipefail

[ "$#" -eq 2 ] && [ "$1" = --rootfs ] || { echo 'usage: guard-selftest.sh --rootfs DIR' >&2; exit 2; }
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly ROOTFS HERE
readonly FILES="$HERE/image-files"
readonly HOOK="$FILES/etc/hotplug.d/net/50-nmb-mob"
readonly GUARD="$FILES/usr/libexec/nmb-ssh-guard"
readonly RENDERS=(base lan-reject wan-first lan-disabled lan-lowercase lanfix-on-wan owner-drop-first lan-on-renamed-wan)
[ -x "$ROOTFS/bin/busybox" ] && [ -x "$ROOTFS/sbin/uci" ] || { echo "$ROOTFS is not the 22.03.7 rootfs" >&2; exit 2; }
unshare --map-auto --map-root-user true 2>/dev/null || { echo 'unshare --map-auto (subuid range) is needed' >&2; exit 2; }

T=$(mktemp -d)
# a stopped run (step timeout, TERM) ends the chroot's programs before their rootfs copy goes: removed
# under a running qemu-mips, busybox fails with "Error relocating ... symbol not found"
stop_tree() {
	local c
	for c in $(pgrep -P "$1"); do
		stop_tree "$c"
		kill -KILL "$c" 2>/dev/null || true
	done
}
trap 'stop_tree $$; unshare --map-auto --map-root-user rm -rf -- "$T"' EXIT
trap 'exit 143' TERM INT
R="$T/r"

in_root() { unshare --map-auto --map-root-user chroot "$R" "$@"; }

# plant NAME SRC SEDEXPR: /test/NAME, a copy of SRC the sed must change
plant() {
	sed "$3" "$2" >"$R/test/$1"
	if cmp -s -- "$2" "$R/test/$1"; then
		echo "plant $1 changed nothing" >&2
		exit 2
	fi
}

# stubs: recording logger, ip, uci, ubus, ifup, ifdown in /test/stub; the network init script;
# the uci wrapper of the guard cases in /test/gstub
stubs() {
	mkdir -p -- "$R/test/stub" "$R/test/gstub"
	cat >"$R/test/stub/logger" <<'EOF'
#!/bin/sh
echo "logger $*" >>/test/mob.rec
[ "$1" = -t ] && shift 2
echo "$*" >>/test/guard.log
EOF
	cat >"$R/test/stub/ip" <<'EOF'
#!/bin/sh
echo "ip $*" >>/test/mob.rec
[ "$(cat /test/ip.mode)" = ok ] || exit 2
[ "$1 $2 $3 $5" = 'link set dev name' ] && [ -d "/sys/class/net/$4" ] && [ ! -e "/sys/class/net/$6" ] || exit 2
mv "/sys/class/net/$4" "/sys/class/net/$6"
EOF
	cat >"$R/test/gstub/uci" <<'EOF'
#!/bin/sh
# the image's uci; while /test/uci.nocommit exists every commit is dropped (a flash that takes
# no write), and the change stays pending in /tmp/.uci; while /test/uci.nonetcommit exists a
# batch that commits network fails whole
if [ -e /test/uci.nonetcommit ]; then
	case " $* " in
	*" batch "*)
		b=$(cat)
		case "$b" in *"commit network"*) exit 1 ;; esac
		printf '%s\n' "$b" | /sbin/uci "$@"
		exit $?
		;;
	esac
fi
if [ -e /test/uci.nocommit ]; then
	case " $* " in
	*" batch "*) grep -v '^commit' | /sbin/uci "$@"; exit $? ;;
	*" commit "*) exit 0 ;;
	esac
fi
exec /sbin/uci "$@"
EOF
	local c
	for c in uci ubus ifup ifdown; do
		printf '#!/bin/sh\necho "%s $*" >>/test/mob.rec\n' "$c" >"$R/test/stub/$c.rec"
	done
	printf '#!/bin/sh\necho "init network $*" >>/test/mob.rec\n' >"$R/test/network.rec"
	chmod 0755 -- "$R"/test/stub/* "$R/test/gstub/uci" "$R/test/network.rec"
}

# cases KIND SCRIPT [CASE...]: mob or guard cases with SCRIPT (a name under /test)
cases() {
	local kind=$1 script=$2 rc=0
	shift 2
	if [ "$kind" = mob ]; then
		# the recording uci, ubus, ifup, ifdown and network script only for the hook's cases
		in_root /bin/sh -c 'for c in uci ubus ifup ifdown; do cp /test/stub/$c.rec /test/stub/$c; done
			cp /etc/init.d/network /test/network.real && cp /test/network.rec /etc/init.d/network
			sh /test/mob.sh "$@"; rc=$?
			cp /test/network.real /etc/init.d/network
			rm -f /test/stub/uci /test/stub/ubus /test/stub/ifup /test/stub/ifdown
			exit $rc' sh "/test/$script" "$@" || rc=$?
	else
		in_root /bin/sh /test/guard.sh "/test/$script" "$@" || rc=$?
	fi
	return "$rc"
}

# planted KIND NAME RUN WANT: the cases RUN with the plant NAME: exactly WANT must fail, and the
# cases must have run to their end
planted() {
	local out got
	# shellcheck disable=SC2086 # RUN is a list of case names
	out=$(cases "$1" "$2" $3) || true
	got=$(printf '%s\n' "$out" | sed -n 's/^FAIL \([^:]*\):.*/\1/p' | LC_ALL=C sort | paste -sd' ' -)
	if [ "$got" = "$4" ] && printf '%s\n' "$out" | grep -qx 'DONE all'; then
		echo "PASS plant-$2 (fails, as it must: $4)"
	else
		printf '%s\nFAIL plant-%s: failed: %s; wanted: %s\n' "$out" "$2" "${got:-none}" "$4"
		return 1
	fi
}

# inline NAME: the render of NAME with every include line replaced by the file it names, as the
# render case saved it at the time of the print (the PC's nft does not read the router's /etc); a
# file that is missing ends the self-test; prints the file name
inline() {
	awk -v root="$R/test/out/guard-$1.inc" '
		match($0, /^\t\tinclude "\/[^"]+"$/) {
			path = substr($0, 12, length($0) - 12)
			if ((getline x < (root path)) <= 0) { print "missing include " path > "/dev/stderr"; exit 3 }
			print "\t\t" x
			while ((getline x < (root path)) > 0) print "\t\t" x
			close(root path)
			next
		}
		{ print }' "$R/test/out/guard-$1.nft" >"$T/guard-$1.nft" || { echo "inline: $1: an included file is missing" >&2; exit 2; }
	printf '%s\n' "$T/guard-$1.nft"
}

# ssh_matrix NAME: what is wrong with the matrix of the render NAME: TCP 22 open on br-lan from
# every kind of source, closed on every uplink device; prints nothing when it holds
ssh_matrix() {
	local rc=0 m f
	f=$(inline "$1")
	m=$("$HERE/fw-netns.sh" "$f") || rc=$?
	[ "$rc" -eq 0 ] || { echo "fw-netns.sh ended with $rc"; return 0; }
	printf '%s\n' "$m" | awk '
		NR == 1 && $0 != "ruleset: loaded" { print "the ruleset was not loaded: " $0 }
		/^in br-lan tcp\/22 / { n++; if ($NF != "open") print $0 }
		/^in (eth0\.2|wlan0|mob0) tcp\/22 / { u++; if ($NF != "closed") print $0 }
		END { if (n != 8) print n + 0 " lines for br-lan tcp/22, not 8"; if (u != 24) print u + 0 " lines for the uplinks tcp/22, not 24" }'
}

renders() {
	local n out bad=0
	for n in "${RENDERS[@]}"; do
		out=$(ssh_matrix "$n")
		if [ -z "$out" ]; then
			echo "PASS ssh-on-the-cable-only-$n"
		else
			printf 'FAIL ssh-on-the-cable-only-%s: %s\n' "$n" "$(printf '%s' "$out" | paste -sd';' -)"
			bad=1
		fi
	done
	return "$bad"
}

# plant_renders: the guard that never writes its include; zone lan REJECT and the LAN device in a
# REJECT zone that comes first must then close ssh on the cable (the test sees the include)
plant_renders() {
	local n out
	in_root /bin/sh /test/guard.sh /test/guard.nossh render-lan-reject render-wan-first >/dev/null || true
	for n in lan-reject wan-first; do
		out=$(ssh_matrix "$n")
		if printf '%s\n' "$out" | grep -q '^in br-lan tcp/22 from .*: closed$'; then
			echo "PASS plant-guard.nossh-render-$n (ssh on the cable closed without the include)"
		else
			echo "FAIL plant-guard.nossh-render-$n: the matrix did not see the missing include: ${out:-all held}"
			return 1
		fi
	done
	# the rule on lanfix's device: WAN port 22 opens; the include not moved first: the owner's drop wins
	in_root /bin/sh /test/guard.sh /test/guard.fixdev render-lanfix-on-wan >/dev/null || true
	out=$(ssh_matrix lanfix-on-wan)
	if printf '%s\n' "$out" | grep -q '^in eth0\.2 tcp/22 from .*: open$'; then
		echo 'PASS plant-guard.fixdev-render-lanfix-on-wan (WAN port 22 open with the old rule)'
	else
		echo "FAIL plant-guard.fixdev-render-lanfix-on-wan: the matrix did not see the WAN port open: ${out:-all held}"
		return 1
	fi
	in_root /bin/sh /test/guard.sh /test/guard.oldlandev render-lan-on-renamed-wan >/dev/null || true
	out=$(ssh_matrix lan-on-renamed-wan)
	if printf '%s\n' "$out" | grep -q '^in eth0\.2 tcp/22 from .*: open$'; then
		echo 'PASS plant-guard.oldlandev-render-lan-on-renamed-wan (WAN port 22 open with the check by interface names)'
	else
		echo "FAIL plant-guard.oldlandev-render-lan-on-renamed-wan: the matrix did not see the WAN port open: ${out:-all held}"
		return 1
	fi
	in_root /bin/sh /test/guard.sh /test/guard.noreorder render-owner-drop-first >/dev/null || true
	out=$(ssh_matrix owner-drop-first)
	if printf '%s\n' "$out" | grep -q '^in br-lan tcp/22 from .*: closed$'; then
		echo 'PASS plant-guard.noreorder-render-owner-drop-first (the owner drop wins when the include is not first)'
	else
		echo "FAIL plant-guard.noreorder-render-owner-drop-first: the matrix did not see it: ${out:-all held}"
		return 1
	fi
}

# boot_text DIR: lines of the files under DIR that run at boot or from hotplug and reboot, restart
# or reload the network or the radio, call out to the network, or wait (U-R29); one line per
# finding. A command is a word at the start, after ; & | ( { ` $( then do else, or after exec,
# busybox, command, env, xargs; with or without a path and quotes. Exact exemptions, by path:
#   usr/sbin/nmb-wifi              the owner's command, never run at boot or from hotplug: only the
#                                  reboot and network-restart rules (its set waits a bounded time,
#                                  switches the radio and asks netifd for the address)
#   usr/sbin/nmb-guest-probe       the owner's command too (GAPS-6): only the reboot and
#                                  network-restart rules (it pings the guest and WAN gateways)
#   usr/libexec/nmb-data-worker, etc/hotplug.d/block/50-nmb-data
#                                  the data stick's worker and its hook: not the sleep rule (the
#                                  bounded fsck and mount waits, the hook's grace second, RT-1043a3)
#   usr/libexec/nmb-geo
#                                  procd instances (their init scripts only start them; procd runs
#                                  them beside the boot, never in its path): only the hard rules
#                                  (RTHTTPS fetch broker, RTGAPS GeoIP loop)
#   usr/sbin/nmb-wg                the owner's WireGuard command (RTHTTPS), never run at boot or
#                                  from hotplug: no rule; its apply reloads network and fw4 on the
#                                  owner's explicit change (the boot-time link is init.d/nmb-wg)
#   usr/libexec/nmb-rcfg(-areas,-fw) the web page's one root helper (RTUI3, RTUI2), a procd
#                                  service: no rule; it reloads wifi, network, fw4, dnsmasq, and
#                                  reboots, runs sysupgrade or firstboot only on the owner's
#                                  change from the page (password checked)
boot_text() {
	local d=$1 f rel s
	local pre='(^|[;&|({`]|\$\(|then|do|else|exec|busybox|command|env|xargs|nohup|setsid|nice|eval|-c|timeout([[:space:]]+(-[A-Za-z-]+|[A-Z]+|[0-9.]+[smhd]?))+)[[:space:]]*["'"'"']?((/usr)?/s?bin/)?'
	local end='(["'"'"'[:space:];&|)`]|$)'
	local hard="${pre}(reboot|poweroff|halt|reload_config)${end}|[\"']?/etc/init\\.d/(network|netifd)[\"']?${end}|ubus[[:space:]]+call[[:space:]]+network[[:space:]]+(restart|reload)|${pre}service[[:space:]]+(network|netifd)${end}|${pre}kill([[:space:]]+-[A-Za-z0-9]+)*[[:space:]]+-?1([^0-9]|$)|/proc/sysrq-trigger|${pre}(killall|pkill|firstboot|jffs2reset|eval)${end}|${pre}mtd([[:space:]]+-[A-Za-z]+)*[[:space:]]+(erase|write|jffs2write|unlock)${end}"
	local boot="${pre}(wget|uclient-fetch|curl|nc|ping|ping6|nslookup|ifup|ifdown|wifi|ubus)${end}"
	local wait="${pre}(sleep|usleep|wait)${end}|${pre}read([[:space:]]+-[A-Za-z]+)*[[:space:]]+-[A-Za-z]*t|while[[:space:]]+(:|true)[[:space:]]*(;|$)|until[[:space:]]+(:|false)[[:space:]]*(;|$)|for[[:space:]]+[A-Za-z_][A-Za-z0-9_]*[[:space:]]+in[[:space:]]+(\\$\\(|\`)[[:space:]]*seq[[:space:]]"
	# a command held in a variable: after a separator, or at a line start with an argument (a line
	# that only names a variable is a line of a text, as in the uci batches)
	local v='(\$[A-Za-z_][A-Za-z0-9_]*|\$\{[A-Za-z_][A-Za-z0-9_]*\}|"\$[A-Za-z_][A-Za-z0-9_]*"|"\$\{[A-Za-z_][A-Za-z0-9_]*\}")'
	local varcmd="(;|&&|\|\||\||then|do|else|\$\(|\`)[[:space:]]*${v}([[:space:]]|;|$)|^[[:space:]]*${v}[[:space:]]+[^[:space:]]"
	for f in "$d"/etc/init.d/* "$d"/etc/uci-defaults/* "$d"/etc/hotplug.d/*/* "$d"/usr/libexec/* "$d"/usr/sbin/*; do
		[ -f "$f" ] || continue
		rel=${f#"$d"/}
		case "$rel" in usr/sbin/nmb-wg | usr/libexec/nmb-rcfg | usr/libexec/nmb-rcfg-areas | usr/libexec/nmb-rcfg-fw) continue ;; esac
		grep -nHE -- "$hard" "$f" | grep -vE '^[^:]*:[0-9]+:[[:space:]]*#' || true
		# nmb-geo: a procd service beside or after the boot (RTGAPS); nmb-speedtest:
		# and nmb: commands root runs by hand, never at boot (RTFIX2, RTDONE)
		case "$rel" in usr/sbin/nmb-wifi | usr/sbin/nmb-guest-probe | usr/sbin/nmb-speedtest | usr/sbin/nmb | usr/libexec/nmb-geo) continue ;; esac
		grep -nHE -- "$boot" "$f" | grep -vE '^[^:]*:[0-9]+:[[:space:]]*#' || true
		grep -nHE -- "$varcmd" "$f" | grep -vE '^[^:]*:[0-9]+:[[:space:]]*#' || true
		case "$rel" in usr/libexec/nmb-data-worker | etc/hotplug.d/block/50-nmb-data) continue ;; esac
		grep -nHE -- "$wait" "$f" | grep -vE '^[^:]*:[0-9]+:[[:space:]]*#' || true
	done
	# U-R30: after boot (START=10, which runs /etc/uci-defaults, where lanfix is made) and before
	# firewall and dropbear (19) and network (20): 11 to 18
	s=$(sed -n 's/^START=\([0-9]*\)$/\1/p' "$d/etc/init.d/nmb-guard" 2>/dev/null || true)
	[ -n "$s" ] && [ "$s" -ge 11 ] && [ "$s" -le 18 ] || echo "$d/etc/init.d/nmb-guard: START=${s:-none}, not 11 to 18"
}

# text_plant NAME FILE LINE: a copy of image-files with LINE added to FILE; boot_text must see it
text_plant() {
	local p="$T/text-$1"
	rm -rf -- "$p"
	cp -a -- "$FILES" "$p"
	printf '%s\n' "$3" >>"$p/$2"
	if [ -n "$(boot_text "$p")" ]; then
		echo "PASS plant-text-$1"
	else
		echo "FAIL plant-text-$1: not seen"
		return 1
	fi
}

pc_cases() {
	local out bad=0 p="$T/text-start" s
	out=$(boot_text "$FILES")
	[ -z "$out" ] && echo 'PASS boot-text' || { printf 'FAIL boot-text:\n%s\n' "$out"; return 1; }
	# the gate's shellcheck step lists *.sh only: the image's scripts (busybox sh) are checked here,
	# this package's at style level, all of them at warning level with their sourced files (from the
	# repository root, where their source= paths point); 90-nmb-identity without SC2154: its nmb_d is
	# set by name through json_get_var of the image's jshn.sh, which is not in this tree
	command -v shellcheck >/dev/null || { echo 'FAIL image-shellcheck: shellcheck is needed'; return 1; }
	if (cd -- "$HERE/../.." && local f=tools/router/image-files &&
		shellcheck -s sh --severity=style -- "$f/etc/init.d/nmb-guard" "$f/usr/libexec/nmb-ssh-guard" "$f/etc/hotplug.d/net/50-nmb-mob" &&
		shellcheck -x -s sh --severity=warning -e SC2154 -- "$f/etc/uci-defaults/90-nmb-identity" &&
		find "$f/etc/init.d" "$f/etc/uci-defaults" "$f/etc/hotplug.d" "$f/usr/libexec" "$f/usr/sbin" -type f ! -name 90-nmb-identity -print0 |
		xargs -0 shellcheck -x -s sh --severity=warning --); then
		echo 'PASS image-shellcheck'
	else
		echo 'FAIL image-shellcheck'
		bad=1
	fi
	text_plant reboot-in-init-script etc/init.d/nmb-guard '	reboot' || bad=1
	text_plant sleep-30-in-init-script etc/init.d/nmb-guard '	sleep 30' || bad=1
	text_plant wait-loop-in-guard usr/libexec/nmb-ssh-guard 'while ! ip link show br-lan >/dev/null; do sleep 1; done' || bad=1
	text_plant wait-loop-semicolon usr/libexec/nmb-ssh-guard 'until [ -e /tmp/x ]; do :; done; sleep 2' || bad=1
	text_plant backtick-reboot etc/uci-defaults/91-nmb-uplink 'x=`reboot`' || bad=1
	text_plant exec-reboot etc/hotplug.d/net/50-nmb-mob 'exec reboot' || bad=1
	text_plant busybox-reboot usr/libexec/nmb-ssh-guard 'busybox reboot -f' || bad=1
	text_plant sbin-reboot etc/hotplug.d/net/50-nmb-mob '/sbin/reboot' || bad=1
	text_plant ubus-network-restart etc/hotplug.d/ieee80211/20-nmb-wifi-sta 'ubus call network restart' || bad=1
	text_plant quoted-network-script etc/uci-defaults/90-nmb-identity '"/etc/init.d/network" reload' || bad=1
	text_plant wifi-reload usr/libexec/nmb-ssh-guard 'wifi reload' || bad=1
	text_plant usleep-in-hook etc/hotplug.d/net/50-nmb-mob 'usleep 100000' || bad=1
	text_plant ifup-in-hook etc/hotplug.d/net/50-nmb-mob 'ifup mob' || bad=1
	text_plant sleep-in-wifi-state usr/libexec/nmb-wifi-state 'sleep 2' || bad=1
	text_plant reboot-in-nmb-wifi usr/sbin/nmb-wifi 'reboot' || bad=1
	text_plant network-restart-in-worker usr/libexec/nmb-data-worker '/etc/init.d/network restart' || bad=1
	# round 3: the forms the recheck of 18fdff2 found missed
	text_plant service-network-restart etc/init.d/nmb-guard '	service network restart' || bad=1
	text_plant netifd-restart usr/libexec/nmb-ssh-guard '/etc/init.d/netifd restart' || bad=1
	text_plant sh-c-reboot etc/hotplug.d/net/50-nmb-mob 'sh -c reboot' || bad=1
	text_plant nohup-reboot etc/hotplug.d/net/50-nmb-mob 'nohup reboot' || bad=1
	text_plant kill-init usr/libexec/nmb-ssh-guard 'kill -TERM 1' || bad=1
	text_plant sysrq-reboot etc/uci-defaults/91-nmb-uplink 'echo b >/proc/sysrq-trigger' || bad=1
	text_plant timeout-sleep etc/init.d/nmb-guard '	timeout 5 sleep 9' || bad=1
	text_plant read-timeout etc/hotplug.d/net/50-nmb-mob 'read -t 30 x' || bad=1
	# round 4
	text_plant timeout-options etc/init.d/nmb-guard '	timeout -s KILL 5 sleep 9' || bad=1
	text_plant eval-reboot usr/libexec/nmb-ssh-guard 'eval reboot' || bad=1
	text_plant eval-anything etc/hotplug.d/net/50-nmb-mob 'eval "$x"' || bad=1
	text_plant var-command usr/libexec/nmb-ssh-guard 'r=reboot; $r' || bad=1
	text_plant var-command-line-start etc/uci-defaults/91-nmb-uplink '"$cmd" now' || bad=1
	text_plant killall-procd etc/hotplug.d/net/50-nmb-mob 'killall procd' || bad=1
	text_plant busy-loop usr/libexec/nmb-ssh-guard 'while :; do :; done' || bad=1
	text_plant bare-wait etc/init.d/nmb-guard '	wait' || bad=1
	text_plant firstboot usr/libexec/nmb-ssh-guard 'firstboot -y' || bad=1
	text_plant jffs2reset etc/hotplug.d/ieee80211/20-nmb-wifi-sta 'jffs2reset -y' || bad=1
	# round 5
	text_plant until-false usr/libexec/nmb-ssh-guard 'until false; do :; done' || bad=1
	text_plant until-colon etc/hotplug.d/net/50-nmb-mob 'until :; do x=1; done' || bad=1
	text_plant for-seq etc/init.d/nmb-guard '	for i in $(seq 1 100000); do :; done' || bad=1
	text_plant mtd-erase usr/libexec/nmb-ssh-guard 'mtd erase rootfs_data' || bad=1
	text_plant mtd-write etc/uci-defaults/91-nmb-uplink 'mtd -r write /tmp/x firmware' || bad=1
	for s in 10 19 50; do
		rm -rf -- "$p"
		cp -a -- "$FILES" "$p"
		sed -i "s/^START=11$/START=$s/" "$p/etc/init.d/nmb-guard"
		[ -n "$(boot_text "$p")" ] && echo "PASS plant-text-guard-start-$s" || { echo "FAIL plant-text-guard-start-$s: not seen"; bad=1; }
	done
	return "$bad"
}

# rcd: the image's rc.common makes the guard's link S11 and it sorts before firewall, dropbear, network
rcd() {
	local l
	in_root /etc/init.d/nmb-guard enable || { echo 'FAIL guard-rc-link: enable failed'; return 1; }
	l=$(cd "$R/etc/rc.d" && ls S??nmb-guard 2>/dev/null || true)
	if [ "$l" = S11nmb-guard ] && [ "$(cd "$R/etc/rc.d" && ls S* | LC_ALL=C sort | sed -n '/^S..nmb-guard$/q;/^S..\(firewall\|dropbear\|network\)$/p')" = '' ]; then
		echo 'PASS guard-rc-link (S11nmb-guard, after S10boot, before S19firewall, S19dropbear, S20network)'
	else
		echo "FAIL guard-rc-link: ${l:-none}"
		return 1
	fi
}

cp -a -- "$ROOTFS" "$R"
chmod -R u+w -- "$R"
cp -a -- "$FILES/." "$R/"
mkdir -p -- "$R/test/out" "$R/tmp/run" "$R/dev" "$R/proc" "$R/sys"
stubs
cp -- "$HERE/mob-cases.sh" "$R/test/mob.sh"
cp -- "$HERE/guard-cases.sh" "$R/test/guard.sh"
cp -- "$HERE/guard-render-cases.sh" "$R/test/guard-render.sh"
cp -- "$HERE/guard-ssh-cases.sh" "$R/test/guard-ssh.sh"
cp -- "$HERE/guard-board.json" "$R/test/board.json"
cp -- "$HOOK" "$R/test/mob.orig"
cp -- "$GUARD" "$R/test/guard.orig"
cp -- "$FILES/etc/config/dropbear" "$R/test/dropbear.orig"
cp -- "$HERE/image-public/etc/config/dropbear" "$R/test/dropbear.public"
cp -- "$HERE/mob-a33.plant" "$R/test/mob.a33"
plant mob.nodriver "$HOOK" '/^case "\${drv##\*\/}" in$/,/^esac$/d'
plant mob.noname "$HOOK" "s/^'' | mob0 | \*\[!A-Za-z0-9_.-\]\*) exit 0 ;;$/'' | mob0) exit 0 ;;/"
plant mob.nolen "$HOOK" '/^\[ "\${#INTERFACE}" -le 15 \] || exit 0$/d'
plant guard.nolanfix "$GUARD" 's/^\t\t\tcheck_lanfix "\$net" "\$dev"$/\t\t\t:/'
plant guard.nossh "$GUARD" 's/^\t\t\tcheck_ssh "\$dev"$/\t\t\t:/'
plant guard.nodropbear "$GUARD" 's/^\t\tcheck_dropbear$/\t\t:/'
plant guard.nokey "$GUARD" 's/^\t\tcheck_key$/\t\t:/'
# the public image's mode ignored (key and dropbear repairs undo its password login), or read
# from the overlay
plant guard.nomode "$GUARD" 's/ != public ]; then$/ != never ]; then/'
plant guard.overlaymode "$GUARD" 's|^readonly G_MODE="\$G_ROM/etc|readonly G_MODE="/etc|'
plant guard.nowireless "$GUARD" 's/^\tcheck_wireless$/\t:/'
plant guard.keyoverwrite "$GUARD" 's/^\t\tprintf .%s\\n. "\$line" >>"\$G_KEYS" || ok=0$/\t\tprintf "%s\\n" "$line" >"$G_KEYS" || ok=0/'
plant guard.stops "$GUARD" 's/^exit 0$/exit 1/'
plant guard.noswitch "$GUARD" '/^\t\t! is_off "\$(val "\$1" network.lanfix.auto)" &&$/d;/^\t\t! is_on "\$(val "\$1" network.lanfix.disabled)" &&$/d'
plant guard.anyaddr "$GUARD" 's/^\t\taddr_ok "\$(val "\$1" network.lanfix.ipaddr)" "\$(val "\$1" network.lanfix.netmask)" &&$/\t\t[ -n "$(val "$1" network.lanfix.ipaddr)" ] \&\&/'
plant guard.nocommitcheck "$GUARD" 's/^committed() { .*$/committed() { true; }/'
plant guard.dbwhole "$GUARD" 's/^\t\[ ! -f "\$G_DROPBEAR" \] || extra=.*$/\t:/'
plant guard.keydirlink "$GUARD" 's/^\tif \[ -L "\$G_KEYDIR" \] || .*; then$/\tif false; then/'
plant guard.wfollow "$GUARD" 's/^\tif \[ -L "\$G_WIRELESS" \] || \[ ! -f "\$G_WIRELESS" \]; then$/\tif false; then/'
# round 3: the rule names lanfix's device again (as in 18fdff2), the uplink check gone, the guard's
# include left where it is
plant guard.fixdev "$GUARD" 's/^\t\t\tcheck_ssh "\$dev"$/\t\t\tcheck_ssh "$(val "$(uci -q show network)" network.lanfix.device)"/'
plant guard.anylandev "$GUARD" 's/^lan_dev_ok() {$/lan_dev_ok() { return 0; }\nlan_dev_ok_unused() {/'
# round 4: the bridge refused for being listed in a REJECT zone (which undoes B1)
plant guard.zonebridge "$GUARD" 's/^\tbad=\$(refused_devs "\$2")$/\tbad=$(refused_devs "$2" zones)/'
# round 5: the stale include kept; the firewall gate on lanfix put back; wrong board.json paths
plant guard.keepinclude "$GUARD" 's/^\t\t\tdrop_ssh$/\t\t\t:/'
plant guard.fwgate "$GUARD" 's/^lan_dev_ok() {$/&\n\tuci -q show firewall >\/dev\/null || return 1/'
plant guard.boardswitch "$GUARD" 's/roles\[@\.role="wan"\]\.device/roles[@.role="wan"].dev/'
plant guard.boardlan "$GUARD" "s/-e '@\.network\.lan\.device'/-e '@.network.lan.dev'/"
plant guard.boardnet "$GUARD" "s/-e '@\.network\.wan\.device'/-e '@.network.wan.dev'/"
# round 4: the check of 0ce7f80, by interface names only
plant guard.oldlandev "$GUARD" 's/^lan_dev_ok() {$/lan_dev_ok() { case "$1" in wlan0 | mob0) return 1 ;; esac; for i in wan wan6 wwan wwan6 mob mob6; do [ "$(val "$2" "network.$i.device")" != "$1" ] || return 1; done; }\nlan_dev_ok_unused() {/'
plant guard.noreorder "$GUARD" 's/^first_include() {$/first_include() { echo nmb_lanssh; }\nfirst_include_unused() {/;s/^}reorder firewall.nmb_lanssh=0"$/}set firewall.nmb_lanssh.chain='"'"'input'"'"'"/'
# the checker's plants of 2026-11-22: repairs that touch what is not theirs
plant guard.lantouch "$GUARD" "s/^set network.lanfix.device='\$2'\"\$/set network.lanfix.device='\$2'\\ndelete network.lan.metric\"/"
plant guard.wandel "$GUARD" "s/^set firewall.nmb_lanssh.chain='input'\"\$/set firewall.nmb_lanssh.chain='input'\\ndelete firewall.@zone[1]\"/"
plant guard.wanin "$GUARD" "s/^set firewall.nmb_lanssh.chain='input'\"\$/set firewall.nmb_lanssh.chain='input'\\nset firewall.@zone[1].input='ACCEPT'\"/"
plant guard.wtouch "$GUARD" 's/^\towned_mode "\$G_WIRELESS" 0600 && return 0$/\towned_mode "$G_WIRELESS" 0600 \&\& { chmod 0600 "$G_WIRELESS"; return 0; }/'

rc=0
cases mob mob.orig || rc=1
cases guard guard.orig || rc=1
renders || rc=1
rcd || rc=1
pc_cases || rc=1
[ "$rc" = 0 ] || { echo 'guard-selftest: FAILED'; exit 1; }
planted mob mob.a33 'renamed-rndis_host renamed-cdc_ether add-twice-one-rename' 'add-twice-one-rename renamed-cdc_ether renamed-rndis_host' || rc=1
planted mob mob.nodriver 'other-driver-untouched usb-ethernet-untouched no-driver-link-untouched renamed-cdc_ncm' 'no-driver-link-untouched other-driver-untouched usb-ethernet-untouched' || rc=1
planted mob mob.noname 'odd-names-refused renamed-cdc_ncm' 'odd-name-refused odd-name-refused odd-name-refused odd-name-refused odd-name-refused odd-name-refused' || rc=1
planted mob mob.nolen 'name-of-16-bytes-refused renamed-long-kernel-name' 'name-of-16-bytes-refused' || rc=1
planted guard guard.nolanfix 'all-good-writes-nothing lanfix-missing-is-made-again lanfix-with-gateway lanfix-owner-address-kept all-at-once' 'all-at-once lanfix-missing-is-made-again lanfix-owner-address-kept lanfix-with-gateway' || rc=1
planted guard guard.nossh 'all-good-writes-nothing ssh-include-missing ssh-file-other-rule ssh-include-disabled ssh-folder-a-link' 'ssh-file-other-rule ssh-folder-a-link ssh-include-disabled ssh-include-missing' || rc=1
planted guard guard.nodropbear 'all-good-writes-nothing dropbear-with-interface dropbear-password-on dropbear-file-missing' 'dropbear-file-missing dropbear-password-on dropbear-with-interface' || rc=1
planted guard guard.nokey 'all-good-writes-nothing key-file-missing key-file-mode key-extra-owner-line-kept' 'key-file-missing key-file-mode' || rc=1
planted guard guard.nomode 'all-good-writes-nothing public-password-login-kept public-owner-dropbear-not-touched public-wireless-still-repaired' 'public-owner-dropbear-not-touched public-password-login-kept public-wireless-still-repaired' || rc=1
planted guard guard.overlaymode 'all-good-writes-nothing public-password-login-kept public-mode-from-the-overlay-ignored' 'public-mode-from-the-overlay-ignored' || rc=1
planted guard guard.nowireless 'all-good-writes-nothing wireless-0644 wireless-absent-stays-absent' 'wireless-0644' || rc=1
planted guard guard.keyoverwrite 'key-file-missing key-without-the-image-line key-owner-line-without-newline' 'key-owner-line-without-newline key-without-the-image-line' || rc=1
planted guard guard.stops 'all-good-writes-nothing network-unreadable-repairs-nothing' 'all-good-writes-nothing network-unreadable-repairs-nothing' || rc=1
planted guard guard.noswitch 'all-good-writes-nothing lanfix-auto-0 lanfix-disabled' 'lanfix-auto-0 lanfix-disabled' || rc=1
planted guard guard.anyaddr 'all-good-writes-nothing lanfix-bogus-address lanfix-address-out-of-range lanfix-mask-not-contiguous lanfix-owner-prefix-is-good' 'lanfix-address-out-of-range lanfix-bogus-address lanfix-mask-not-contiguous' || rc=1
planted guard guard.nocommitcheck 'all-good-writes-nothing commit-not-written-is-no-repair' 'commit-not-written-is-no-repair' || rc=1
planted guard guard.dbwhole 'dropbear-password-on dropbear-repair-keeps-owner-section dropbear-repair-keeps-named-section' 'dropbear-repair-keeps-named-section dropbear-repair-keeps-owner-section' || rc=1
# without the refusal a folder in place of the key file still ends in "could not repair" (the copy
# of what it held fails), so only the linked folder shows it
planted guard guard.keydirlink 'key-file-missing key-folder-a-link-refused key-file-a-folder-refused' 'key-folder-a-link-refused' || rc=1
planted guard guard.wfollow 'wireless-0644 wireless-a-link-not-followed' 'wireless-a-link-not-followed' || rc=1
planted guard guard.lantouch 'all-good-writes-nothing lanfix-missing-is-made-again lanfix-wrong-proto' 'lanfix-missing-is-made-again lanfix-wrong-proto' || rc=1
planted guard guard.wandel 'all-good-writes-nothing ssh-include-missing ssh-include-moved' 'ssh-include-missing ssh-include-moved' || rc=1
planted guard guard.wanin 'all-good-writes-nothing ssh-include-missing ssh-include-moved' 'ssh-include-missing ssh-include-moved' || rc=1
planted guard guard.wtouch 'all-good-writes-nothing wireless-good-not-touched wireless-0644' 'wireless-0644 wireless-good-not-touched' || rc=1
planted guard guard.fixdev 'all-good-writes-nothing ssh-names-br-lan-only:eth0.2 ssh-names-br-lan-only:wlan0 ssh-names-br-lan-only:mob0' 'ssh-names-br-lan-only ssh-names-br-lan-only ssh-names-br-lan-only' || rc=1
planted guard guard.anylandev 'all-good-writes-nothing ssh-lan-device-is-an-uplink-refused ssh-lan-device-on-a-renamed-wan-refused ssh-lan-device-on-a-deleted-wan-refused ssh-lan-device-a-bare-vlan-refused ssh-lan-bridge-with-an-uplink-port-refused' 'ssh-lan-bridge-with-an-uplink-port-refused ssh-lan-device-a-bare-vlan-refused ssh-lan-device-is-an-uplink-refused ssh-lan-device-on-a-deleted-wan-refused ssh-lan-device-on-a-renamed-wan-refused' || rc=1
planted guard guard.zonebridge 'all-good-writes-nothing ssh-written-though-lan-zone-rejects ssh-include-missing' 'ssh-written-though-lan-zone-rejects' || rc=1
planted guard guard.keepinclude 'all-good-writes-nothing ssh-lan-device-is-an-uplink-refused ssh-stale-rule-removed board-network-wan-refused' 'board-network-wan-refused ssh-lan-device-is-an-uplink-refused ssh-stale-rule-removed' || rc=1
planted guard guard.fwgate 'all-good-writes-nothing lanfix-restored-without-firewall lanfix-restored-with-a-broken-firewall' 'lanfix-restored-with-a-broken-firewall lanfix-restored-without-firewall' || rc=1
planted guard guard.boardswitch 'all-good-writes-nothing board-switch-wan-refused board-network-wan-refused' 'board-switch-wan-refused' || rc=1
planted guard guard.boardnet 'all-good-writes-nothing board-switch-wan-refused board-network-wan-refused' 'board-network-wan-refused' || rc=1
planted guard guard.boardlan 'all-good-writes-nothing board-lan-device-taken' 'board-lan-device-taken' || rc=1
planted guard guard.oldlandev 'all-good-writes-nothing ssh-lan-device-is-an-uplink-refused ssh-lan-device-on-a-renamed-wan-refused ssh-lan-device-on-a-deleted-wan-refused ssh-lan-device-a-bare-vlan-refused ssh-lan-bridge-with-an-uplink-port-refused' 'ssh-lan-bridge-with-an-uplink-port-refused ssh-lan-device-a-bare-vlan-refused ssh-lan-device-on-a-deleted-wan-refused ssh-lan-device-on-a-renamed-wan-refused' || rc=1
planted guard guard.noreorder 'all-good-writes-nothing ssh-include-moved-first' 'ssh-include-moved-first' || rc=1
plant_renders || rc=1
# RTIMG: the WAN admin hook opens only RFC 1918 subnets
bash "$HERE/wan-admin-cases.sh" >/dev/null || { echo 'guard-selftest: wan-admin-cases failed'; rc=1; }
[ "$rc" = 0 ] || { echo 'guard-selftest: FAILED (plants)'; exit 1; }
echo 'guard-selftest: all cases passed'
