#!/bin/bash
# ca-trim.sh (RTHTTPS): writes image-files/etc/nmb/ca.pem, the roots named in ca-roots.txt, taken
# from the ca-bundle .ipk of the pinned OpenWrt release. Every name must match exactly one root.
# Usage: tools/router/ca-trim.sh CA_BUNDLE_IPK. Exit 0 written, 1 a name missing or twice, 2 usage.
set -euo pipefail
HERE=$(cd -- "$(dirname -- "$0")" && pwd)
if [ "$#" -ne 1 ] || [ ! -f "$1" ]; then
	echo 'usage: ca-trim.sh CA_BUNDLE_IPK' >&2
	exit 2
fi
t=$(mktemp -d)
trap 'rm -rf -- "$t"' EXIT
tar -xzf "$1" -C "$t" ./data.tar.gz
tar -xzf "$t/data.tar.gz" -C "$t" ./etc/ssl/certs/ca-certificates.crt
awk -v d="$t" '/BEGIN CERT/ { n++ } n { print > (d "/c" n ".pem") } /END CERT/ { close(d "/c" n ".pem") }' \
	"$t/etc/ssl/certs/ca-certificates.crt"
out=$HERE/image-files/etc/nmb/ca.pem
: >"$t/ca.pem"
while IFS= read -r name; do
	case "$name" in '' | '#'*) continue ;; esac
	hits=0 seen=''
	for c in "$t"/c*.pem; do
		cn=$(openssl x509 -noout -subject -nameopt multiline -in "$c" | sed -n 's/^ *commonName *= //p')
		[ "$cn" = "$name" ] || continue
		# a root signs itself; a cross-signed copy of the same name is not taken
		[ "$(openssl x509 -noout -subject -in "$c")" = "$(openssl x509 -noout -issuer -in "$c" | sed 's/^issuer/subject/')" ] || continue
		fp=$(openssl x509 -noout -fingerprint -sha256 -in "$c")
		# the bundle may hold the same root twice
		[ "$fp" != "$seen" ] || continue
		seen=$fp
		hits=$((hits + 1))
		openssl x509 -in "$c" >>"$t/ca.pem"
	done
	[ "$hits" -eq 1 ] || { echo "ca-trim: '$name' matches $hits roots" >&2; exit 1; }
done <"$HERE/ca-roots.txt"
install -m 0644 -- "$t/ca.pem" "$out"
echo "ca-trim: $(grep -c 'BEGIN CERT' "$out") roots, $(wc -c <"$out") bytes"
