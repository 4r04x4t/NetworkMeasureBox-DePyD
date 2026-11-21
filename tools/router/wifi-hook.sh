# shellcheck shell=sh disable=SC2015,SC2154,SC2217 # rc, err, bad: of wifi-cases.sh; "run set ... <FILE": run reads it
# The cases of the Wi-Fi hook 20-nmb-wifi-sta (brief RT-1043u 4.3, 6.4; U-R16, U-R17), sourced by
# wifi-cases.sh at its end (its helpers, its HOOK and TOOL). Every event goes through the image's
# own hotplug-call ieee80211, so 10-wifi-detect (with the wifi stub's "config") runs first.

# U-R16: what the first add event leaves: the station of 4.3, radio and station off, no access
# point, no name, key or country; root 0600; the service switched off (no credentials)
c_hook_first() {
	want hook-first-boot || return 0
	bad=''
	first_boot
	[ "$rc" = 0 ] || bad="$bad result($rc|$err)"
	state_is off || bad="$bad file($("$UCI" -q show wireless | tr '\n' ' '))"
	mode_ok || bad="$bad mode"
	! waiting || bad="$bad waiting-changes"
	unlinked || bad="$bad service-left-on"
	called 'wpad disable' && called 'wpad stop' || bad="$bad service-not-switched-off"
	[ -z "$(forbidden)" ] || bad="$bad $(forbidden)"
	verdict hook-first-boot
}

# U-R16: a later add event writes nothing, keeps what the owner changed and sets the mode again
c_hook_again() {
	want hook-second-event || return 0
	fresh
	bad=''
	"$UCI" -q set wireless.radio0.channel=6 && "$UCI" -q commit wireless
	chmod 0644 "$W"
	before=$(wsum)
	event add
	[ "$rc" = 0 ] || bad="$bad result($rc|$err)"
	[ "$(wsum)" = "$before" ] || bad="$bad changed"
	[ "$(get radio0.channel)" = 6 ] || bad="$bad owner-value-lost"
	mode_ok || bad="$bad mode-not-set-again"
	! called 'uci -q batch' && ! called 'uci commit' && ! called 'wpad ' || bad="$bad calls"
	verdict hook-second-event
}

# other actions do nothing at all
c_hook_actions() {
	want hook-other-actions || return 0
	fresh
	bad=''
	chmod 0644 "$W"
	ln -sf ../init.d/wpad /etc/rc.d/S19wpad
	before=$(wsum)
	for c_a in remove change move; do
		event "$c_a"
		[ "$rc" = 0 ] || bad="$bad $c_a($rc)"
	done
	[ "$(wsum)" = "$before" ] && [ -L /etc/rc.d/S19wpad ] || bad="$bad changed"
	[ -z "$(find "$W" -maxdepth 0 -perm 0600)" ] || bad="$bad mode-set"
	! called 'uci ' && ! called 'wpad ' && ! called 'chmod' || bad="$bad calls"
	verdict hook-other-actions
}

# a link in the place of the file is not followed: its mode and its owner stay
c_hook_link() {
	want hook-link-not-followed || return 0
	fresh
	bad=''
	mv "$W" /test/state/elsewhere
	chmod 0644 /test/state/elsewhere
	ln -s /test/state/elsewhere "$W"
	event add
	[ -n "$(find /test/state/elsewhere -maxdepth 0 -perm 0644)" ] || bad="$bad target-changed"
	! called 'chmod' && ! called 'chown' || bad="$bad calls"
	verdict hook-link-not-followed
}

# the decision of the orchestrator (u1 notes, open point 1): after a settings-keeping sysupgrade
# the new image's start links of wpad are back. The hook makes the switch follow the settings.
c_hook_upgrade() {
	if want hook-upgrade-without-credentials; then
		fresh
		bad=''
		ln -sf ../init.d/wpad /etc/rc.d/S19wpad
		ln -sf ../init.d/wpad /etc/rc.d/K21wpad
		: >/test/state/wpad.up
		before=$(wsum)
		event add
		unlinked && [ ! -e /test/state/wpad.up ] || bad="$bad service-left-on"
		[ "$(wsum)" = "$before" ] || bad="$bad file-changed"
		verdict hook-upgrade-without-credentials
	fi
	if want hook-upgrade-with-credentials; then
		fresh
		bad=''
		creds 'example-net' 'made-up passphrase 01'
		run set --country XX <"$CRED"
		[ "$rc" = 0 ] || bad="$bad set($rc|$err)"
		# the links of a unit whose service was switched off by an image older than nmb-wifi
		rm -f /etc/rc.d/S19wpad /etc/rc.d/K21wpad /test/state/wpad.up
		: >/test/rec/order
		before=$(wsum)
		event add
		linked && [ -e /test/state/wpad.up ] || bad="$bad service-not-on"
		[ "$(wsum)" = "$before" ] || bad="$bad file-changed"
		e=$(at 'wpad enable') s=$(at 'wpad start')
		[ "$e" -gt 0 ] && [ "$s" -gt "$e" ] || bad="$bad order($e,$s)"
		# and with the links there, nothing is called
		: >/test/rec/order
		event add
		! called 'wpad ' || bad="$bad called-when-agreeing"
		verdict hook-upgrade-with-credentials
	fi
	if want hook-upgrade-radio-off; then
		fresh
		bad=''
		creds 'example-net' 'made-up passphrase 01'
		run set --country XX <"$CRED"
		run off </dev/null
		[ "$rc" = 0 ] || bad="$bad off($rc|$err)"
		ln -sf ../init.d/wpad /etc/rc.d/S19wpad
		ln -sf ../init.d/wpad /etc/rc.d/K21wpad
		event add
		unlinked || bad="$bad service-left-on"
		[ "$(get nmb_uplink.key)" = 'made-up passphrase 01' ] || bad="$bad credentials-lost"
		verdict hook-upgrade-radio-off
	fi
}

# U-R16, U-R25: the image's files set no name, key or country
c_hook_text() {
	want image-has-no-secrets || return 0
	bad=''
	t=$(grep -rnE "(option (ssid|key|country) |\.(ssid|key|country)=)'?[^'\$]" /test/image-files "$HOOK" "$TOOL" 2>/dev/null | grep -v '^[^:]*:[0-9]*:[[:space:]]*#' || :)
	[ -z "$t" ] || bad="$bad $(printf '%s' "$t" | tr '\n' ' ')"
	verdict image-has-no-secrets
}

c_hook_first
c_hook_again
c_hook_actions
c_hook_link
c_hook_upgrade
c_hook_text
