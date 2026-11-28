# Brief RT-WEB-1: the Web UI of the router build (measuring subset, read-only)

Package RT-WEB-1 on `pkg/RT-WEB-1` from int/2 `87ba377` (owner, 2026-11-28: "Implement lightweight web gui to
tplink"; owner's correction the same day: "as in specification"). Written by the implementer with the code, kept
short on the owner's wish. Target: TP-Link TL-WR1043ND v1 (MIPS 24Kc, 32 MB RAM, 8 MB flash, OpenWrt 22.03.7).

## 1. What changed in the plan

The first direction (one static page with inline script and style, a uhttpd CGI in busybox ash, polling, English
only) is **withdrawn**: it contradicts roadmap 4.4A points 1, 4, 5, 6 and 10. A CGI and its tests were written and
then removed; nothing of them is in this branch. What is built instead is the specified UI for the router's
measuring subset, served by `nmbd` itself. The porting plan's fallback for small routers (uhttpd CGI, C tier) was
not needed for any requirement: section 5 gives the measurements that decide it.

**State of U-01** (`pkg/U-01`, `514f1cf`, read only): a brief of 1,220 lines and nothing else; no code, no `web/`
file, no `spec/ui`, no `tools/webbuild`; its branch has no merge base with int/2. Taken from it as design: the file
layout of its 6.1, the page module contract of 4.1.2 (`id`, `topics`, `mount(ctx)`, `update(topic, value)`,
`unmount()`), the address rules of 4.2 (exact match, 404 with the shell, no redirect, `lang` kept), the caching of
4.3.2, the stream of 4.8, the policy of 4.10 and the scanner rules of 6.5 that this subset can break. **Not** taken,
and left to U-01: esbuild and minifying (the files are small enough without), `spec/ui/*.json` (the kind is not
registered in `spec/kinds.json`, a change of F-04: the page table and the budgets are `web/pages.json` and
`web/budgets.json` until then), `tokens.json`, the icon sprite, login and session (S-01), add-on languages and
themes, the headless browser runner, formats from CLDR data.

## 2. Read

| Source | Lines | Taken |
| :--- | :--- | :--- |
| `DEPYTHONIZATION_ROADMAP.md` (Python repository) 4.4A | 157-176, whole | the ten requirements (section 3) |
| the same, 6B.1; 6B.8 points 5-7 | 845-850; 925-927 | AMOLED black only, no theme in a router image; `web/` shared as is, only the server differs |
| `NATIVE_WORK_PLAN.md` rows S-01, U-01, U-02..n; section 7 point 1 | 188-191; 304-309 | API errors: real status codes and one body (`code`, `key`) |
| `ROUTER_PORTING_AND_DEPYTHONIZATION_PLAN.md`, web UI mentions | 10, 197, 280 | every target uses the 4.4A UI with its router budget; "uhttpd CGI" is the C tier's fallback |
| `docs/briefs/U-01.md` at `514f1cf` | 336-560, 639-676, 725-753, 812-954, 981-998 | design named above (the rest skimmed by heading only) |
| `cmd/nmbd/main.go`, `profile_router.go` | whole | modes, constants, wiring |
| `internal/routerd`: `status.go`, `statusprint.go`, `measurestatus.go`, `outagestatus.go`, `speedrun.go`, `resultscli.go`, `outage.go` 399-455, `routerd.go` 60-160, 228-246, 298-336, 386-468 | as given | the record's members and their text forms; the page verbs; start, tick, stop |
| `internal/status/publisher.go`, `subscribe.go` | whole / 1-55 | `Record`, `Subscribe` (the source of the stream) |
| `internal/speedstore`: `page.go`, `memring.go`, `ring.go` 179-211, `row.go` | as given | paging by id, what a row holds |
| `internal/sandbox`: `seccomp_net_linux_mips.go`, `allow_linux_mips.txt` 55-75, `consts_net_linux_mips_test.go` | whole / as given | what the filter allows for a listener |
| `tools/router`: `image-packages.tsv`, `.lock` (names), `files/etc/nmbd/fw4-ports.nft`, `files/etc/init.d/nmbd` 130-145, `fw-render.golden` (input chains), `image-files/etc/uci-defaults/91-nmb-uplink` 1-30, `build.sh` 79-80, 150-161, `ipktool/memsize.go` 49-52 | as given | no uhttpd in the image; 80 and 8080 already dropped off the LAN bridge; `nofile` 64; the size budgets |
| `spec/README.md` rules 1-9; `tools/speccheck/shared.go`; `tools/hermeticcheck/allowed.go` | whole / 1-80 / 1-75 | what may live in `spec/` and `web/`; what a test may do |
| Python `nmb/web/locales` | file list, `ui_core.json` keys | the 11 languages: en, hu, de, fr, uk, es, it, pt, pt_br, ro, zh |

## 3. Requirements trace (roadmap 4.4A)

| Id | Requirement | Here | Test |
| :--- | :--- | :--- | :--- |
| RTWEB-R1 | 4.4A-1: small shell, one module per page, loaded on demand | `web/shell/` (document, `shell.js`), `web/pages/{dashboard,speed,outages}/page.js`; a module and its text bundle are fetched when its address is opened | `ui.test.mjs` "page addresses"; `TestShellForPageAddresses` |
| RTWEB-R2 | 4.4A-2: budgets checked by the build (router: shell with first page 40 KB, whole UI 150 KB, gzip) | `tools/webbuild` fails over `web/budgets.json`; now 10,189 B and 13,043 B | `TestBudgetIsEnforced`, `TestRealSourcesBuildCleanAndDistIsFresh` |
| RTWEB-R3 | 4.4A-3: pre-compressed in the binary, hashed names, long cache, strong ETag, 304, keep-alive, nothing from the internet | `internal/web/ui` (`//go:embed dist`), `lite` `asset`, `file`; `immutable` for a year; `remote_url` rule. Brotli and the unpacked form: parity table | `TestAssets`, `TestKeepAliveAndHead`, `TestEmbeddedSet`, `TestRulesCatchPlantedFaults` |
| RTWEB-R4 | 4.4A-4: one stream, changes only, nothing while no page is open, hidden tab stops, one catch-up; long lists paged on the box | `/api/stream` (SSE); the subscription to the daemon's records exists only while a stream is open; `shell.js` closes it on `visibilitychange` and `pagehide`; `/api/speed/results?limit&before` | `TestStreamSendsChangesOnly`, `TestStreamRefusals`, `TestResultsPaging`, `ui.test.mjs` "a hidden tab" |
| RTWEB-R5 | 4.4A-5: no framework, standard modules, one style sheet on CSS variables, no inline script or style, strict CSP, DOM updated in place | plain ES modules; `web/styles/app.css` (colours only in `:root`); CSP header on every answer; `bind`, `rows` | `TestAssets` (headers), `TestRulesCatchPlantedFaults` (`csp_inline`, `html_sink`, `dyn_code`, `style_write`, `colour_literal`), `ui.test.mjs` "updates are made in place" |
| RTWEB-R6 | 4.4A-6: every text by key, only the current language sent, per module; build fails on a text without a key and a key missing in a language; logic never reads a text; language menu in each language's own name | `web/i18n/<lang>.json` (114 keys, 11 languages), bundles `t.<lang>.<module>.<hash>.json`, one shell document per language | `TestRulesCatchPlantedFaults` (`unkeyed_text`, `key_missing`, `key_unknown`, `parameters_differ`, `text_not_used`, `text_compared`, `key_of_another_module`), `TestShellDocuments`, `TestLang` |
| RTWEB-R7 | 4.4A-7: the API answers from data the daemon already holds; an open UI must not change measuring; CPU under 10 % on this board | the published status record, the outage list, the speed store; no call into the daemon's loop; **CPU not measured** (section 8) | `TestStatusTopics`, `TestWebServesTheDaemonsData`, `TestPanicIsContained`, `TestWebPortFailureDoesNotStopTheDaemon` |
| RTWEB-R8 | 4.4A-8: fast, phone screen, keyboard, contrast | 10 KB for the first screen, reserved value boxes, focus ring, real links; **times not measured** (section 8) | none (device, browser) |
| RTWEB-R9 | 4.4A-9: headless browser test of every page in every language | **not done**: parity table. In its place: node's test runner on a stand-in DOM | `web/test/ui.test.mjs` (7 tests, `tools/webbuild/uitest.sh`) |
| RTWEB-R10 | 4.4A-10: a real address per page (History API), unknown path a not-found page, titles, API under `/api/` | `/`, `/speed`, `/outages`; `pushState`, `popstate`; the server answers the shell for a page path (200) and for any other (404); `page_path` rule keeps pages off `/api` and `/assets` | `TestShellForPageAddresses`, `ui.test.mjs` "page addresses", "an unknown address" |
| RTWEB-R11 | Coordinator: fits the board; LAN only; inside the seccomp and jail model; measuring untouched | section 5, 6 | `TestMemoryOfOpenConnections`, `TestOnlyLANPeers`, `TestHostCheck`, `TestConnectionBoundAndIdleTimer`, sandbox `TestMipsNetSockoptRules` |
| RTWEB-R12 | Honest data: a value not measured is absent; codes are data | `lite/view.go` | `TestViewLeavesOutWhatIsNotKnown`, `TestViewLineSince`, `FuzzBuildView`, `ui.test.mjs` "hostile values" |

## 4. Design

- **`web/`** (shared as is by both code bases): `pages.json` (pages, topics, languages), `budgets.json`,
  `shell/index.html` (template), `shell/shell.js` (texts, formats, addresses, the one stream, header),
  `styles/app.css`, `pages/<id>/page.js`, `i18n/<lang>.json`, `test/`.
- **`tools/webbuild`** (build only, standard library): checks, then writes `internal/web/ui/dist` (gzip level 9,
  no time stamp, content hash in each name, `manifest.json`). `dist` is **committed**, because `go:embed` needs it
  at every build and `tools/router/build.sh` is not this package's; `TestRealSourcesBuildCleanAndDistIsFresh` and
  `webbuild -check` fail on a stale or hand-edited file. After a change of `web/`: `go run ./tools/webbuild`.
- **`internal/web/ui`**: the embedded set; a file's bytes are read from the binary per request (nothing of the
  set stays on the heap); language choice (`?lang`, then `Accept-Language`, then English).
- **`internal/web/lite`**: the server, on a plain listener, **without `net/http`** (the router build links none,
  `tools/router/deps.sh`): GET and HEAD, HTTP/1.1 keep-alive, at most 8 connections of which 4 streams, one
  goroutine per connection, 2 KiB read and write buffers, 15 s idle and 10 s write timers on the daemon's clock.
  Routes: `/assets/*`, `/api/status`, `/api/outages`, `/api/speed/results`, `/api/stream?topics=`; every other
  path is the shell. Topics (`line`, `targets`, `outage`, `speed`, `sys`, `mem`) are made from the status record
  (`view.go`, strict parsers of the record's text members); `mem` at most every 30 s.
- **`internal/routerd/web.go`**: the wiring. The port is tried at the start and every 30 s after a failure; the
  record shows `web`, `web_conns`, `web_streams` and counters. `cmd/nmbd/profile_router.go` opens TCP 8080 with
  `net.ListenTCP` (not `net.Listen`: that links the resolver, +160 KB).
- **Port 8080**, not 80: nmbd holds no capability. Whether the image maps 80 to it is the orchestrator's (section 7).

## 5. Does it fit the board (measured on the PC, cross-built as `tools/router/build.sh` does)

| Figure | int/2 `87ba377` | this branch | Budget |
| :--- | :--- | :--- | :--- |
| nmbd stripped (linux/mips softfloat, `-s -w`) | 5,243,071 B | 5,439,679 B (+196,608) | 5,570,560 |
| nmbd `xz -9e` (what the flash holds) | 1,287,156 B | 1,374,384 B (+87,228) | 1,376,256: **1,872 B left** |
| LOAD segments as memory, sum | 5,230,224 B | 5,463,924 B | 5,832,704 |
| writable LOAD segment | 204,800 B | 205,600 B | 262,144 |
| embedded UI, all 11 languages (`dist`) | - | 44,341 B of files, about 54,700 B with the manifest | - |
| shell with the largest first page / whole UI, one language (gzip) | - | 10,189 B / 13,043 B | 40,000 / 150,000 |
| heap and stacks with all 8 connections open, 4 of them streams (`TestMemoryOfOpenConnections`, the test's client side included) | - | 156,512 B linux/mips under QEMU user mode; 139,720 B amd64 | test bound 262,144 |

Where the 197 KB of the binary go (`go tool nm`, unstripped): the server 43 KB, package `net`'s listen and accept
path 29 KB, type data 15 KB, routerd 9 KB, `ui` 7 KB, `embed` 5 KB, the embedded files 55 KB, the rest line tables.
Two measured choices: `net.Listen` with an address text cost 524 KB (resolver; `ListenTCP` does not), and serving
the unpacked form cost 32 KB of text, 15 KB in the image, which put the build 14.6 KB **over** the xz budget.

**Not measured, and only a device can:** RssAnon of the daemon with the page open, CPU with the dashboard open,
load times. Expected from the figures above: under 0.2 MB of RssAnon with every slot in use, on a daemon that
idles at 2.2 to 2.4 MB with about 8 MB available.

### Parity table (what the router build does not have, and why)

| Requirement | Router build | Measurement or reason | Fallback taken |
| :--- | :--- | :--- | :--- |
| 4.4A-3 Brotli copies | none | browsers ask for `br` over TLS only (U-01 4.3.2) and the router has no TLS; every copy would be flash never served (about 40 KB more for 11 languages) | gzip only |
| 4.4A-3 answer for a client that takes no gzip (U-01 4.3.2: unpacked from the gzip copy) | 406 `gzip_required` | the unpack code is 15 KB of the image and put nmbd 14.6 KB over its xz budget; every browser sends `Accept-Encoding: gzip` | none needed; `curl --compressed` works |
| 4.4A-9 headless browser test in every language | not run | no browser is installed for the gate, and U-01 owns the runner (its 10.4) | node tests on a stand-in DOM; the build checks every key in every language |
| 4.4A-1 "login state" in the shell; S-01 login, sessions | none: the page is open to the LAN, read-only | S-01 is not written; a login needs a password store and constant-time compare that the router build does not link | LAN-only by three locks (section 6); **owner's question 1** |
| 4.4A-4 HTTP/2 | HTTP/1.1 keep-alive | "where the platform has it": no TLS, so no browser would use it | - |
| 6B.1 add-on themes | none | 6B.1 itself: router images keep only the built-in look | - |
| 4.4A-6 formats from locale data | decimal sign and unit patterns per language as text keys; times in UTC, named | CLDR tables are C-06's and would not fit | - |
| MemAvailable of the unit on the dashboard | absent | the daemon does not read it; not shown rather than guessed | daemon RSS only |
| uhttpd CGI (porting plan, C tier) | not used | uhttpd is not in the image (`image-packages.tsv`: removed with LuCI); a CGI would start an nmbd client per request (a Go process) and cannot hold a stream | - |

## 6. Security review (owner's rule; skill `nmb-security-review`)

- **Outside input** is the HTTP request only. Line at most 2,048 B, at most 48 header lines and 8,192 B; path of
  letters, digits and `/.-_`, no `//`, no `..`; nothing is percent-decoded (a `%` is refused); at most 4 query
  parameters of word characters; a body or `Transfer-Encoding` is refused; methods other than GET and HEAD get
  405. No request value reaches a file name (assets and pages are looked up in the manifest's tables by exact
  match), a command (there is none), a header (no redirect is ever sent) or the page. `lang` and `topics` are
  matched against fixed lists; `limit` 1..50; `before` a positive integer.
- **Output**: the pages build the DOM with `createElement` and `textContent` only; the build refuses
  `innerHTML` and its relatives, `eval`, timers, inline script and style, style writes and storage. Every answer
  carries `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; ... frame-ancestors
  'none'; base-uri 'none'; form-action 'none'`, `nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`,
  COOP and CORP. Values of the record are re-parsed and typed; a code that has not a code's form is dropped.
- **Exposure**, three locks: (1) the package's fw4 include `tools/router/files/etc/nmbd/fw4-ports.nft` already
  drops TCP and UDP 80, 5201, 8080 and 8443 from every device but `br-lan`, before any zone rule, in the image and
  under stock OpenWrt alike (`fw-nmbd-ports-*.want`); in the image, zones wan, wwan and mob reject input anyway;
  (2) the server takes only peers with a private, unique-local, link-local or loopback address and closes any
  other without a byte; (3) the `Host` header must be an IP address or `localhost`, so a page of another site
  that points its name at the unit (DNS rebinding) is answered 421 and reads nothing. Not reachable over the
  Wi-Fi or USB uplink: **owner's question 2**.
- **No auth, no state change**: no endpoint changes anything, so there is nothing for CSRF to forge; what a LAN
  host can read is in question 1. Speed rows are cut to id, time, trigger, status, reason code, down, up, ping and
  server name: no client or server address, no box id, no raw engine text.
- **Root boundary**: none crossed. The server runs inside nmbd as user nmb (372) under the same filter and jail; no
  new process, no file is written, no capability is added. uhttpd and a root CGI are not used.
- **Sandbox change (one, named)**: `setsockopt(SOL_SOCKET, SO_REUSEADDR)` is now allowed
  (`seccomp_net_linux_mips.go`). Go sets it on every listening socket and gives up the listen when it is refused.
  **This removes a layer** that SPD-1 round 2 (F4) counted on: until now a fault could not make nmbd listen through
  Go's `Listen`. It is inherent in a daemon that must listen. What is left is in `allow_linux_mips.txt`: no
  capability, the fw4 include, the peer rule, and `listening_sockets` in the record (now 1; more is a fault: a
  rule on that figure is proposed in section 7). No new system call: `socket` (AF_INET and AF_INET6 stream),
  `bind`, `listen`, `accept4`, `getsockname`, the keep-alive and no-delay options were allowed already. No jail
  change; `nofile` 64 holds 8 connections.
- **Resources**: 8 connections, 4 streams, bounded buffers, timers on every read and write, 100 requests per
  connection; over the bound a short 503 with `Retry-After`. A panic in a connection's goroutine ends that
  connection and is counted (`web_panic`); it never ends the daemon. Notices are counters in the record, never a
  log line per request, so a flood cannot fill the log or wake the loop.
- **Known weak point**: `/api/speed/results` reads one slot of the stick's ring per uncached request under the
  store's lock, the same lock a finishing speed test takes to append its row. A LAN host that hammers it delays
  that append, not the probe. Bounded by the 8 connections; a small cache of the newest page is the fix if the
  device run shows it matters.
- **Secrets, time**: none handled; timers use the daemon's monotonic clock.

## 7. Shared files touched, and what is proposed for the orchestrator's files

Touched (each with its reason in the file):
`cmd/nmbd/profile_router.go` (wiring), `cmd/nmbd/main.go` and `docs/cli/nmbd.md` (the `--daemon` text and the
manual say that a port is served), `cmd/nmbd/daemon_source_test.go` (the reviewed imports and names),
`internal/routerd/routerd.go` and `status.go` (five lines of wiring), `internal/routerd/source_test.go` (a comment:
routerd still imports no `net`), `internal/speedstore/page.go` (`LastID`), `internal/sandbox/seccomp_net_linux_mips.go`,
`consts_net_linux_mips_test.go`, `allow_linux_mips.txt` (SO_REUSEADDR), `tools/router/router-only-deps.txt` (the
reviewed list of router-only packages: `embed`, `nmb/internal/web/lite`, `nmb/internal/web/ui`).

Proposed, not done:
1. CHANGELOG, *Added*: "Router build: a read-only Web UI on TCP port 8080 (LAN only): dashboard, speed tests and
   outages, in 11 languages, built to roadmap 4.4A." *Security*: "nmbd's seccomp filter now allows SO_REUSEADDR,
   because nmbd listens on its web port; the firewall include, the LAN-only peer rule and the Host check guard it."
2. Gate: a step `tools/webbuild/uitest.sh` (node; exit 3 without node) and `go run ./tools/webbuild -check`.
3. `tools/router/build.sh` `BUDGET_XZ`: 1,872 B are left; the next package that adds code needs a decision.
4. `tools/hermeticcheck` or the guest steps: `listening_sockets` must be 1 with the web port, and a guest step that
   fetches `/api/status` from the LAN side and is refused from the WAN side.
5. Image: nothing must be added (no uhttpd). Optional: a redirect of port 80 to 8080 on `br-lan` in the fw4
   include, so that `http://<address>/` works.
6. `tools/router/jailprobe/netprobe.go` line 22 still says that the filter refuses SO_REUSEADDR (a comment).
7. `spec/`: no file added. When F-04 registers a `ui` kind, `web/pages.json` and `web/budgets.json` move there and
   the API of section 4 gets its `spec/api` rows and vectors (roadmap 6B.8: the C build must answer the same).

## 8. Open, and what never ran

- **Never ran:** anything on the device or in a QEMU system guest (both forbidden to this package); a browser;
  `tools/router/build.sh` with its test step and `--rootfs`, and the full gate (`build.sh --no-test` ran: section 5's
  figures are its `router-sizes.tsv`); the real seccomp filter with a listening socket (QEMU user mode does
  not enforce it: whether Go's listener needs a call or option the filter refuses is proven only by the first
  start on a mips kernel; a refusal shows as `web: <reason>` in the record and one `web_listen_failed` line, and
  the daemon measures on).
- **To measure on the device:** RssAnon and CPU with the dashboard open (target under 10 %), first screen under
  2 s, the stream over an hour, a restart while a browser is connected (the port must come back).
- **Translations** of the ten languages other than English were written by the implementer and need a reader of
  each language.
- **Not built:** paging of the outage list (the daemon keeps 64 rows), the idle and write timers under a real
  slow client (the idle timer is tested on the fake clock), a cache for the newest results page.

## 9. Questions for the owner

1. The page has no login and shows the unit's measurements to every host on the LAN. Is that wanted until S-01
   exists, or should the web port stay off by default?
2. Should the page also be reachable over the Wi-Fi uplink from private addresses, as ssh is (zone wwan)?
3. Port 8080, or a redirect from 80 in the image?
