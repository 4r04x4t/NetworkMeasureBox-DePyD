#!/usr/bin/env bash
# router:deps of tools/router/build.sh: what the router build of nmbd links (packages RT-1043a,
# RT-1043b1).
#   - the router tag selects its own files of cmd/nmbd (profile_router.go);
#   - the router build links none of the packages the brief keeps out (net/http, TLS);
#   - it links exactly the packages of router-deps.txt, both ways: a new package that reaches
#     the router daemon is a new line there and needs a review (until P-10a the list held only
#     what the router build links beyond the full build; the full build links the daemon body
#     too now, so that difference is empty);
#   - of the module's own packages in it only the reviewed ones import unsafe or reflect, and
#     none carries a go:linkname line (second check of RT-1043b1, finding 1).
# Usage: tools/router/deps.sh (run from the repository root).   Exit: 0 as reviewed, 1 not.
set -euo pipefail
# The target of router:build, whatever the caller's environment says (RT-1043b2a, check m3:
# with the PC's own target the lists would be the PC's, and a file of the mips build unseen).
export GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0

readonly FORBIDDEN_DEPS='^(net/http|crypto/tls|crypto/x509|net/http/.*)$'
# The packages the router build links, one per line (comments with #).
readonly ROUTER_DEPS=tools/router/router-deps.txt
# The module's own packages in the router build that import unsafe or reflect (RT-1043b1, second
# check finding 1): with unsafe a package could forge the proof of the seccomp filter that the
# daemon body asks for (sandbox.Proof), so each such import is reviewed here. sandbox itself
# hands the kernel a pointer; statefile and its strict JSON reader use reflect to decode into
# structs (reflect alone cannot set an unexported field); statefile's kernrand (RT-1043b2a)
# hands getrandom(2) a pointer to the buffer it fills, in one line of getrandom_linux.go, and
# imports nothing of the module. M-04a: the iPerf3 client (M-09a) hands getsockopt(2) the
# address of syscall.TCPInfo and of a 16-byte name buffer, and of the length it writes back, in
# tcpinfo_linux.go only (TCP_INFO, TCP_CONGESTION); it imports nothing of the sandbox. A
# go:linkname line, which could reach the unexported daemon body, is allowed nowhere in these
# packages.
readonly BACKDOOR_IMPORTS='nmb/internal/sandbox unsafe
nmb/internal/speed/iperf3/client unsafe
nmb/internal/statefile reflect
nmb/internal/statefile/kernrand unsafe
nmb/internal/statefile/strictjson reflect'

# step_deps: the router tag selects its own files (profile_router.go), the router build links
# exactly the packages of ROUTER_DEPS (RT-1043b1, P-10a), none of FORBIDDEN_DEPS.
step_deps() {
	local full router files_full files_router bad want
	full=$(go list -deps ./cmd/nmbd | sort)
	router=$(go list -deps -tags router ./cmd/nmbd | sort)
	files_full=$(go list -f '{{join .GoFiles " "}}' ./cmd/nmbd)
	files_router=$(go list -f '{{join .GoFiles " "}}' -tags router ./cmd/nmbd)
	if [ "$files_full" = "$files_router" ]; then
		echo "the router tag selects no file of cmd/nmbd: $files_router"
		return 1
	fi
	case " $files_router " in
	*" profile_router.go "*) ;;
	*) echo "profile_router.go is not in the router build"; return 1 ;;
	esac
	want=$(grep -v '^#' -- "$ROUTER_DEPS" | sort)
	if [ "$router" != "$want" ]; then
		printf 'the packages the router build links are not those of %s (< listed, > linked):\n' "$ROUTER_DEPS"
		diff <(printf '%s\n' "$want") <(printf '%s\n' "$router") || true
		return 1
	fi
	bad=$(grep -E "$FORBIDDEN_DEPS" <<<"$router" || true)
	if [ -n "$bad" ]; then
		printf 'the router build links packages the brief keeps out:\n%s\n' "$bad"
		return 1
	fi
	step_deps_backdoors || return 1
	printf 'files full: %s\nfiles router: %s\n' "$files_full" "$files_router"
	printf 'packages: full %s, router %s (as listed), router only %s; left out by the tag: %s\n' "$(wc -l <<<"$full")" "$(wc -l <<<"$router")" \
		"$(comm -13 <(printf '%s\n' "$full") <(printf '%s\n' "$router") | wc -l)" \
		"$(comm -23 <(printf '%s\n' "$full") <(printf '%s\n' "$router") | tr '\n' ' ')"
}

# step_deps_backdoors: BACKDOOR_IMPORTS against the module's packages of the router build, and
# no go:linkname in their files.
step_deps_backdoors() {
	local got files linked
	got=$(go list -deps -tags router -f '{{if not .Standard}}{{.ImportPath}} {{join .Imports " "}}{{end}}' ./cmd/nmbd |
		awk '{ for (i = 2; i <= NF; i++) if ($i == "unsafe" || $i == "reflect" || $i == "C") print $1, $i }' | sort)
	if [ "$got" != "$BACKDOOR_IMPORTS" ]; then
		printf 'packages of the router build that import unsafe, reflect or C are not the reviewed ones (< reviewed, > found):\n'
		diff <(printf '%s\n' "$BACKDOOR_IMPORTS") <(printf '%s\n' "$got") || true
		return 1
	fi
	# shellcheck disable=SC2016 # a Go template, not a shell expansion
	files=$(go list -deps -tags router -f '{{if not .Standard}}{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{end}}' ./cmd/nmbd | sed '/^$/d')
	linked=$(xargs -d '\n' grep -l 'go:linkname' <<<"$files" || true)
	if [ -n "$linked" ]; then
		printf 'files of the router build with a go:linkname line:\n%s\n' "$linked"
		return 1
	fi
	printf 'unsafe or reflect only in: %s; no go:linkname in %s files\n' "$(tr '\n' ',' <<<"$BACKDOOR_IMPORTS")" "$(wc -l <<<"$files")"
}

step_deps
