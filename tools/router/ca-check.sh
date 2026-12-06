#!/bin/bash
# ca-check.sh (RTHTTPS, build-time, needs the network): every exact host of
# image-files/etc/nmb/fetch-hosts verifies against image-files/etc/nmb/ca.pem and nothing else,
# and every root of the file is valid for at least 365 more days. A "*.SUFFIX" line is checked
# through the sample hosts given as arguments (fast.com's targets change per test).
# Usage: tools/router/ca-check.sh [SAMPLE_HOST...]. Exit 0 all verify, 1 one failed.
set -uo pipefail
HERE=$(cd -- "$(dirname -- "$0")" && pwd)
CA=$HERE/image-files/etc/nmb/ca.pem
bad=0
t=$(mktemp -d)
trap 'rm -rf -- "$t"' EXIT
awk -v d="$t" '/BEGIN CERT/ { n++ } n { print > (d "/r" n ".pem") }' "$CA"
for r in "$t"/r*.pem; do
	openssl x509 -checkend $((365 * 86400)) -noout -in "$r" >/dev/null ||
		{ echo "FAIL root expires within a year: $(openssl x509 -noout -subject -in "$r")"; bad=1; }
done
hosts=$(grep -vE '^(#|\*\.|$)' "$HERE/image-files/etc/nmb/fetch-hosts")
for h in $hosts "$@"; do
	if echo | timeout 20 openssl s_client -connect "$h:443" -servername "$h" -verify_hostname "$h" \
		-CAfile "$CA" -no-CApath -no-CAstore -verify_return_error >"$t/out" 2>&1; then
		echo "ok $h: $(openssl x509 -noout -enddate <"$t/out" | cut -d= -f2)"
	else
		echo "FAIL $h does not verify against $CA"
		bad=1
	fi
done
exit "$bad"
