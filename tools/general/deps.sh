#!/usr/bin/env bash
# general:deps of tools/general/build.sh: what the full build of nmbd links of this module
# (package P-10a, verifier finding F5), as tools/router/deps.sh does for the router build.
#   - the module's own packages in the full build are exactly those of full-deps.txt, both
#     ways and the same on amd64, arm64 and arm: a new package that reaches the daemon is a new
#     line there and needs a review; no package from outside the module is linked;
#   - of these packages only the reviewed ones import unsafe or reflect, and none imports C;
#     with unsafe a package could forge the proof of the seccomp filter the daemon body asks for;
#   - no file of these packages carries a go:linkname line, which could reach the unexported
#     daemon body.
# The standard library's packages are not listed: the full build links net/http and TLS, and
# their list differs by architecture and toolchain.
# Usage: tools/general/deps.sh (run from the repository root).   Exit: 0 as reviewed, 1 not.
set -euo pipefail
export LC_ALL=C GOOS=linux CGO_ENABLED=0

readonly FULL_DEPS=tools/general/full-deps.txt
readonly TARGETS='amd64 arm64 arm'
# The same five as in the router build (tools/router/deps.sh says why each is there); the full
# build adds none.
readonly BACKDOOR_IMPORTS='nmb/internal/sandbox unsafe
nmb/internal/speed/iperf3/client unsafe
nmb/internal/statefile reflect
nmb/internal/statefile/kernrand unsafe
nmb/internal/statefile/strictjson reflect'

# own_packages ARCH: the packages of the full build that are not the standard library's.
own_packages() {
	GOARCH=$1 go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./cmd/nmbd | sed '/^$/d' | sort
}

step_deps() {
	local arch got want imports files linked
	want=$(grep -v '^#' -- "$FULL_DEPS" | sort)
	for arch in $TARGETS; do
		got=$(own_packages "$arch")
		if [ "$got" != "$want" ]; then
			printf 'linux/%s: the packages of the full build are not those of %s (< listed, > linked):\n' "$arch" "$FULL_DEPS"
			diff <(printf '%s\n' "$want") <(printf '%s\n' "$got") || true
			return 1
		fi
		if grep -v '^nmb/' <<<"$got"; then
			printf 'linux/%s: the full build links a package from outside the module\n' "$arch"
			return 1
		fi
		imports=$(GOARCH=$arch go list -deps -f '{{if not .Standard}}{{.ImportPath}} {{join .Imports " "}}{{end}}' ./cmd/nmbd |
			awk '{ for (i = 2; i <= NF; i++) if ($i == "unsafe" || $i == "reflect" || $i == "C") print $1, $i }' | sort)
		if [ "$imports" != "$BACKDOOR_IMPORTS" ]; then
			printf 'linux/%s: packages of the full build that import unsafe, reflect or C are not the reviewed ones (< reviewed, > found):\n' "$arch"
			diff <(printf '%s\n' "$BACKDOOR_IMPORTS") <(printf '%s\n' "$imports") || true
			return 1
		fi
		# shellcheck disable=SC2016 # a Go template, not a shell expansion
		files=$(GOARCH=$arch go list -deps -f '{{if not .Standard}}{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{end}}' ./cmd/nmbd | sed '/^$/d')
		linked=$(xargs -d '\n' grep -l 'go:linkname' <<<"$files" || true)
		if [ -n "$linked" ]; then
			printf 'linux/%s: files of the full build with a go:linkname line:\n%s\n' "$arch" "$linked"
			return 1
		fi
		printf 'linux/%s: %s packages of the module as listed; unsafe or reflect only in the reviewed five; no go:linkname in %s files\n' \
			"$arch" "$(wc -l <<<"$got")" "$(wc -l <<<"$files")"
	done
}

step_deps
