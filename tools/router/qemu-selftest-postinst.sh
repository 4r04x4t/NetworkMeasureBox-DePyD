# shellcheck shell=bash
# shellcheck disable=SC2154 # tmp, HERE: qemu-selftest.sh's; expect: its case function
# Cases of the package's postinst (tools/router/control/postinst, package DIAG-1), sourced by
# qemu-selftest.sh and run with the PC's sh on offline roots (IPKG_INSTROOT; hermetic). The fault
# they reproduce: on the malta guest an opkg install during the first boot ran the stock
# add_group_and_user (Require-User) at the same time as /etc/uci-defaults/13_fix-group-user; both
# appended the lines of nmb, and group_add_user then built a sed expression from the two-line
# group entry ("sed: unmatched '/'") and left nmb out of its group (M-04a guest run 3; DIAG-1
# guests 4 and 5: two passwd lines, 'nmb:x:372:nmbnmb' or 'nmb:x:372:' twice).
set -euo pipefail
readonly PI_GROUP='root:x:0:
daemon:x:1:
network:x:101:
nogroup:x:65534:'
readonly PI_USERS='root:x:0:0:root:/root:/bin/ash
daemon:*:1:1:daemon:/var:/bin/false
network:*:101:101:network:/var:/bin/false
nobody:*:65534:65534:nobody:/var:/bin/false'
readonly PI_SHADOW='root:::0:99999:7:::
daemon:*:0:0:99999:7:::'
readonly PI_WANT_GROUP='nmb:x:372:nmb'
readonly PI_WANT_USER='nmb:x:372:372:nmb:/var/run/nmb:/bin/false'
readonly PI_WANT_SHADOW='nmb:x:0:0:99999:7:::'

# pi_root NAME [GROUP_EXTRA PASSWD_EXTRA]: an offline root with the files above (plus the given
# lines) and a lib/functions.sh whose default_postinst only notes that it ran.
pi_root() {
	local r="$tmp/pi-$1"
	mkdir -p -- "$r/etc" "$r/lib"
	printf '%s\n' "$PI_GROUP" ${2:+"$2"} >"$r/etc/group"
	printf '%s\n' "$PI_USERS" ${3:+"$3"} >"$r/etc/passwd"
	printf '%s\n' "$PI_SHADOW" >"$r/etc/shadow"
	chmod 0600 "$r/etc/shadow"
	# shellcheck disable=SC2016 # expanded by the postinst's shell
	printf 'default_postinst() { echo ran >>"$IPKG_INSTROOT/default_postinst"; }\n' >"$r/lib/functions.sh"
	echo "$r"
}

# pi_run ROOT: the postinst on ROOT, its output and exit code.
pi_run() {
	IPKG_INSTROOT=$1 sh "$HERE/control/postinst" configure
}

# pi_lines ROOT: what a case compares: every nmb line of the three files, the other lines' count,
# the shadow file's mode, how often default_postinst ran.
pi_lines() {
	local f
	for f in group passwd shadow; do
		grep '^nmb:' "$1/etc/$f" | sed "s/^/$f /" || echo "$f none"
		echo "$f others $(grep -vc '^nmb:' "$1/etc/$f" || true)"
	done
	echo "shadow mode $(stat -c %a "$1/etc/shadow")"
	echo "default_postinst $(grep -c . "$1/default_postinst" 2>/dev/null || echo 0)"
	echo "leftovers $(find "$1/etc" -name '*.nmbd-new*' | wc -l)"
}

# pi_want OTHERS_GROUP OTHERS_PASSWD RUNS [GROUP_LINE]: the lines of a good root.
pi_want() {
	printf 'group %s\ngroup others %s\npasswd %s\npasswd others %s\nshadow %s\nshadow others 2\nshadow mode 600\ndefault_postinst %s\nleftovers 0\n' \
		"${4:-$PI_WANT_GROUP}" "$1" "$PI_WANT_USER" "$2" "$PI_WANT_SHADOW" "$3"
}

# pi_check WANT ROOT: prints "same" when the lines of ROOT are WANT, else both.
pi_check() {
	local got
	got=$(pi_lines "$2")
	[ "$got" = "$1" ] && echo same || printf 'got:\n%s\nwant:\n%s\n' "$got" "$1"
}

postinst_cases() {
	local r
	# a fresh root: the three lines, exact, and default_postinst once
	r=$(pi_root fresh)
	pi_run "$r" >/dev/null 2>&1
	expect postinst-fresh 0 '^same$' pi_check "$(pi_want 4 4 1)" "$r"
	# again: nothing changes (no second line), default_postinst again
	pi_run "$r" >/dev/null 2>&1
	expect postinst-again 0 '^same$' pi_check "$(pi_want 4 4 2)" "$r"
	# the state the race left (two nmb group lines without the member, two passwd lines): repaired
	r=$(pi_root race $'nmb:x:372:\nnmb:x:372:' "$PI_WANT_USER"$'\n'"$PI_WANT_USER")
	expect postinst-race-state-runs 0 '^$' pi_run "$r"
	expect postinst-race-state-repaired 0 '^same$' pi_check "$(pi_want 4 4 1)" "$r"
	# 'nmbnmb' (the stock sed appended nmb to a two-line entry, DIAG-1 guest 4): dropped, nmb listed;
	# another member is kept
	r=$(pi_root nmbnmb 'nmb:x:372:nmbnmb,bob' "$PI_WANT_USER")
	pi_run "$r" >/dev/null 2>&1
	expect postinst-member-repaired 0 '^same$' pi_check "$(pi_want 4 4 1 'nmb:x:372:bob,nmb')" "$r"
	# eight runs at once on a fresh root: one line each
	r=$(pi_root parallel)
	for _ in 1 2 3 4 5 6 7 8; do pi_run "$r" >/dev/null 2>&1 & done
	wait
	expect postinst-parallel 0 '^same$' pi_check "$(pi_want 4 4 8)" "$r"
	# text that would break an expression built from the file: kept byte for byte, members kept
	r=$(pi_root odd $'we/ird:x:500:a.b,[c]*\nnmb:x:372:alice' "odd/name:*:501:500:x/y:/var:/bin/false")
	pi_run "$r" >/dev/null 2>&1
	expect postinst-odd-text 0 '^same$' pi_check "$(pi_want 5 5 1 'nmb:x:372:alice,nmb')" "$r"
	expect postinst-odd-kept 0 '^we/ird:x:500:a\.b,\[c\]\*$' grep -F 'we/ird' "$r/etc/group"
	# a foreign uid 372: refused, nothing written (brief RT-1043a3 8.3 as before)
	r=$(pi_root clash '' 'other:x:372:100::/:/bin/false')
	expect postinst-clash-refused 1 'uid or gid 372 is held by another name' pi_run "$r"
	# shellcheck disable=SC2016 # expanded by the inner bash
	expect postinst-clash-nothing 0 '^group none$' bash -c '! grep -q "^nmb:" "$1/etc/group" && echo "group none"' _ "$r"
	pi_round2
	pi_stock_race
}

# pi_same ROOT: prints "intact" when ROOT's three files are byte for byte their copies in ROOT/keep
# and no temporary copy is left.
pi_same() {
	local f
	for f in passwd group shadow; do
		[ ! -e "$1/keep/$f" ] || cmp -s -- "$1/keep/$f" "$1/etc/$f" || { echo "etc/$f changed"; return 0; }
	done
	[ -z "$(find "$1/etc" -name '*.nmbd-new*')" ] || { echo 'a temporary copy is left'; return 0; }
	echo intact
}

pi_keep() {
	mkdir -p -- "$1/keep"
	cp -p -- "$1/etc/passwd" "$1/etc/group" "$1/keep/"
	[ ! -e "$1/etc/shadow" ] || cp -p -- "$1/etc/shadow" "$1/keep/"
}

# pi_round2: the rules of the verifier's round of DIAG-1 (F1, F2, F6-F9).
pi_round2() {
	local r
	# F1: a full file system (a 64 KiB tmpfs filled up): the copies cannot be written; the originals
	# stay byte for byte, exit 1, one message, no temporary copy left; also with group missing
	# busybox awk exits 0 when its writes fail; the PC's awk does not: an awk in front of it turns a
	# failed write's status into 0, as busybox gives it (other failures keep their status)
	mkdir -p -- "$tmp/pi-bb"
	# shellcheck disable=SC2016 # expanded by the wrapper
	printf '#!/bin/sh\ne=$(mktemp)\n"%s" "$@" 2>"$e"; rc=$?\nif [ "$rc" -ne 0 ] && grep -q "error writing" "$e"; then rc=0; else cat "$e" >&2; fi\nrm -f "$e"\nexit "$rc"\n' \
		"$(command -v awk)" >"$tmp/pi-bb/awk"
	chmod +x "$tmp/pi-bb/awk"
	if unshare -rm true 2>/dev/null; then
		for g in present absent; do
			r=$(pi_root "full-$g")
			# shellcheck disable=SC2016 # expanded by the inner sh
			expect "postinst-full-disk-group-$g" 0 '^result rc 1 intact$' \
				unshare -rm sh -c '
					cp -a "$1/etc" "$1/etc.src" && mount -t tmpfs -o size=64k tmpfs "$1/etc" && cp -p "$1/etc.src/"* "$1/etc/" || exit 9
					[ "$3" = present ] || rm -f "$1/etc/group" "$1/etc.src/group"
					yes >"$1/etc/fill" 2>/dev/null
					rc=0; PATH="$4:$PATH" IPKG_INSTROOT=$1 sh "$2" configure || rc=$?
					res=intact
					for f in passwd group shadow; do [ ! -e "$1/etc.src/$f" ] || cmp -s "$1/etc.src/$f" "$1/etc/$f" || res="etc/$f changed"; done
					[ -z "$(find "$1/etc" -name "*.nmbd-new*")" ] || res="a temporary copy is left"
					echo "result rc $rc $res"' _ "$r" "$HERE/control/postinst" "$g" "$tmp/pi-bb"
		done
	else
		echo 'note  postinst-full-disk: not run (no user and mount namespace)'
	fi
	# F10 (round 3): the copy cut inside its last line, the nmb line, at the end of the only free
	# page (the checker's full3.sh): passwd without nmb padded to 4,079 bytes (its copy needs 4,120),
	# group whose last line nmb:x:372:alice grows by ",nmb" over the page; exit 1, files intact
	if unshare -rm true 2>/dev/null; then
		for c in passwd group; do
			r=$(pi_root "cut-$c")
			# shellcheck disable=SC2016 # expanded by the inner sh
			expect "postinst-cut-nmb-line-$c" 0 '^result rc 1 intact$' \
				unshare -rm sh -c '
					e=$1/etc
					if [ "$3" = passwd ]; then
						n=$((4079 - $(wc -c <"$e/passwd") - 28))
						printf "filler:x:900:900:%s:/:/bin/false\n" "$(head -c "$n" /dev/zero | tr "\0" g)" >>"$e/passwd"
					else
						n=$((4094 - $(wc -c <"$e/group") - 22))
						printf "filler:x:900:%s\nnmb:x:372:alice\n" "$(head -c "$n" /dev/zero | tr "\0" g)" >>"$e/group"
					fi
					cp -a "$e" "$1/etc.src" && mount -t tmpfs -o size=64k tmpfs "$e" && cp -p "$1/etc.src/"* "$e/" || exit 9
					echo x >"$e/pad"; yes >"$e/fill" 2>/dev/null; rm -f "$e/pad"
					rc=0; PATH="$4:$PATH" IPKG_INSTROOT=$1 sh "$2" configure || rc=$?
					res=intact
					for f in passwd group shadow; do cmp -s "$1/etc.src/$f" "$e/$f" || res="etc/$f changed"; done
					[ -z "$(find "$e" -name "*.nmbd-new*")" ] || res="a temporary copy is left"
					echo "result rc $rc $res"' _ "$r" "$HERE/control/postinst" "$c" "$tmp/pi-bb"
		done
	fi
	# a cut nmb line (an older install on a full disk) and one a later stock user_add glued another
	# user onto are refused, the file left as it is
	for c in 'nmb:x:372:372:nmb' 'nmb:x:372:372:nmbfoo:x:500:500:foo:/var:/bin/false'; do
		r=$(pi_root "shape-${#c}" '' "$c")
		pi_keep "$r"
		expect "postinst-malformed-nmb-${#c}-refused" 1 'is cut or joined to another; restore the file' pi_run "$r"
		expect "postinst-malformed-nmb-${#c}-kept" 0 '^intact$' pi_same "$r"
	done
	# F2: under umask 000 the copies are never readable by group or others before their final mode
	# (a chmod in front of the real one notes each copy's mode when it is called)
	r=$(pi_root umask)
	mkdir -p -- "$tmp/pi-bin"
	# shellcheck disable=SC2016 # expanded by the wrapper
	printf '#!/bin/sh
ls -ln "$2" | cut -c1-10 >>"%s/modes"
exec "%s" "$@"
' "$r" "$(command -v chmod)" >"$tmp/pi-bin/chmod"
	chmod +x "$tmp/pi-bin/chmod"
	(umask 000 && PATH="$tmp/pi-bin:$PATH" pi_run "$r" >/dev/null 2>&1)
	expect postinst-temp-mode 0 '^-rw-------$' sort -u "$r/modes"
	expect postinst-temp-mode-all 0 '^3$' grep -c . "$r/modes"
	# F6: a symlinked file is refused and nothing is replaced; each file keeps its own mode
	r=$(pi_root link)
	mv -- "$r/etc/passwd" "$r/etc/passwd.real" && ln -s passwd.real "$r/etc/passwd"
	pi_keep "$r"
	expect postinst-symlink-refused 1 'etc/passwd is a symlink; not installed' pi_run "$r"
	expect postinst-symlink-kept 0 '^intact$' pi_same "$r"
	r=$(pi_root mode)
	chmod 0640 "$r/etc/group"
	pi_run "$r" >/dev/null 2>&1
	expect postinst-mode-kept 0 '^-rw-r-----' ls -l "$r/etc/group"
	# F7: a missing passwd or group is an error; a missing shadow is not
	r=$(pi_root nogroup)
	rm -f -- "$r/etc/group"
	expect postinst-group-missing 1 'etc/group is missing' pi_run "$r"
	r=$(pi_root nopasswd)
	rm -f -- "$r/etc/passwd"
	expect postinst-passwd-missing 1 'etc/passwd is missing' pi_run "$r"
	r=$(pi_root noshadow)
	rm -f -- "$r/etc/shadow"
	expect postinst-shadow-missing-ok 0 '^$' pi_run "$r"
	# F8: CRLF files: the nmb line is written without CR, every other line keeps its CR
	r=$(pi_root crlf)
	sed -i 's/$/\r/' "$r/etc/group" "$r/etc/passwd"
	printf 'nmb:x:372:alice\r\n' >>"$r/etc/group"
	pi_run "$r" >/dev/null 2>&1
	expect postinst-crlf-nmb 0 '^nmb:x:372:alice,nmb$' grep '^nmb:' "$r/etc/group"
	expect postinst-crlf-others 0 '^4$' grep -c $'\r$' "$r/etc/group"
	# F9: another user whose primary group is 372 is refused
	r=$(pi_root primgid '' 'other:x:999:372::/:/bin/false')
	pi_keep "$r"
	expect postinst-primary-gid-refused 1 "another user's group is 372" pi_run "$r"
	expect postinst-primary-gid-kept 0 '^intact$' pi_same "$r"
}

# pi_stock_race: the fault itself, with the image's own lib/functions.sh when the self-test is given
# a 22.03 rootfs (NMB_ROUTER_ROOTFS, as build.sh --rootfs exports it; not part of the tree): two
# stock add_group_and_user runs at once for a package with Require-User nmb=372:nmb=372, as the
# install and 13_fix-group-user ran on the guest, write the nmb lines twice and the group's sed
# fails, in at least one of PI_RACE_TRIES tries. Without a rootfs the case says it did not run.
readonly PI_RACE_TRIES=20
pi_stock_race() {
	local fn=${NMB_ROUTER_ROOTFS:-}/lib/functions.sh r t hits=0
	if [ -z "${NMB_ROUTER_ROOTFS:-}" ] || [ ! -s "$fn" ]; then
		echo 'note  postinst-stock-race: not run (no NMB_ROUTER_ROOTFS with lib/functions.sh)'
		return 0
	fi
	# shellcheck disable=SC2016 # expanded by the run's shell
	printf '%s\n' '. "$IPKG_INSTROOT/lib/functions.sh"' 'root=$IPKG_INSTROOT' 'add_group_and_user nmbd' >"$tmp/pi-stock.sh"
	for t in $(seq "$PI_RACE_TRIES"); do
		r=$(pi_root "stock$t")
		cp -- "$fn" "$r/lib/functions.sh"
		mkdir -p -- "$r/usr/lib/opkg/info"
		printf 'Package: nmbd\nRequire-User: nmb=372:nmb=372\n' >"$r/usr/lib/opkg/info/nmbd.control"
		IPKG_INSTROOT=$r sh "$tmp/pi-stock.sh" 2>>"$r/err" &
		IPKG_INSTROOT=$r sh "$tmp/pi-stock.sh" 2>>"$r/err" &
		wait
		[ "$(grep -c '^nmb:' "$r/etc/group")" -le 1 ] || hits=$((hits + 1))
	done
	expect postinst-stock-race-reproduced 0 '^[1-9][0-9]* of ' echo "$hits of $PI_RACE_TRIES stock double runs wrote nmb twice"
	# and the package's own postinst repairs that root
	cp -- "$tmp/pi-fresh/lib/functions.sh" "$r/lib/functions.sh"
	rm -f -- "$r/usr/lib/opkg/info/nmbd.control"
	pi_run "$r" >/dev/null 2>&1
	expect postinst-stock-race-repaired 0 'group nmb:x:372:nmb$' pi_lines "$r"
}
