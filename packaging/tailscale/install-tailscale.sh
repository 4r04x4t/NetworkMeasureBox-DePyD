#!/bin/sh
# Install Tailscale from Tailscale's own package repository for this distribution, so a box with
# no display can be reached (package TS-INSTALL, owner 2026-12-04). Run as root, by the NMB
# installer or by hand. Idempotent: an installed tailscaled is kept as it is.
#
#   install-tailscale.sh [--authkey-file PATH] [--operator USER] [--dry-run]
#   Test harness only: NMB_TS_FETCH=CMD replaces the https fetch (CMD URL OUT).
#
# Trust: the repository's signing key is fetched over https only (TLS 1.2+, https redirects
# only) and must have the pinned primary fingerprint below (gpg), or, where gpg is missing,
# the pinned sha256 of the key file; anything else aborts before a package source is written.
# The package manager then checks every package against that key. No script is piped to sh.
#
# Auth key (optional, the least exposure for a box with no display): --authkey-file copies the
# key to /etc/nmb/tailscale-authkey (root, 0600); nmb-tailscale-key.service (nmbd
# --tailscale-key-login) sends it once to tailscaled over its LocalAPI and removes it. It is
# never printed, logged or passed on a command line. Without a key, the login link is on the
# web page (Tailscale), in nmbd --status (root) and in the bot's /tailscale (owner).
#
# Exit: 0 installed (or already there); 1 refused or failed; 3 installed, a reboot is needed
# (rpm-ostree).
set -eu

# Tailscale Inc. (Package repository signing key) <info@tailscale.com>, seen 2026-12-04 at
# pkgs.tailscale.com for debian/ubuntu (*.noarmor.gpg) and fedora (repo.gpg).
TS_FPR=2596A99EAAB33821893C0A79458CA832957F5868
TS_SHA_DEB=3e03dacf222698c60b8e2f990b809ca1b3e104de127767864284e6c228f1fb39
TS_SHA_RPM=53c6f7dfbd774839d9f37e6c5022ba952108aba9a0e556a56f292a9eb605d7cf
BASE=https://pkgs.tailscale.com/stable

KEYFILE='' OPERATOR=nmbd DRY=0
while [ "$#" -gt 0 ]; do
	case "$1" in
	--authkey-file) KEYFILE=${2:?}; shift 2 ;;
	--operator) OPERATOR=${2:?}; shift 2 ;;
	--dry-run) DRY=1; shift ;;
	*) echo "install-tailscale: unknown option $1" >&2; exit 1 ;;
	esac
done
ROOT=${NMB_TS_ROOT:-}
say() { printf 'install-tailscale: %s\n' "$*"; }
die() { printf 'install-tailscale: %s\n' "$*" >&2; exit 1; }
act() { if [ "$DRY" = 1 ]; then say "[dry-run] $*"; else "$@"; fi; }
[ "$DRY" = 1 ] || [ "$(id -u)" = 0 ] || die 'run as root'
case "$OPERATOR" in *[!a-z0-9_-]* | '') die "bad operator name" ;; esac

fetch() { # fetch URL OUT
	if [ -n "${NMB_TS_FETCH:-}" ]; then $NMB_TS_FETCH "$1" "$2"; return; fi
	if command -v curl >/dev/null 2>&1; then
		curl -fsS --proto '=https' --proto-redir '=https' --tlsv1.2 --max-time 60 -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q --https-only --secure-protocol=TLSv1_2 -T 60 -O "$2" "$1"
	else
		die 'neither curl nor wget is installed: install one first'
	fi
}

# checkkey FILE SHA: the pinned fingerprint (gpg) or the pinned file hash.
checkkey() {
	if command -v gpg >/dev/null 2>&1; then
		gh=$(mktemp -d)
		got=$(GNUPGHOME=$gh gpg --batch --show-keys --with-colons "$1" 2>/dev/null | awk -F: '$1=="pub"{p=1;next} p&&$1=="fpr"{print $10;p=0}')
		rm -rf "$gh"
		[ "$got" = "$TS_FPR" ] || die "signing key fingerprint '$got' is not the pinned $TS_FPR: aborted, nothing installed"
	else
		got=$(sha256sum <"$1" | cut -d' ' -f1)
		[ "$got" = "$2" ] || die "signing key file sha256 $got is not the pinned one (no gpg to read the fingerprint): aborted"
	fi
	say "signing key checked ($TS_FPR)"
}

authkey() { # put the key file in place for nmb-tailscale-key.service; never shown
	[ -n "$KEYFILE" ] || return 0
	if [ ! -f "$KEYFILE" ] || [ ! -r "$KEYFILE" ]; then die "auth key file $KEYFILE cannot be read"; fi
	sz=$(wc -c <"$KEYFILE")
	if [ "$sz" -lt 16 ] || [ "$sz" -gt 256 ]; then die 'auth key file: not a Tailscale auth key (size)'; fi
	head -c 6 "$KEYFILE" | grep -qx 'tskey-' || die 'auth key file: not a Tailscale auth key (tskey-...)'
	if [ "$DRY" = 1 ]; then say '[dry-run] would copy the auth key to /etc/nmb/tailscale-authkey (root 0600)'; return; fi
	install -d -m 0755 "$ROOT/etc/nmb"
	(umask 077 && install -m 0600 -o 0 -g 0 "$KEYFILE" "$ROOT/etc/nmb/tailscale-authkey")
	say 'auth key placed for one login (/etc/nmb/tailscale-authkey, root 0600; removed after use)'
}

setup() { # operator and the one-time key unit; the hostname stays the box's own
	if [ "$DRY" = 1 ]; then say "[dry-run] would enable tailscaled, set operator $OPERATOR"; return; fi
	systemctl enable --now tailscaled
	i=0
	until tailscale status --json >/dev/null 2>&1 || [ "$i" -ge 20 ]; do i=$((i + 1)); sleep 1; done
	if id "$OPERATOR" >/dev/null 2>&1; then
		tailscale set --operator="$OPERATOR" && say "operator: $OPERATOR (nmbd can make the page's changes)"
	else
		say "user $OPERATOR does not exist yet: run 'tailscale set --operator=$OPERATOR' after nmbd is installed"
	fi
	if [ -f "$ROOT/etc/systemd/system/nmb-tailscale-key.service" ] && [ -f "$ROOT/etc/nmb/tailscale-authkey" ]; then
		systemctl start nmb-tailscale-key.service || say 'the key login did not finish: see journalctl -u nmb-tailscale-key'
	fi
}

authkey
if command -v tailscaled >/dev/null 2>&1; then
	say "tailscaled is installed already ($(tailscale version 2>/dev/null | head -n1)): package left as it is"
	setup
	exit 0
fi

# shellcheck disable=SC1091
. "$ROOT/etc/os-release"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
case "${ID:-}:${ID_LIKE:-}" in
debian:* | ubuntu:* | raspbian:* | *:*debian* | *:*ubuntu*)
	dist=$ID
	case "$ID" in raspbian) dist=raspbian ;; debian | ubuntu) ;; *) case "${ID_LIKE:-}" in *ubuntu*) dist=ubuntu ;; *) dist=debian ;; esac ;; esac
	code=${VERSION_CODENAME:-}
	[ -n "$code" ] || die 'os-release has no VERSION_CODENAME'
	case "$code" in *[!a-z0-9]*) die "odd codename $code" ;; esac
	fetch "$BASE/$dist/$code.noarmor.gpg" "$TMP/key.gpg" || die "Tailscale has no repository for $dist $code (or it cannot be reached)"
	checkkey "$TMP/key.gpg" "$TS_SHA_DEB"
	act install -D -m 0644 "$TMP/key.gpg" "$ROOT/usr/share/keyrings/tailscale-archive-keyring.gpg"
	line="deb [signed-by=/usr/share/keyrings/tailscale-archive-keyring.gpg] $BASE/$dist $code main"
	if [ "$DRY" = 1 ]; then say "[dry-run] would write tailscale.list: $line"; else
		printf '# Tailscale packages for %s %s (NMB install-tailscale.sh)\n%s\n' "$dist" "$code" "$line" >"$ROOT/etc/apt/sources.list.d/tailscale.list"
	fi
	act apt-get update
	act env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends tailscale
	;;
fedora:* | *:*fedora*)
	fetch "$BASE/fedora/repo.gpg" "$TMP/key.gpg" || die 'the Tailscale key cannot be fetched'
	checkkey "$TMP/key.gpg" "$TS_SHA_RPM"
	act install -D -m 0644 "$TMP/key.gpg" "$ROOT/etc/pki/rpm-gpg/RPM-GPG-KEY-tailscale"
	if [ "$DRY" = 1 ]; then say '[dry-run] would write /etc/yum.repos.d/tailscale.repo'; else
		cat >"$ROOT/etc/yum.repos.d/tailscale.repo" <<REPO
[tailscale-stable]
name=Tailscale stable
baseurl=$BASE/fedora/\$basearch
enabled=1
type=rpm
repo_gpgcheck=1
gpgcheck=1
gpgkey=file:///etc/pki/rpm-gpg/RPM-GPG-KEY-tailscale
REPO
	fi
	if [ -e /run/ostree-booted ]; then
		act rpm-ostree install --idempotent tailscale
		say 'tailscale is layered: reboot, then run this script again to enable tailscaled and set the operator'
		exit 3
	fi
	act dnf install -y tailscale
	;;
alpine:*)
	act apk add tailscale # Alpine's community repository, signed by Alpine
	if [ "$DRY" = 0 ]; then rc-update add tailscale default && rc-service tailscale start; fi
	say 'Alpine: no systemd; set the operator with tailscale set --operator by hand'
	exit 0
	;;
openwrt:*)
	act opkg update
	act opkg install tailscale # the OpenWrt feed, signed by OpenWrt
	exit 0
	;;
*) die "no Tailscale install for '${ID:-unknown}' here: see https://tailscale.com/download" ;;
esac
command -v tailscaled >/dev/null 2>&1 || [ "$DRY" = 1 ] || die 'the package did not install tailscaled'
setup
say 'done'
