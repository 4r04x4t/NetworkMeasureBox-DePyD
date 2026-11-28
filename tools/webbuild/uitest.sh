#!/usr/bin/env bash
# The Web UI's script tests (package RT-WEB-1): the shell and the page modules under node's own
# test runner with a stand-in DOM (web/test/ui.test.mjs). No browser and no network.
# Usage: tools/webbuild/uitest.sh    (from the repository root)
# Exit: 0 passed, 1 a test failed, 3 node is not installed (the tests did not run).
set -euo pipefail
command -v node >/dev/null || { echo 'NOTRUN web/test: node is not installed'; exit 3; }
exec node --test web/test/ui.test.mjs
