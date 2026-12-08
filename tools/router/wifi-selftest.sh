#!/usr/bin/env bash
# The Wi-Fi part of the router tests (brief RT-1043u 6.3, 6.4; U-R16 to U-R25): nmb-wifi and the
# Wi-Fi hook of tools/router/image-files in their own copy of the 22.03.7 rootfs, entered with
# chroot inside a user namespace (MIPS programs through the PC's qemu-mips binfmt entry), under
# the image's ash, uci, flock, wc, tr and jsonfilter. Every other program they start is a
# recorder or a stub (wifi-fakes.sh). The cases are in wifi-cases.sh and wifi-hook.sh.
# Then the planted copies (wifi_plants): each drops or turns one rule of nmb-wifi or of the hook
# and must fail exactly the cases named for it. On the PC: the usage text equals the one in the
# command reference docs/cli/nmb-wifi.md, and every command of it is named there (U-R18).
# Run by hotplug-selftest.sh at its end, or alone.
# Usage: tools/router/wifi-selftest.sh --rootfs DIR   (NMB_WIFI_ONLY='CASE...': only these cases, no
#        plants and no doc check)
# Exit: 0 all cases passed, 1 a case failed, 2 usage or environment.
# shellcheck disable=SC2016,SC2015,SC1003 # the sed texts are lines of the scripts; "a && b || refuse"
set -euo pipefail

[ "$#" -eq 2 ] && [ "$1" = --rootfs ] || { echo 'usage: wifi-selftest.sh --rootfs DIR' >&2; exit 2; }
WROOTFS=$2
WHERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly WROOTFS WHERE
readonly WTOOL="$WHERE/image-files/usr/sbin/nmb-wifi"
readonly WHOOK="$WHERE/image-files/etc/hotplug.d/ieee80211/20-nmb-wifi-sta"
readonly WLIBF="$WHERE/image-files/usr/libexec/nmb-wifi-state"
readonly WDOC="$WHERE/../../docs/cli/nmb-wifi.md"
[ -x "$WROOTFS/bin/busybox" ] && [ -x "$WROOTFS/sbin/hotplug-call" ] && [ -x "$WROOTFS/sbin/uci" ] ||
	{ echo "$WROOTFS is not the 22.03.7 rootfs" >&2; exit 2; }
unshare --map-auto --map-root-user true 2>/dev/null || { echo 'unshare --map-auto (subuid range) is needed' >&2; exit 2; }
# shellcheck source=tools/router/wifi-fakes.sh
. "$WHERE/wifi-fakes.sh"

WT=$(mktemp -d)
trap 'unshare --map-auto --map-root-user rm -rf -- "$WT"' EXIT
readonly W="$WT/r"

# a clean environment: the needle case knows every variable a child may see
# (WLIB: a planted rule file of the Wi-Fi state, which the cases put in its place)
WLIB=''
wrun() { unshare --map-auto --map-root-user env -i ${WLIB:+"WIFI_LIB=$WLIB"} /usr/sbin/chroot "$W" /bin/sh /test/wifi.sh "$@"; }

# wvariant NAME SEDEXPR FILE: a planted copy in /test/NAME; the sed must change it
wvariant() {
	sed "$2" "$3" >"$W/test/$1"
	if cmp -s -- "$3" "$W/test/$1"; then
		echo "variant $1 changed nothing" >&2
		exit 2
	fi
}

# setup: the copy, the image's files, the fakes, the unrecorded applets of the cases
setup() {
	local a
	cp -a -- "$WROOTFS" "$W"
	chmod -R u+w -- "$W"
	cp -a -- "$WHERE/image-files/." "$W/"
	mkdir -p -- "$W/test/bin" "$W/test/in" "$W/test/out" "$W/dev" "$W/proc" "$W/tmp" "$W/var/run" "$W/etc/rc.d"
	: >"$W/dev/null"
	cp -a -- "$WHERE/image-files" "$W/test/image-files"
	# the applets: the links of the rootfs to busybox (this busybox has no --list)
	for a in "$W"/bin/* "$W"/sbin/* "$W"/usr/bin/* "$W"/usr/sbin/*; do
		[ -L "$a" ] && [ "$(basename -- "$(readlink -- "$a")")" = busybox ] || continue
		ln -sf /bin/busybox "$W/test/bin/${a##*/}"
	done
	ln -sf /bin/busybox "$W/test/bin/sh"
	ln -sf /usr/bin/jsonfilter.real "$W/test/bin/jsonfilter"
	wifi_fakes "$W"
	cp -- "$WHERE/wifi-cases.sh" "$W/test/wifi.sh"
	cp -- "$WHERE/wifi-hook.sh" "$W/test/wifi-hook.sh"
	cp -- "$WHERE/wifi-cli-cases.sh" "$W/test/wifi-cli.sh"
	cp -- "$WHERE/wifi-state-cases.sh" "$W/test/wifi-state.sh"
	cp -- "$WTOOL" "$W/test/wifi.orig"
	cp -- "$WHOOK" "$W/test/hook.orig"
	cp -- "$WLIBF" "$W/test/lib.orig"
}

# wplanted NAME TOOL HOOK RUN WANT [LIB]: the cases RUN with a planted tool, hook or rule file:
# exactly the cases WANT (sorted, joined by blanks) must fail
wplanted() {
	local out got
	WLIB=${6:+/test/$6}
	# shellcheck disable=SC2086 # RUN is a list of case names
	out=$(wrun "/test/$2" "/test/$3" $4 2>&1) || true
	WLIB=''
	got=$(printf '%s\n' "$out" | sed -n 's/^FAIL \([^:]*\):.*/\1/p' | LC_ALL=C sort -u | paste -sd' ' -)
	if [ "$got" != "$5" ]; then
		printf '%s\nFAIL plant-%s: not exactly these cases failed: %s (failed: %s)\n' "$out" "$1" "$5" "$got"
		return 1
	fi
	echo "PASS plant-$1 (fails, as it must: $5)"
}

# wifi_variants: the planted copies. What each drops or turns:
#   order-swapped       the radio is switched on before the supplicant service
#   quote-removed       a ' in a value is not written as '\''
#   key-by-uci-set      the passphrase goes to uci as an argument
#   name-echoed         the network name is printed; name-logged: it is in the log line
#   chmod-after-write   the mode is set after the write; link-followed: the link check is gone
#   no-length-check, no-control-check, no-ascii-check, no-hex-check, no-name-length,
#   no-name-control, no-third-line-check: one check of rule 4 each
#   no-country-check    any country passes; no-xtrace-refusal: only set +x
#   reload-config       reload_config after the write
#   status-passes-iw    status prints iw's text whole
#   wait-without-limit  set waits until it is connected
#   no-lock             two runs at once
#   clear-keeps-key     clear leaves the passphrase
#   hook-no-chmod       the hook does not set the mode; hook-no-ifname: no ifname
#   hook-no-wpad-switch the hook leaves the service as it finds it; hook-ssid: a name in the image
#   hook-radio-left-on  the first event leaves a radio switched on; hook-ap-kept: access points stay
#   no-trap             no trap on INT, TERM, HUP; allexport-not-refused; environment-kept (the
#                       caller's exported variables are kept); nul-dropped (NUL bytes dropped
#                       without a word); no-input-limit; odd-device-refused (off and clear refuse
#                       a station that names no plain radio); status-reads-waiting
#   lib-*               the rule file of the Wi-Fi state: a flag of the station or of the radio not
#                       asked, the name or the key not asked, the radio not looked up, waiting
#                       changes read
wifi_variants() {
	local t=$WTOOL h=$WHOOK
	wvariant tool.order-swapped '/^\t"\$WPAD" enable >\/dev\/null 2>&1 || die/i\	wifi up "$radio" >/dev/null 2>\&1 || die x' "$t"
	wvariant tool.quote-removed 's/^\t\t\tq="\$q\${q_rest%%"'"'"'"\*}'"'"'\\\\'"'"''"'"'"$/\t\t\tq="$q${q_rest%%"'"'"'"*}'"'"'"/' "$t"
	wvariant tool.key-by-uci-set '/^set wireless\.\$SECTION\.key=.\$q_key.$/d;s/^\tforget$/\tuci -q set "wireless.$SECTION.key=$key"; uci -q commit wireless\n&/' "$t"
	wvariant tool.name-echoed 's/^\tq_key=\$q$/&\n\techo "$ssid" >\&2/' "$t"
	wvariant tool.name-logged 's/^\tq_key=\$q$/&\n\tlogger -t nmb-wifi "credentials for $ssid"/' "$t"
	wvariant tool.chmod-after-write 's/^\t\[ -n "\$(find "\$WIRELESS" -maxdepth 0 -perm 0600)" \] || chmod 0600.*$/\t:/;s/^\tuci -q commit wireless || put_undo$/&\n\tchmod 0600 "$WIRELESS"/' "$t"
	wvariant tool.link-followed 's/^\t\[ -f "\$WIRELESS" \] && \[ ! -L "\$WIRELESS" \] || refuse/\t[ -f "$WIRELESS" ] || refuse/;s/^\t\[ -n "\$(find "\$WIRELESS" -maxdepth 0 -type f -user 0)" \]/\t[ -n "$(find "$WIRELESS" -maxdepth 0 -user 0)" ]/' "$t"
	wvariant tool.no-length-check 's/^\t\t\[ "\$nb" -ge 8 \] && \[ "\$nb" -le 63 \] || refuse/\t\ttrue || refuse/' "$t"
	wvariant tool.no-ascii-check 's/^\t\tnleft "\$key" .\\040-\\176.$/\t\tnl=0/' "$t"
	wvariant tool.no-hex-check 's/^\t\tnleft "\$key" .0-9A-Fa-f.$/\t\tnl=0/' "$t"
	wvariant tool.no-name-length 's/^\t\[ "\$nb" -ge 1 \] && \[ "\$nb" -le 32 \] || refuse/\ttrue || refuse/' "$t"
	wvariant tool.no-name-control 's/^\t\[ "\$nl" -eq "\$nb" \] || refuse/\ttrue || refuse/' "$t"
	wvariant tool.no-third-line-check '/^\t\t\[ -z "\$extra" \] || refuse .standard input holds more than two lines.$/d' "$t"
	wvariant tool.no-country-check 's/^\t\[ABCDEFGHIJKLMNOPQRSTUVWXYZ\]\[ABCDEFGHIJKLMNOPQRSTUVWXYZ\]) country=\$3 ;;$/\t*) country=$3 ;;/' "$t"
	wvariant tool.no-xtrace-refusal '/^\*x\*) echo .nmb-wifi: refuses to run with xtrace (sh -x)/d;/^\*:xtrace:\*) echo/d' "$t"
	wvariant tool.reload-config 's/^\tlogger -t nmb-wifi .credentials set.$/&\n\treload_config/' "$t"
	wvariant tool.status-passes-iw 's/^\techo "link: \$link"$/&\n\tiw dev "$IFACE" link/' "$t"
	wvariant tool.wait-without-limit '/^\t\t\[ "\$waited" -lt "\$WAIT_LIMIT" \] || break$/d' "$t"
	wvariant tool.no-lock 's/^\tflock -n 9 || die/\ttrue || die/' "$t"
	wvariant tool.clear-keeps-key 's/^\t\toc_options="\$SECTION\.ssid \$SECTION\.key"$/\t\toc_options="$SECTION.ssid"/;s/^check_clear() { check_off \&\& shown_lacks "\$SECTION\.ssid" "\$SECTION\.key"/check_clear() { check_off \&\& shown_lacks "$SECTION.ssid"/' "$t"
	wvariant hook.no-chmod '/^\tchmod 0600 "\$nmb_w"$/d' "$h"
	wvariant hook.no-ifname '/^set wireless\.nmb_uplink\.ifname=.wlan0.$/d' "$h"
	wvariant hook.no-wpad-switch 's/^if nmb_ws_want; then$/if false; then/;s/^elif nmb_ws_linked; then$/elif false; then/' "$h"
	wvariant hook.radio-left-on 's/^\tnmb_b="\${nmb_b}set wireless\.\$nmb_radio\.disabled=.1.$/\tnmb_b="${nmb_b}/' "$h"
	wvariant hook.ap-kept '/^\t\tnmb_ws_has "wireless\.\$nmb_n\.mode=.sta." || nmb_b=/d' "$h"
	wvariant tool.no-trap '/^\ttrap interrupted INT TERM HUP$/d' "$t"
	wvariant tool.allexport-not-refused '/^\*a\*) echo .nmb-wifi: refuses to run with allexport/d;/^\*:allexport:\*) echo/d' "$t"
	wvariant tool.environment-kept 's/^\tunset "\$nmb_e" 2>\/dev\/null || :$/\t:/' "$t"
	wvariant tool.nul-dropped "s/^\t\traw=\$(head -c \"\$((INPUT_LIMIT + 1))\" | tr '\\\\000' '\\\\001'; echo .)/\t\traw=\$(head -c \"\$((INPUT_LIMIT + 1))\"; echo .)/" "$t"
	wvariant tool.no-input-limit '/^\t\t\[ "\$nb" -le "\$INPUT_LIMIT" \] || refuse/d' "$t"
	wvariant tool.odd-device-refused "s/^\t\t'' | \*\[!A-Za-z0-9_\]\*) radio='' ;;$/\t\t'' | *[!A-Za-z0-9_]*) refuse 'the Wi-Fi station section names no radio' ;;/" "$t"
	wvariant tool.status-reads-waiting 's/^\tnmb_ws_read$/\tnmb_ws=$(uci -q show wireless)/' "$t"
	local l=$WLIBF
	wvariant lib.station-flag-ignored 's/! nmb_ws_off nmb_uplink \&\& //' "$l"
	wvariant lib.radio-flag-ignored 's/ \&\& ! nmb_ws_off "\$nmb_ws_r"$//' "$l"
	wvariant lib.true-not-off "s/ || nmb_ws_has \"wireless\.\$1\.disabled='true'\"\$//" "$l"
	wvariant lib.yes-is-off "s/ || nmb_ws_has \"wireless\.\$1\.disabled='true'\"\$/& || nmb_ws_has \"wireless.\$1.disabled='yes'\"/" "$l"
	wvariant lib.type-not-checked "s/^\tnmb_ws_has 'wireless\.nmb_uplink=wifi-iface' \&\& nmb_ws_radio \&\&\$/\tnmb_ws_radio \&\&/" "$l"
	wvariant lib.name-not-asked 's/ \&\& nmb_ws_key wireless\.nmb_uplink\.ssid / /' "$l"
	wvariant lib.key-not-asked 's/ \&\& nmb_ws_key wireless\.nmb_uplink\.key; }/; }/' "$l"
	wvariant lib.radio-not-looked-up 's/^\t\[ -n "\$nmb_ws_r" \] \&\& nmb_ws_has "wireless\.\$nmb_ws_r=wifi-device" \&\& return 0$/\t[ -n "$nmb_ws_r" ] \&\& return 0/' "$l"
	wvariant lib.reads-waiting 's/^\tnmb_ws=\$(uci -q -X show \/etc\/config\/wireless 2>\/dev\/null) || nmb_ws=..$/\tnmb_ws=$(uci -q -X show wireless) || nmb_ws=""/' "$l"
	wvariant hook.ssid 's/^set wireless\.nmb_uplink\.disabled=.1.$/&\nset wireless.nmb_uplink.ssid='"'"'example-net'"'"'/' "$h"
}

# wifi_plants: each planted copy with the cases it must fail (o: the tool as it is, k: the hook)
wifi_plants() {
	local o=wifi.orig k=hook.orig wbad=0
	wplanted order-swapped tool.order-swapped "$k" set-stores set-stores || wbad=1
	wplanted quote-removed tool.quote-removed "$k" round-trip round-trip || wbad=1
	wplanted key-by-uci-set tool.key-by-uci-set "$k" needle needle || wbad=1
	wplanted name-echoed tool.name-echoed "$k" needle needle || wbad=1
	wplanted name-logged tool.name-logged "$k" needle needle || wbad=1
	wplanted chmod-after-write tool.chmod-after-write "$k" mode-before-write mode-before-write || wbad=1
	wplanted link-followed tool.link-followed "$k" refused-wireless-link refused-wireless-link || wbad=1
	wplanted no-length-check tool.no-length-check "$k" 'refuse-key-7 refuse-key-65' 'refuse-key-65 refuse-key-7' || wbad=1
	wplanted no-ascii-check tool.no-ascii-check "$k" 'refuse-key-not-ascii refuse-key-control' 'refuse-key-control refuse-key-not-ascii' || wbad=1
	wplanted no-hex-check tool.no-hex-check "$k" refuse-key-64-not-hex refuse-key-64-not-hex || wbad=1
	wplanted no-name-length tool.no-name-length "$k" 'refuse-name-empty refuse-name-33' 'refuse-name-33 refuse-name-empty' || wbad=1
	wplanted no-name-control tool.no-name-control "$k" refuse-name-control refuse-name-control || wbad=1
	wplanted no-third-line-check tool.no-third-line-check "$k" refuse-three-lines refuse-three-lines || wbad=1
	wplanted no-country-check tool.no-country-check "$k" refuse-country-form refuse-country-form || wbad=1
	wplanted no-xtrace-refusal tool.no-xtrace-refusal "$k" refuse-xtrace refuse-xtrace || wbad=1
	wplanted reload-config tool.reload-config "$k" cable-side-untouched cable-side-untouched || wbad=1
	wplanted status-passes-iw tool.status-passes-iw "$k" status-fixed-words status-fixed-words || wbad=1
	wplanted wait-without-limit tool.wait-without-limit "$k" set-never-connects set-never-connects || wbad=1
	wplanted no-lock tool.no-lock "$k" second-run-refused second-run-refused || wbad=1
	wplanted clear-keeps-key tool.clear-keeps-key "$k" clear-removes clear-removes || wbad=1
	wplanted hook-no-chmod "$o" hook.no-chmod 'hook-first-boot hook-second-event' 'hook-first-boot hook-second-event' || wbad=1
	wplanted hook-no-ifname "$o" hook.no-ifname hook-first-boot hook-first-boot || wbad=1
	wplanted hook-no-wpad-switch "$o" hook.no-wpad-switch \
		'hook-first-boot hook-upgrade-without-credentials hook-upgrade-with-credentials hook-upgrade-radio-off' \
		'hook-first-boot hook-upgrade-radio-off hook-upgrade-with-credentials hook-upgrade-without-credentials' || wbad=1
	wplanted hook-ssid "$o" hook.ssid 'hook-first-boot image-has-no-secrets' 'hook-first-boot image-has-no-secrets' || wbad=1
	wplanted hook-radio-left-on "$o" hook.radio-left-on 'hook-first-boot hook-radio-made-off' hook-radio-made-off || wbad=1
	wplanted hook-ap-kept "$o" hook.ap-kept 'hook-first-boot hook-later-radio-no-ap' 'hook-first-boot hook-later-radio-no-ap' || wbad=1
	wplanted no-trap tool.no-trap "$k" 'interrupted-before-commit interrupted-during-commit interrupted-after-commit' \
		'interrupted-after-commit interrupted-before-commit interrupted-during-commit' || wbad=1
	wplanted allexport-not-refused tool.allexport-not-refused "$k" refuse-allexport refuse-allexport || wbad=1
	wplanted environment-kept tool.environment-kept "$k" 'needle needle-exported' needle-exported || wbad=1
	wplanted nul-dropped tool.nul-dropped "$k" 'refuse-nul round-trip' refuse-nul || wbad=1
	wplanted no-input-limit tool.no-input-limit "$k" refuse-too-long refuse-too-long || wbad=1
	wplanted odd-device-refused tool.odd-device-refused "$k" 'off-clear-odd-device off-keeps clear-removes' off-clear-odd-device || wbad=1
	wplanted status-reads-waiting tool.status-reads-waiting "$k" 'status-reads-flash status-fixed-words' status-reads-flash || wbad=1
	local f=hook-follow-rule
	wplanted lib-station-flag-ignored "$o" "$k" "$f status-fixed-words" "$f" lib.station-flag-ignored || wbad=1
	wplanted lib-radio-flag-ignored "$o" "$k" "$f status-fixed-words" "$f" lib.radio-flag-ignored || wbad=1
	wplanted lib-name-not-asked "$o" "$k" "$f hook-first-boot" "$f" lib.name-not-asked || wbad=1
	wplanted lib-key-not-asked "$o" "$k" "$f hook-first-boot" "$f" lib.key-not-asked || wbad=1
	wplanted lib-true-not-off "$o" "$k" "$f" "$f" lib.true-not-off || wbad=1
	wplanted lib-yes-is-off "$o" "$k" "$f" "$f" lib.yes-is-off || wbad=1
	wplanted lib-type-not-checked "$o" "$k" "status-reads-flash $f" status-reads-flash lib.type-not-checked || wbad=1
	wplanted lib-radio-not-looked-up "$o" "$k" "$f off-clear-odd-device" "$f" lib.radio-not-looked-up || wbad=1
	wplanted lib-reads-waiting "$o" "$k" "hook-reads-flash status-reads-flash $f" 'hook-reads-flash status-reads-flash' lib.reads-waiting || wbad=1
	return "$wbad"
}

# wifi_doc: the usage text of the command is in the command reference, whole, and every command
# is named there with its own heading (U-R18)
wifi_doc() {
	local c
	[ -f "$WDOC" ] || { echo "FAIL help-equals-doc: $WDOC is missing"; return 1; }
	if ! awk '/^<!-- usage -->$/ { on = 1; next } /^<!-- \/usage -->$/ { on = 0 } on' "$WDOC" | sed '1d;$d' |
		cmp -s - "$W/test/out/help.txt"; then
		echo 'FAIL help-equals-doc: the usage text in docs/cli/nmb-wifi.md is not what nmb-wifi --help prints'
		return 1
	fi
	for c in 'set --country CC' on off clear status; do
		grep -q "^### \`nmb-wifi $c\`" "$WDOC" || { echo "FAIL help-equals-doc: no section for $c"; return 1; }
	done
	echo 'PASS help-equals-doc'
}

wifi_part() {
	setup
	wifi_variants
	if [ -n "${NMB_WIFI_ONLY:-}" ]; then
		# shellcheck disable=SC2086 # a list of case names, for work on single cases
		wrun /test/wifi.orig /test/hook.orig $NMB_WIFI_ONLY
		return
	fi
	wrun || return 1
	wifi_doc || return 1
	wifi_plants
}

rc=0
wifi_part || rc=1
if [ "$rc" -ne 0 ]; then
	echo 'wifi-selftest: FAILED'
	exit 1
fi
echo 'wifi-selftest: all cases passed'
