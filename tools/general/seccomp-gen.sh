#!/usr/bin/env bash
# Writes the generated allow-list files of internal/sandbox again, for the router (mips) and the
# general build (amd64, arm64, arm), from their committed text files (package P-10a-1). Run it
# from the repository root after an edit of allow_linux_*.txt, reserve_linux_*.txt,
# nosys_linux_*.txt or sysnum_linux_*.txt.   Usage: tools/general/seccomp-gen.sh   Exit: 0 or 1.
set -euo pipefail
for arch in mips amd64 arm64 arm; do
	env -u GOOS -u GOARCH -u GOARM -u GOMIPS go run ./tools/router/seccompgen gen -arch "$arch" -dir internal/sandbox
done
