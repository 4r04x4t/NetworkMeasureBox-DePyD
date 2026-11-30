# RT-SPD-2: speed test engines on the router other than iPerf3

Brief of 2026-11-30, analyst step. Base: `int/2` at 76771b8. Target: TP-Link TL-WR1043ND v1 (OpenWrt 22.03,
MIPS 24Kc 400 MHz softfloat, 32 MB RAM with about 5 MB available, nmbd jailed as uid 372 under seccomp, Go soft
memory limit 5 MiB, GOMAXPROCS 1). Owner: "Not just use iperf3 please".

## 0. Summary and recommendation

1. **Three engines work today without TLS and are recommended, in this order:** `cloudflare` (plain HTTP to
   `speed.cloudflare.com`), `librespeed` (plain HTTP to the public LibreSpeed servers that accept it, 8 of 23
   today), `ndt7` (M-Lab, plain WebSocket, the locate service answers on plain HTTP). A fourth, `http` (a
   download and optional upload URL the owner sets), comes almost free on the same client code. All were checked
   against the real services on 2026-11-30 (section 3).
2. **Ookla's legacy TCP protocol works without TLS too** (HI, PING, DOWNLOAD, UPLOAD on port 8080, and a server
   list on plain HTTP), but it is held for an owner decision (Q1): no Ookla document permits a third-party client,
   the Python project removed its own native Ookla fallback for honesty reasons (`test_native_stream_fallback_is_gone`,
   KF-0092), and the owner's decision of 2026-11-10 says a native Ookla engine only "if it works as well and the
   terms allow it". Ookla's own CLI has no MIPS build, so "Ookla" as the Python box has it cannot exist on this router.
3. **fast.com is not possible inside nmbd:** its API is HTTPS only (probe: plain HTTP to `api.fast.com` gets no
   answer, `fast.com` answers 301 to https). RTR needs TLS for its control server as well (not probed; Python source).
4. **A TLS helper program on the stick is not the better answer.** It would add a second TLS process (the bot is
   the first) at the moment memory is shortest, and TLS on a 400 MHz CPU without AES instructions would make
   every result a CPU measurement. Every control plane the three recommended engines need answers on plain HTTP
   today, so the helper would buy only fast.com and RTR. Kept as a fallback if a service closes plain HTTP (section 4.9).
5. **Memory safety comes first and is its own small package, `FIX-oom`, to be done before this one:** an
   admission step in the runner that reads `MemAvailable` before every engine run, reduces the streams or caps
   the receive buffer, or refuses with a reason code. It covers iPerf3 at once (section 5). The engines of this
   package add: fixed read buffers, no body ever held, at most 2 streams on the router by default.
6. **Size:** a probe of the shared client code (HTTP/1.1 reader with chunked bodies, WebSocket frames, own
   SHA-1, Ookla commands, the guard) costs 4,444 B of xz in nmbd. Estimate for the package: 20 to 30 KB of xz.
   It fits the xz budget after RT-WEB-2 and RT-EXP-1 only if they stay at the low end; `BUDGET_STRIPPED` must rise again
   (section 8). Two traps measured: `crypto/sha1` brings the 32 MiB zero-filled array back, and the standard
   `net.Dialer.DialContext` costs 53 KB of xz (the Go resolver); both are forbidden here.

## 1. Reading table

| Source | Range read | Taken from it |
|---|---|---|
| Task text of the orchestrator (2026-11-30) | whole | scope, hard facts (no TLS in nmbd, budgets, the OOM of 2026-11-30), required contents |
| `nmb/speed/ookla.py` @ad3758c | 1-558, whole | S2-P1..P4 (Ookla is the official CLI only; result fields; bufferbloat grades) |
| `nmb/speed/cloudflare.py` | 1-500, whole | Cloudflare method: 4 streams, 8 s, 2 s warm-up, 5 handshakes, impossible-result check, 429 |
| `nmb/speed/fastcom.py` | 1-473, whole | fast.com method; API on HTTPS, transfers on plain HTTP |
| `nmb/speed/runner.py` | 1-520 whole; 520-1343 by search (selection 800-822, 1196-1262; row insert; CLI 1302-1340) | engine selection, mixed run, per-engine intervals, row columns |
| `nmb/speed/anti_ban.py` | 1-200 of 295 | refusal pause: 30 min doubling to 4 h, kept across restarts (KF-0093) |
| `nmb/speed/data_budget.py` | 1-47, whole | daily limit by link counters |
| `nmb/config.py` | 625-646, 1025-1037, 1407-1418 | keys `automated_engine`, `mixed_engines`, `*_interval_min`, `ookla_terms_accepted` |
| Python tests | test names only: `test_cloudflare_engine`, `test_fastcom`, `test_ookla_honesty`, `test_mixed_engines`, `test_engine_errors` | which behaviours a fix pinned |
| `KNOWN_PYTHON_FAULTS.md` | entries found by search: KF-0028, 0072, 0092, 0093, 0094, 0095, 0126, 0225 and the "not measured is NULL" entry near 613 | section 2.3 |
| `internal/speed/speed.go`, `reason.go` | whole | `Engine`, `Request`, `Plan`, `Result`, reasons |
| `internal/speed/runner/` `runner.go`, `plan.go`, `job.go`, `server.go`, `row.go`; `schedule.go` 361-393 | whole / as given | one engine per runner today, `engineCode` constant, `Result.Refused` is not consumed |
| `internal/speed/iperf3/` `engine.go`, `plan.go`, `window.go` | whole | `RouterLimits`, receive-buffer mechanism of FIX-rcvbuf |
| `internal/config/speedconf/` `types.go`, `fields.go`, `keys.go` | whole | how a key is added (generated subset of `spec/config/keys.json`) |
| `internal/speedstore/row.go` | whole | the columns an engine may fill |
| `spec/config/keys.json` | rows `speedtest.automated_engine`, `speedtest.mixed_engines` | allowed lists that must grow (Blocked B1) |
| `cmd/nmbd/profile_router.go` | 320-345 | engine wiring, `tcp_rmem` read inside the jail |
| `tools/router/build.sh` 60-161, `deps.sh` 1-60, `files/etc/sysctl.d/90-nmb-rmem.conf`, `files/etc/init.d/nmbd` 130-145 | as given | budgets, forbidden packages, the 524,288 B ceiling, procd limits |
| `docs/briefs/RT-BOT-1.md` | section 4 (138-215) and lines found by search | TLS measurements, the helper pattern |
| `docs/briefs/RT-WEB-2.md` 205-216, `RT-EXP-1.md` 415-432 | as given | the file grows in 64 KiB steps; xz room they take |
| `WORK_STATUS.md` (main) | lines found by search for memory and OOM (1237-1336) | device memory figures, FIX-rcvbuf history |
| Outside sources | section 10 | protocols and terms |

**Not read (reading gaps, stated so the orchestrator can weigh the brief):** `docs/NATIVE_WORK_PLAN.md` has no
row for RT-SPD-2 and its section 2.2 was not read for this brief; the roadmap sections the skill lists (Generic
First, Quality Bar, Phase 0, 6B.5, 6B.7, porting plan 7D) were read only through search hits; `docs/TESTING.md`
rows; the bodies of the Python tests; `nmb/speed/rtr.py`, `iperf.py`, `scheduler.py`, `data_cap.py`; F-04b's
text itself (its engine list is known through `keys.json` and `M-09.md` 753); the requirements register (no id
of it is traced below, the ids are this brief's own); the kernel log of the OOM of 2026-11-30 (not on the PC).

## 2. Python parity

### 2.1 Engines

| Python engine | How Python does it | On the router | Why |
|---|---|---|---|
| `ookla` | Ookla's official CLI binary (`--format=json`), auto-downloaded with a checksum; runs only after the owner accepted Ookla's terms; at most hourly; refusal pause | **left out** (Q1 for a legacy-protocol engine under another name) | no MIPS build of the CLI; its list API and config are HTTPS; terms |
| `cloudflare` | own client, HTTPS, `/__down?bytes=`, `/__up`, 4 streams, 8 s with 2 s warm-up, idle latency from 5 TCP handshakes, loaded latency, bufferbloat grade, colo and client address from headers | **kept**, over plain HTTP, 1 or 2 streams, no loaded latency in the first step | probe 3.1; loaded latency needs a further connection during the transfer (memory) |
| `fastcom` | token and target list from `api.fast.com` over HTTPS, then 16 plain-HTTP streams to Netflix servers, 15 s | **left out** | the API is HTTPS only (probe 3.6); 16 streams cannot be admitted in 5 MB |
| `rtr` | RMBT client (C helper) with a TLS control server | **left out** | TLS; a separate program; not examined further here |
| `iperf3` | external `iperf3` | exists natively (M-09a) | gets the memory guard (section 5) |
| none | Python has no LibreSpeed, no NDT7 and no plain URL engine | **new:** `librespeed`, `ndt7`, `http` | these are what works without TLS; each stored under its own engine code, never as another engine (KF-0092) |

### 2.2 Selection, schedule, fields

| Behaviour | Python (source) | Router |
|---|---|---|
| Which engine a scheduled run uses | `[speedtest] automated_engine`: one engine or `all` (`config.py` 628) | same key; the allowed list grows (B1) |
| Mixed run | `all` runs every engine ticked in `mixed_engines`, one after the other, each its own row with a shared `cycle_ts` (`runner.py` 1198-1262) | same, plus a bound on engines per cycle (section 6.2): running four engines back to back is too much data and memory time here |
| Rotation | none: every due engine runs in every cycle | **new:** with the bound at 1, the engines take turns (round robin over the due ones) |
| Per-engine interval | `<engine>_interval_min`, counted from `cycle_ts`, 30 s slack (`runner.py` 806-819) | same rule, new keys for the new engines; `ndt7` has a floor of 360 min (M-Lab's 4 a day) |
| Person's run | `--engine`, default `automated_engine`; `all` runs every engine regardless of ticks | same (section 6.3) |
| No stand-in | a failed or paused engine is never replaced by another under its name (KF-0092, KF-0225) | same; S2-R12 |
| Refusal (HTTP 429) | Ookla only: pause 30 min doubling to 4 h, kept across restarts (KF-0093); Cloudflare 429 ends the stream | every HTTP engine: a 429 is a refusal, pause per engine, kept across restarts; S2-R13 |
| Row fields filled | `down_bps`, `up_bps`, `ping_us`, `jitter_us`, `loss_pct` (NULL when not measured), `server_*`, `client_ip*`, `colo`, loaded latency, bufferbloat, `raw_json` | section 6.4; what is not measured is NULL (the fault near line 613), no bufferbloat grade without a loaded sample (KF-0126) |
| Server place | Cloudflare: "Cloudflare <colo>", never the client's city (KF-0126) | same |
| Impossible result | rate above the link speed by 5 % is discarded (KF-0072) | `impossible_result`, as iPerf3 does |

### 2.3 Python does X, correct is Y

- Python's Cloudflare client sends a browser's `User-Agent`, `Origin`, `Referer` and `Sec-Fetch-*` headers "to
  avoid Cloudflare WAF 429" (`cloudflare.py` 180-188). Correct: the engine names itself (`NetworkMeasureBox/<version>`)
  and treats a 429 as a refusal; it does not pose as a browser (external-docs rule: do not work around a limit).
  The probe got 200 with a plain own agent and no `Origin`.
- Python's Cloudflare result is `error` when either direction is missing but keeps the other value in the row
  (`cloudflare.py` 477-479). Correct here: `partial` with the measured direction kept, as M-09a does.
- Python's fast.com fallback token is a constant taken from the site's script. Not carried over (engine left out).

## 3. Probes of 2026-11-30 (from the development PC, own agent `nmb-probe/0`, under 2 MB in total)

No address of the PC or of its line is written here; the answers named it and those parts are left out.

### 3.1 Cloudflare, plain HTTP

- `GET http://speed.cloudflare.com/__down?bytes=1000`: 200, `Content-Length: 1000`, no redirect; headers
  `cf-meta-ip`, `cf-meta-colo`, `cf-meta-request-time`, `asn`. `bytes=200000`: 200, 200,000 B, fixed length (no chunks).
- `POST http://speed.cloudflare.com/__up` with 20,000 B: 200, empty body, `cf-meta-upload-bytes: 20000`.
- `GET http://speed.cloudflare.com/cdn-cgi/trace`: 200, `visit_scheme=http`, `tls=off`, `colo=`.
- So: no redirect to https today. This is not a documented public API (Q5).

### 3.2 LibreSpeed, plain HTTP

- Server list: `GET http://librespeed.org/backend-servers/servers.php`: 200 over plain HTTP, JSON array of 23
  objects (6,407 B): `name`, `server` (all written as `https://...`), `id`, `dlURL`, `ulURL`, `pingURL`,
  `getIpURL`, `sponsorName`, `sponsorURL`.
- `GET <server as http>/<pingURL>` on all 23: **200 on 8** (Clouvider Amsterdam, Atlanta, Frankfurt, London,
  Los Angeles; SOX Belgrade; CESNET Prague; Turris Prague), 301 or 308 to https on 12, no answer on 2, 404 on 1.
- On four of the eight: `GET garbage.php?ckSize=1`: 200, `application/octet-stream`, **`Transfer-Encoding:
  chunked`** on all four (chunk sizes 0xec0, 0x1ec0, 0x100000), so the client must read chunked bodies;
  `POST empty.php` with 20,000 B: 200, empty; `getIP.php?isp=false`: 200, JSON `{"processedString":..,"rawIspInfo":..}`.
- The official `librespeed-cli` uses plain HTTP by default ("will use `http` by default, or `https` when the
  `--secure` option is enabled", its README), so plain HTTP is an intended way in.

### 3.3 M-Lab NDT7, plain WebSocket

- `GET http://locate.measurementlab.net/v2/nearest/ndt/ndt7`: 200 over plain HTTP, JSON `results[]` (4 sites) with
  `machine`, `hostname`, `location{city,country}`, `urls` holding four entries, among them
  `ws:///ndt/v7/download` and `ws:///ndt/v7/upload`, each a full `ws://<host>/ndt/v7/...?access_token=<326
  bytes>&index=..&locate_version=v2&metro_rank=..`.
- `ws://` download on port 80 with `Sec-WebSocket-Protocol: net.measurementlab.ndt.v7`: `101 Switching
  Protocols`, the protocol echoed; then binary frames, unmasked, of 8,192 B (16), 16,384 B (8), 32,768 B (8),
  65,536 B (2) in the first 655,360 B; closed by the probe after that.
- Disagreement of sources: the ndt7 specification v0.11.0 says "The client connects to the server using HTTPS";
  the locate service hands out `ws://` URLs and the server accepts them (seen). The locate documentation shows
  both forms. Decision: use what locate returns; if the `ws:///` keys disappear the engine reports `tls_required`.
- NDT5: TCP ports 3001 and 3010 are open on the same host (connect only, protocol not exercised). Not proposed:
  M-Lab's current client path is ndt7, and ndt7 already works.

### 3.4 Ookla, legacy protocol on port 8080

- Server list: `http://www.speedtest.net/api/js/servers?...` answers **301 to https**.
  `http://www.speedtest.net/speedtest-servers-static.php` and `http://c.speedtest.net/speedtest-servers-static.php`
  answer **200 over plain HTTP**: XML, 10 `<server url= lat= lon= name= country= cc= sponsor= id= host=>` rows,
  about 2.2 KB, `Cache-Control: max-age=10800`. The two hosts returned different sets (one came from a shared
  cache with `Age: 3140`), so the list may be another visitor's region, not the box's.
  `http://www.speedtest.net/speedtest-config.php`: 200 over plain HTTP (client place, provider, `ignoreids`).
- TCP on three servers of the list: `HI` -> `HELLO 2.11 (2.11.7) 2026-10-26.2035.bc130b4`; `PING 123` -> `PONG
  <ms time>`; `GETIP` -> `YOURIP <address>`; `CAPABILITIES` -> `CAPABILITIES SERVER_HOST_AUTH UPLOAD_STATS`;
  `DOWNLOAD 5000` -> exactly 5,000 B starting with `DOWNLOAD ` and ending with a newline; `UPLOAD 3000 0` with
  the command line counted in the 3,000 B -> `OK 3000 <ms time>`; an unknown command -> `ERROR`.
- HTTP on port 8080 (`/download?size=`, `/upload`, `/hello`): **200 on two servers, 307 to
  `https://server-<n>.prod.hosts.ooklaserver.net:8080/...` on two others**. So only the TCP form is dependable
  without TLS.
- Terms (speedtest.net terms of use, read 2026-11-30): "you may not ... (ii) use any robot, spider, site search
  and/or retrieval application, or other device to crawl, scrape, ... gather, extract, retrieve or index any
  portion of the Services", and (iii)(b) forbids using content of the Services "in connection with the
  development or operation of any software program"; content is for "personal, noncommercial use"; "Businesses,
  organizations or other legal entities ... are not permitted to use the Services". The terms name no
  third-party client and grant none. Fetching the server list with a program falls under (ii) on a plain
  reading. **Honest risk statement:** a native client of this protocol is unlicensed use that Ookla tolerates in
  open-source tools today and can block per address at any time; a result from it must not be called an Ookla
  or Speedtest result and has no result page; Ookla blocks the public IP, not the box (roadmap 690).

### 3.5 Generic URL

No probe needed: it is the Cloudflare client with the owner's URL. The LibreSpeed and Cloudflare probes show the
two body forms it must read (fixed length, chunked).

### 3.6 fast.com

`http://fast.com/`: 301 to `https://fast.com/`. `http://api.fast.com/netflix/speedtest/v2?https=false&...`: no
answer in 12 s on port 80. The transfers themselves are plain HTTP (Python source), but the token and the target
list are not reachable without TLS.

## 4. Behaviour and design

### 4.1 Packages

```
internal/speed/memguard     pure admission: MemAvailable, ceilings, asked streams -> granted streams, buffer cap, reason   (FIX-oom)
internal/speed/plainhttp    HTTP/1.1 over a given net.Conn: request writer, bounded header reader, fixed and chunked body reader, WebSocket handshake and frames, own SHA-1 (handshake check only)
internal/speed/xfer         the timed transfer: N streams, warm-up, window, byte meter, budget stop, handshake latency; one implementation for every HTTP engine
internal/speed/cloudflare   engine "cloudflare"
internal/speed/librespeed   engine "librespeed" (built-in server table, owner's servers)
internal/speed/ndt7         engine "ndt7" (locate, download, upload)
internal/speed/httpurl      engine "http"
```

Each engine implements `speed.Engine` as it is (F-04/M-09 section 6): nothing is invented in the interface
except the two members under Blocked B2. No `net/http`, no `crypto/*`, no `net.Dialer` of the standard library:
every connection comes from `Request.Dial` (the bound dialer the runner already hands to iPerf3).

### 4.2 The plain HTTP client (`plainhttp`)

- Request: one write of at most 1 KiB: request line, `Host`, `User-Agent: NetworkMeasureBox/<version>`,
  `Accept: */*`, `Connection`, and for an upload `Content-Type: application/octet-stream` and `Content-Length`.
  Path and query are built from checked parts; a CR, LF or space in any part refuses the plan before a connection.
- Response head: status line at most 256 B, each header line at most 2,048 B, at most 64 lines and 8 KiB in
  all, read through one 4 KiB `bufio.Reader` per connection; longer is `protocol_error`. Only these headers are
  looked at: `Content-Length` (digits only, below 2^63), `Transfer-Encoding` (only `chunked`; anything else is
  `protocol_error`), `Location` (to classify a redirect, never to follow it), `Retry-After` (digits only, capped
  at 4 h), `Upgrade` and `Sec-WebSocket-Accept`, `Sec-WebSocket-Protocol`, and Cloudflare's three `cf-meta-*`.
  Both `Content-Length` and `Transfer-Encoding` present: `protocol_error` (request smuggling form).
- Body: never stored. A caller-owned fixed buffer (16 KiB on the router) is filled and counted; chunked bodies
  are read chunk by chunk (size line at most 32 B, hex, chunk at most 2^31), fixed bodies by length; a body
  without either is read until close and counted, and ends at the test's deadline like every other.
- **Redirects: none is followed, ever.** 3xx with an `https:` `Location` is `tls_required`; any other 3xx is
  `redirect_refused`. The server is then left out for the rest of the job (LibreSpeed) and the row says so.
- Status 429 or 503 with `Retry-After`: `speed.Refused` (service = the engine's code and host) for the pause of
  S2-R13. Other 4xx/5xx: `server_error`.
- WebSocket (RFC 6455, client side only): the 16-byte key from the injected kernel random source (`kernrand`,
  as iPerf3's cookie), base64; the answer must be `101` with the right `Sec-WebSocket-Accept` and the asked
  subprotocol, else `protocol_error`. The accept value needs SHA-1: **own 40-line SHA-1**, used for this
  equality check only and tested against the FIPS 180-4 vectors, because `crypto/sha1` in nmbd brings back the
  32 MiB array (measured, section 8). Frames from the server: unmasked binary and text, length forms 7/16/64
  bit, at most 2^24 B per frame (the ndt7 limit), payload streamed through the fixed buffer, never assembled;
  a masked frame, a reserved bit, a fragment sequence error or a longer frame is `protocol_error`. Text frames
  (measurements) are read into a 4 KiB buffer; a longer one is skipped and counted. Ping is answered with pong;
  close ends the test. Frames to the server are masked (the standard requires it); see 4.6 for the cost.

### 4.3 The timed transfer (`xfer`), one method for all HTTP engines

- Latency first: 5 TCP connects to the server, 80 ms apart (Python `cloudflare.py` 240-258): `ping_us` is their
  median, `jitter_us` the mean of the absolute differences and only with two samples or more (KF-0126); a failed
  connect is no sample; no sample: both NULL and the test goes on.
- Download, then upload (never both at once): `streams` connections are opened first, then all start together.
  The window is `duration` seconds of which the first `warmup` seconds are not counted (router defaults 8 s and
  2 s, Python's Cloudflare values; limits 4 to 15 s, warm-up 1 to 3 s). Rate = bytes inside the window times 8
  over (duration minus warm-up).
- A download stream asks for one large body (engine-specific size) and asks again on the same connection when
  it ends before the deadline. At the deadline the connection is closed; nothing is drained.
- An upload stream sends one request with a `Content-Length` sized for the whole window at the link's speed
  (capped per engine) from one shared 16 KiB zero-or-random block; at the deadline the connection is closed
  without reading an answer. Bytes are counted when `Write` returns, which runs ahead of the wire by the socket
  send buffer; the result therefore subtracts what is still unsent at the window's end where `TCP_INFO`
  gives it (`tcpi_notsent_bytes`, the reader M-09a already has), else the record says `upload_counts_buffered`.
- A stream that fails inside the window reconnects once after 200 ms (Python's rule); a second failure ends
  that stream; no stream left: the direction is not measured (`stream_failed`).
- Budget: every counted byte also goes to `Request.Meter`; the run stops when the sum reaches `Budget.MaxBytes`
  (`data_budget_reached`, as M-09a). `Budget.Decided` false refuses before any connection.
- Result checks: no byte in a window is `no_data`; a rate above the link speed by more than 5 % is
  `impossible_result` (KF-0072); one direction measured and the other not is `partial`.
- CPU: the process CPU time over the run as M-09a records it (`cpu_limited`); on this CPU that flag is expected
  to be set at rates near 30 Mbit/s and the row must show it.

### 4.4 Engine `cloudflare`

Host fixed in the code: `speed.cloudflare.com`, port 80, resolved once by the runner. Download
`GET /__down?bytes=25000000`, upload `POST /__up`. `colo` from `cf-meta-colo` (3 letters, upper case, else
NULL), `server_name` "Cloudflare", `server_location` "Cloudflare <colo>", `server_host` the host,
`client_ip`/`client_ipv6` from `cf-meta-ip` only when it parses as a public address, `client_ip_source`
`engine`. The record (`raw_json`) says `"transport":"http"`. No loaded latency, no bufferbloat grade (NULL).

### 4.5 Engine `librespeed`

- Servers: a built-in table of the public servers seen to accept plain HTTP (the eight of 3.2: name, host, base
  path, the four relative URLs), plus `[speedtest] librespeed_servers` (owner's own, `host[:port]/path` items,
  at most 8). `[speedtest] librespeed_server` picks one by host; empty means "nearest": one `GET pingURL` to
  each of at most 5 candidates (the owner's first), the lowest connect time wins, a redirecting or failing one
  drops out. The table goes stale by nature: a server that redirects is reported in the row
  (`tls_required`) and the next one is used. Refreshing the table from `servers.php` at run time is not in the
  first step (Q4).
- Download `GET <dlURL>?ckSize=100&r=<random>` (100 chunks of 1 MiB; the body is chunked), upload `POST
  <ulURL>?r=<random>`, latency as 4.3. No telemetry is ever posted (the official client's result upload is not
  implemented), no `getIP` call in the first step (the address is the owner's data; Cloudflare's header and the
  existing lookup cover it).
- `server_name` and `server_location` from the table, `server_host` the host.

### 4.6 Engine `ndt7`

- Consent gate: runs only with `[speedtest] ndt7_terms_accepted = true` (Q2). M-Lab publishes every test with
  the client's IP address, forever ("Your test data is made public", "retained indefinitely and published
  publicly", privacy policy v4). Not accepted: the engine is skipped, no row, nothing stands in (the Ookla rule, KF-0028).
- Frequency: M-Lab's policy: "Automated software or hardware clients should not run more than 4 tests per day",
  "test times should be randomized". The spec's rule for non-interactive clients: waits drawn from an
  exponential distribution with a mean of 21,600 s, clamped to 2,160 s .. 54,000 s. The schedule of this engine
  uses that draw (seeded from the kernel random source) on top of `ndt7_interval_min` (floor 360).
- Locate: `GET http://locate.measurementlab.net/v2/nearest/ndt/ndt7` on port 80, body at most 16 KiB, read by a
  small streaming JSON reader that keeps only, for the first 4 results, `hostname`, `location.city`,
  `location.country` and the two `ws:///` URLs. Each URL must be `ws://`, its host must equal the result's
  `hostname` and end in `.measurement-lab.org`, its path must be the fixed one, its query at most 1,024 B of
  URL-safe characters; otherwise the result is dropped. Status 204 (no capacity): a scheduled run is skipped
  until its next draw; a person's run reports `server_busy`. The URLs are passed to the server unchanged
  ("clients should not remove any existing parameters"), with `client_name=networkmeasurebox` and
  `client_version` appended. The access token is not written to the row, the record or a log.
- Download: one connection (ndt7 is single-stream by design, which suits this router), read until the server
  closes or 13 s (the spec's bound); bytes counted at the application level, rate over the window after a 1 s
  warm-up. The last server text message's `TCPInfo` (`MinRTT`, `BytesRetrans`, `BytesAcked`) goes into the
  record and `retransmits` is derived only if the fields are present; `ping_us` is the engine's own connect
  median as in 4.3 (the server's `MinRTT` stays in the record, labelled as the server's).
- Upload: binary frames of 8 KiB from one fixed block for 10 s, then a close frame. Masking: the standard asks
  for a fresh random mask per frame; this engine masks each frame with a key from a small non-cryptographic
  generator seeded once from the kernel source and XORs through the 16 KiB buffer. That is a deliberate
  deviation in strength (the mask protects proxies from crafted payloads; the payload here is the engine's own
  constant block) and it costs CPU on this router, which the `cpu_limited` flag records. Rate from the bytes
  the socket took, corrected as in 4.3; the server's own counters from its text messages go into the record.
- `server_name` "M-Lab NDT7", `server_host` the hostname, `server_location` "city, country" of the locate result.

### 4.7 Engine `http` (owner's URL)

`[speedtest] http_download_url` and optional `http_upload_url`: `http://host[:port]/path[?query]`, parsed by
the config reader into host, port, path (scheme other than `http` refuses the value with a code; no userinfo; at
most 512 B). Download `GET`, upload `POST`. Port restricted to 80, 8080 and 1024-65535 (no talking to SMTP or
other services on low ports). Private and link-local targets are allowed (an owner's own server on the LAN is a
normal use) and are then marked `client_ip_source = local` semantics as iPerf3 does for a LAN server; the web
page cannot be used to probe ports beyond what the owner himself may set (the key is a setting behind the login).

### 4.8 Ookla legacy protocol (only if Q1 is answered yes)

Engine code `ooklatcp` (never `ookla`), `server_name` "<sponsor> (Ookla server, own client)". Servers: owner's
`host:port` list only (Q1b: or the plain-HTTP static list fetched by root outside the jail, which the terms
argue against). `HI`, 5 x `PING`, `DOWNLOAD <n>` in a loop on N connections reading through the fixed buffer,
`UPLOAD <n> 0` with the fixed block. About 4 KB of xz on top of the shared code. Not in the first step.

### 4.9 The TLS helper, judged

A program like `nmb-bot` (own uid, `GOFIPS140=certified`, own memory limit) that runs HTTPS engines for nmbd:

| Point | Finding |
|---|---|
| Memory | a TLS client process is 1.0 to 2.0 MB of RssAnon by RT-BOT-1's estimate, at the moment the kernel also needs the socket buffers; with the bot present it would be the third Go process on about 5 MB |
| CPU | TLS without AES instructions on a 400 MHz softfloat CPU: every result would be the CPU's limit, not the line's (on a Pi 4 Python measured 77-88 % CPU for TLS at 910 Mbit/s, `fastcom.py` 49-52). Not measured on the router |
| What it buys | fast.com (needs 16 streams, not admissible here anyway), RTR, Cloudflare over https, Ookla's list API. None of the three recommended engines needs it today |
| Cost | a second program to build, sandbox, package and keep on the stick; a new IPC verb pair; about 1.3 MB of xz on the stick |

Decision proposed: **not now.** If Cloudflare, librespeed.org or M-Lab's locate closes plain HTTP, the engine
reports `tls_required`, the other engines keep measuring, and the helper is reconsidered for the control plane
only (fetching a list or a token), never for the transfer.

## 5. Memory safety (`FIX-oom`, to be done first; these engines depend on it)

Facts: on 2026-11-30 a 4-stream 10 s iPerf3 test on the device triggered the kernel's global OOM killer, and a
2-stream test was followed by one too; `tcp_rmem` max is 524,288 B per socket by the package's own sysctl file;
`MemAvailable` is about 5 MB. The cause is **not established** from here (the kernel log was not available to
this brief): candidates are the receive buffers (up to 2 MiB for 4 streams, more with skb overhead), the
program's own pages when it runs from the stick (file pages the kernel must keep or re-read), and atomic
allocations in softirq under a low watermark. The guard below bounds the first; the device run M1 must show
whether it is enough. An earlier device note ("MemAvailable 4,764 kB afterwards" for 2 streams, 2026-11-28)
shows the margin was already thin.

### 5.1 The guard (`internal/speed/memguard`, pure, no I/O)

```
Admit(facts Facts, ask Ask, lim Limits) Verdict
Facts{ MemAvailableKnown bool; MemAvailable int64; RecvCeiling, SendCeiling int }   // /proc/meminfo, tcp_rmem max, tcp_wmem max
Ask{ Streams int; Down, Up bool; HeapPerStream int }
Limits{ Floor int64; MinRecvBuf int; Enabled bool }
Verdict{ Streams int; RecvBuf int /*0 = autotune*/; Reason speed.Reason; Reduced bool }
```

- Cost of n streams = n x (max(RecvCeiling if Down, SendCeiling if Up) + HeapPerStream). Down and up never run
  at once, so the larger one counts.
- Grant the largest n <= asked with `MemAvailable - cost(n) >= Floor`.
- If not even one stream fits at the full ceiling: grant 1 stream with `RecvBuf = MinRecvBuf` (a fixed
  `SO_RCVBUF`, the FIX-rcvbuf round-1 mechanism the iPerf3 client still has) when `MemAvailable - (2 x
  MinRecvBuf + HeapPerStream) >= Floor`; the row then carries the existing `window_limited` reading.
- Else refuse: `memory_low` (new reason code), a skipped row, no connection opened.
- `MemAvailable` not readable or not parseable on a profile where the guard is enabled: refuse with
  `memory_unknown` (fail closed). Ceilings not readable: the shipped 524,288 B is assumed for both.
- A reduction is recorded: `streams_asked`, `streams_granted`, `mem_available_kb`, `recv_ceiling`, `floor_kb`
  in the row's runner record, and `reason_code` stays empty (the run is valid, with fewer streams).
- Router limits proposed as a start, **to be confirmed on the device (M1) before more than one stream is ever
  admitted**: `Floor` 4,096 kB, `MinRecvBuf` 65,536 B, `HeapPerStream` 65,536 B. With 5,000 kB available this
  admits 1 stream at the full ceiling and refuses a second; with 4,600 kB it admits 1 stream with the capped
  buffer; below about 4,300 kB it refuses. On the PC and Pi profiles the guard is off (`Enabled` false).

### 5.2 Where it sits

In the runner, after the data-cap admission and before `runEngine` (`server.go` `runServer`), for every engine:
the runner reads the three files (inside the jail `/proc` is readable: `tcp_rmem` is read there today; **to
verify on the device that `/proc/meminfo` is too**, else the facts come through `routerd`), calls `Admit`,
lowers `plan.Streams` and sets `plan.RecvBuf` (B2). iPerf3 honours `Plan.RecvBuf` through its existing
`SockBuf` path; the engines of this package set `SO_RCVBUF` the same way.

### 5.3 What every engine of this package must hold (beyond the guard)

- Per stream: one 16 KiB transfer buffer, one 4 KiB `bufio.Reader`, one goroutine; allocated once per run,
  before the window. No `append` on a path that sees server bytes. No body, frame or list is ever held whole.
- Router plan limits: at most 2 streams (default 1 for `ndt7` by design, 2 asked for the others and cut by the
  guard), duration at most 15 s.
- The locate answer (16 KiB) and the response head (8 KiB) are the only server-sized inputs, both capped.
- After a run: `debug.FreeOSMemory` is not called (it would stall the pinger's one P); the buffers are small
  enough for the 5 MiB soft limit to handle.

### 5.4 Other levers for FIX-oom to weigh (not decided here)

Lower the shipped `tcp_rmem` ceiling (262,144 B halves the worst case; FIX-rcvbuf measured 512 KiB against 128
KiB only at 150 ms RTT); set `tcp_wmem` max in the same file (unknown value on the device today, the upload
side of the guard reads it); `net.ipv4.tcp_mem` as a global bound; `RouterLimits.MaxStreams` from 4 to 2 until
M1 is done. Each is a settings change on the owner's router (standing permission, backup first).

## 6. Configuration, selection, result

### 6.1 Keys (all in `[speedtest]`; new rows of `spec/config/keys.json`, B1)

| Key | Type, default | Meaning |
|---|---|---|
| `automated_engine` (exists) | enum; allowed list gains `librespeed`, `ndt7`, `http` | the scheduled engine, or `all` |
| `mixed_engines` (exists) | list; allowed list gains the three; `maxitems` 8; router default `cloudflare,librespeed,iperf3` | engines of a scheduled `all` run, in this order |
| `mixed_per_cycle` (new) | int 0..8, default 1 on the router profile, 0 elsewhere | how many due engines one scheduled cycle runs; 0 = all (Python's behaviour); 1 = the engines take turns |
| `cloudflare_interval_min` (exists) | int, 0 | own minimum interval |
| `librespeed_interval_min`, `http_interval_min` (new) | int 0..10080, 0 | same |
| `ndt7_interval_min` (new) | int 360..10080, 360 | never below 360 (4 a day) |
| `ndt7_terms_accepted`, `ndt7_terms_accepted_at` (new) | bool false, text 40 | the owner's consent to public data; same rule shape as `ookla_terms_accepted` |
| `librespeed_server` (new) | host or empty | a chosen server; empty = lowest connect time |
| `librespeed_servers` (new) | list of `host[:port]/path`, max 8, bad items dropped with a warning | the owner's own servers, tried first |
| `http_download_url`, `http_upload_url` (new) | `http://` URL or empty, 512 B | engine `http`; empty download URL = engine not configured |
| `http_streams` (new) | int 1..4, default 2 | streams asked by the three HTTP engines (the guard may grant fewer) |
| `http_duration` (new) | int 4..15, default 8 | window in seconds |

`ookla`, `fastcom`, `rtr` stay valid words (a config from the Python box must load): on the router they are
"not available in this build", skipped without a row, and the status names them once.

### 6.2 How a scheduled cycle chooses

1. Candidates: `automated_engine` alone, or for `all` the items of `mixed_engines` in their order.
2. Drop the engines this build does not have, those not configured (`http` without URL, `iperf3` without
   server), those without consent (`ndt7`), those in a refusal pause, those whose own interval is not over
   (counted from `cycle_ts`, 30 s slack, as Python).
3. With `mixed_per_cycle` = n > 0 keep the n candidates that ran longest ago (never-run first, ties in list
   order). That is the rotation; its only state is the last run time per engine, which the store already has.
4. Each kept engine is admitted (data cap, then memory) and run, one after the other, each its own row with the
   cycle's `cycle_ts`. An engine that fails is not replaced (S2-R12).

### 6.3 A person's run

- `nmbd --speedtest` gains `--engine <code|all>`; without it the engine is `automated_engine` (for `all`: every
  usable engine of `mixed_engines`, not bounded by `mixed_per_cycle`, as Python's manual mixed run).
- Verb `speed.run` gains the optional member `engine` (a code of the list; unknown: refused with
  `engine_unknown`; not usable: refused with the reason, e.g. `terms_not_accepted`, `not_configured`).
- Web page (RT-WEB-2's start form): one select with the usable engines and "all", the default marked; an
  engine that cannot run is shown disabled with its reason text. Text keys in the 11 languages (nmb-ui-text rules).
- Intervals do not bind a person's run, except `ndt7`'s limit of 40 interactive tests a day (M-Lab policy),
  held as a simple counter per UTC day.

### 6.4 Row fields

| Column | cloudflare | librespeed | ndt7 | http |
|---|---|---|---|---|
| `engine` | `cloudflare` | `librespeed` | `ndt7` | `http` |
| `down_bps`, `up_bps` | yes | yes | yes | down; up only with an upload URL |
| `ping_us`, `jitter_us` | 5 connects | 5 connects | 5 connects | 5 connects |
| `loss_pct`, loaded latency, bufferbloat | NULL | NULL | NULL | NULL |
| `server_name` / `server_host` / `server_ip` | "Cloudflare" / host / peer | table name / host / peer | "M-Lab NDT7" / hostname / peer | "HTTP" / host / peer |
| `server_location` | "Cloudflare <colo>" | table place | "city, country" of locate | NULL |
| `colo` | header | NULL | NULL | NULL |
| `client_ip`, `client_ipv6`, `client_ip_source` | header, `engine` | NULL | NULL | NULL |
| `retransmits` | NULL | NULL | from the server's `TCPInfo` when present | NULL |
| `streams_down`, `streams_up`, `bytes_down`, `bytes_up`, `ip_version`, `engine_version`, `reason_code` | yes | yes | yes | yes |
| `raw_json` | bounded record: method, transport, streams asked and granted, window, per-stream bytes, latency samples, status codes seen, CPU, memory verdict | same | same plus the server's last measurement, without the token | same |

`result_url` is NULL for all four (none of them has a result page).

## 7. Requirements trace

Step a = shared code and `cloudflare`; b = `librespeed` and `http`; c = `ndt7`; o = FIX-oom.

| Id | Requirement | Source | Step | Test |
|---|---|---|---|---|
| O-R01 | Before every engine run the runner reads `MemAvailable` and the two ceilings and asks the guard; nothing is dialled before the verdict | task; 5.1 | o | `TestGuardRunsBeforeAnyDial` |
| O-R02 | The guard grants the largest stream count that leaves `Floor`; a table of cases including the device figures of 2026-11-28 and -30 | 5.1 | o | `TestAdmitTable` |
| O-R03 | One stream that does not fit at the ceiling runs with the capped buffer; the row records the cap | 5.1 | o | `TestAdmitCapsBuffer`, `TestCappedBufferIsSetOnSocket` |
| O-R04 | Nothing fits: skipped row `memory_low`, no connection | 5.1 | o | `TestMemoryLowSkipsWithoutDial` |
| O-R05 | `MemAvailable` unreadable or malformed with the guard enabled: `memory_unknown`, fail closed; meminfo parser fuzzed | 5.1 | o | `TestMemoryUnknownFailsClosed`, `FuzzParseMeminfo` |
| O-R06 | A reduction is recorded (asked, granted, available, ceiling, floor) and is not an error | 5.1 | o | `TestReductionIsRecorded` |
| O-R07 | iPerf3 obeys the granted streams and `Plan.RecvBuf` | 5.2 | o | `TestIperf3HonoursGrantedPlan` |
| O-R08 | The guard is off on the PC and Pi profiles and changes no plan there | 5.1 | o | `TestGuardOffLeavesPlan` |
| S2-R01 | No engine of this package links `net/http`, `crypto/*` beyond what nmbd links today, or the standard dialer; the writable load segment stays under its rule | hard facts; 8 | a | `router:deps` (existing, with the new packages), `TestNoStdDialer` (source check), `router:memory` |
| S2-R02 | Response head bounds: status line 256 B, line 2,048 B, 64 lines, 8 KiB; over any: `protocol_error`, connection closed | 4.2 | a | `TestHugeHeadersRefused`, `FuzzReadHead` |
| S2-R03 | No redirect is followed; https target: `tls_required`; other: `redirect_refused`; no second connection is made | 4.2; task | a | `TestRedirectToHTTPSNotFollowed`, `TestRedirectToOtherHostNotFollowed` (the fake counts connections) |
| S2-R04 | A body is never held: heap in use during a 200 MB fake download stays within 64 KiB per stream of the start value | 5.3; task | a | `TestDownloadHeapIsBounded` (runtime.MemStats around the run), `TestNoAppendOnServerBytes` (source check of the transfer path) |
| S2-R05 | An endless body ends at the window's deadline; the run returns within deadline + 2 s | task | a | `TestEndlessBodyStopsAtDeadline` |
| S2-R06 | A server that sends headers or body a byte at a time (slow loris), or nothing, ends at the connect/head timeout (5 s) or the window; never past the runner's deadline | task | a | `TestSlowHeadTimesOut`, `TestSlowBodyCountsWhatArrived` |
| S2-R07 | Chunked bodies: sizes parsed strictly (hex, at most 2^31, no sign, extensions ignored), a bad size is `protocol_error`; fixed bodies by length; both headers present refused | 4.2; probe 3.2 | a | `TestChunkedVectors`, `FuzzChunked`, `TestLengthAndChunkedRefused` |
| S2-R08 | Rate = bytes in the window after the warm-up; bytes before and after do not count | Python `test_meter_ignores_ramp_up_and_after_window` | a | `TestWindowExcludesWarmup` (fake clock) |
| S2-R09 | Budget: undecided refuses before a connection; the run stops at `MaxBytes`; every byte moved is reported in `Usage` on every outcome | M-09a; task | a | `TestBudgetUndecidedNoDial`, `TestStopsAtBudget`, `TestUsageOnFailure` |
| S2-R10 | Impossible result (above link speed + 5 %) is refused; no data is `no_data`; one direction is `partial` with the other kept | KF-0072; 2.3 | a | `TestImpossibleResult`, `TestPartialKeepsMeasured` |
| S2-R11 | Latency: median of the connects, jitter only from two samples, none: NULL | KF-0126 | a | `TestLatencyMedianAndJitter`, `TestOneSampleNoJitter` |
| S2-R12 | A failed, paused or unavailable engine is never replaced by another; each row carries its own engine code | KF-0092, KF-0225 | a | `TestNoStandIn` |
| S2-R13 | 429 (and 503 with `Retry-After`) pauses that engine: 30 min doubling to 4 h or the stated time, kept across restarts in a state file, ended by a success; runs in a pause write no row for the schedule | KF-0093, KF-0095 | a | `TestRefusalPauseDoublesAndPersists`, `TestPausedEngineWritesNoRow` |
| S2-R14 | The engine names itself in `User-Agent`; no browser headers | 2.3 | a | `TestRequestBytes` (golden request) |
| S2-R15 | Cloudflare: colo, place and client address rules of 4.4; a non-public or malformed header value is NULL | KF-0126 | a | `TestCloudflareHeaders` |
| S2-R16 | Selection: candidates, drops and the rotation of 6.2; per-engine intervals from `cycle_ts` with 30 s slack | Python 806-819, 1198-1262 | a | `TestScheduleRotation`, `TestEngineIntervals`, `TestMixedOnlyTicked` |
| S2-R17 | A person's run: `--engine`, the verb's member, refusal codes; `all` ignores `mixed_per_cycle` | 6.3 | a | `TestRunVerbEngine`, `TestCLIEngineFlag` |
| S2-R18 | Config: the keys of 6.1 with their bounds; unknown engine words dropped with a warning; `ookla`, `fastcom`, `rtr` load and are reported as not in this build | 6.1 | a | `TestSpeedconfNewKeys`, spec vectors per key |
| S2-R19 | LibreSpeed: server choice (owner's first, lowest connect, redirecting one dropped), chunked download, no telemetry request is ever made | 4.5 | b | `TestLibreSpeedPicksServer`, `TestLibreSpeedNoTelemetry` (the fake fails on any other path) |
| S2-R20 | `http` engine: URL rules (scheme, ports, no userinfo, CR/LF refused), download only without an upload URL | 4.7 | b | `TestHTTPURLRules`, `FuzzParseURL` |
| S2-R21 | ndt7 runs only with consent; without it no row and no request; the web page shows what is published before the switch can be set | 4.6; KF-0028 | c | `TestNDT7NeedsConsent`, `TestNDT7ConsentText` |
| S2-R22 | ndt7 schedule: never more than 4 automated runs a UTC day, waits drawn as the spec says; a person's runs at most 40 a day | M-Lab policy; spec | c | `TestNDT7ScheduleDraw` (seeded), `TestNDT7DailyCaps` |
| S2-R23 | Locate answer: at most 16 KiB, only the checked members kept, a URL with another host, scheme, path or an over-long query dropped; 204 handled; the token appears in no row, record or log | 4.6 | c | `TestLocateVectors`, `FuzzLocate`, `TestTokenNowhere` |
| S2-R24 | WebSocket: handshake check with the own SHA-1 (FIPS 180-4 vectors), wrong accept or subprotocol refused, frame rules of 4.2, a frame over 2^24 refused, text over 4 KiB skipped | RFC 6455; ndt7 spec | c | `TestSHA1Vectors`, `TestHandshakeRejects`, `TestFrameVectors`, `FuzzFrames` |
| S2-R25 | Every engine obeys the guard's grant and holds the per-stream memory of 5.3 on the mips build | 5.3 | a-c | `TestEnginesHonourGrant`, `guest:speed-mem` step (malta guest with 32 MB is not run by the analyst; the gate owns it) |
| S2-R26 | Log lines carry codes only: no URL, no address of the client, no token | QB 7 | a | `TestLogHasNoAddressOrToken` |

Fakes: one `fakeserver` package per protocol next to the engine (as `iperf3/fakeserver`): an HTTP fake with
scriptable behaviour (endless body, slow bytes, huge headers, redirect, 429, chunk faults, close mid-body) and
an ndt7 fake (locate answer, upgrade, frame script). All on loopback through the injected dialer and the fake
clock. No test touches the internet. Reserved names and addresses only (`speed.example`, 192.0.2.0/24).
Fuzz targets: `FuzzReadHead`, `FuzzChunked`, `FuzzFrames`, `FuzzLocate`, `FuzzParseURL`, `FuzzParseMeminfo`.
Phase 0 comparison: none as bytes (different transports and stream counts); the method constants of 4.3 are
Python's and `TestWindowExcludesWarmup` uses Python's test case.

## 8. Size and RAM

Measured 2026-11-30, go1.27.4, `GOOS=linux GOARCH=mips GOMIPS=softfloat`, `-tags router -trimpath -ldflags='-s
-w'`, `xz -9e -T1`, int/2 at 76771b8, probe files added through `-overlay` (nothing in the tree changed):

| Build | stripped | xz -9e | writable load (file / memory) |
|---|---|---|---|
| nmbd as it is | 5,505,215 | 1,403,608 | 70,848 / 206,148 |
| + `crypto/sha1` (one call) | 5,701,823 | 1,447,688 (+44,080) | 81,728 / **33,772,100** |
| + probe (HTTP head and body reader, chunked, WebSocket frames, own SHA-1, Ookla commands, meminfo guard, 4 goroutines) using the standard `net.Dialer` | 5,832,895 | 1,461,272 (+57,664) | 71,712 / 207,300 |
| + the same probe using `netx.Dialer.DialDirect` | 5,636,287 | 1,408,052 (**+4,444**) | 70,912 / 206,212 |

- `crypto/sha1` is forbidden in nmbd (the 32 MiB array); the own SHA-1 is part of the probe figure.
- The standard `net.Dialer.DialContext` must not be reached (53 KB of xz for the Go resolver); engines only
  use `Request.Dial`. `bufio`, `net/url`, `encoding/json`, `encoding/base64`, `encoding/binary` are linked today.
- Estimate for the package: the probe is the mechanics without plans, records, server table, locate reader,
  schedule rotation, pause state and config rows. RT-EXP-1 found its real code about three times its probe; more
  is missing from this probe than from that one, so five to seven times is assumed: an **estimate of 20 to 30
  KB of xz** (step a about 12 to 16, b about 3 to 5, c about 6 to 9). FIX-oom: about 2 KB.
- Room: `BUDGET_XZ` 1,507,328 minus 1,403,608 is 103,720 B; after RT-WEB-2 and RT-EXP-1 (45 to 57 KB) 47 to 59
  KB remain. Steps a and b fit; all three fit only at the low ends. The image's own limit is re-checked in IMG.
- `BUDGET_STRIPPED` 5,701,632 allows two 64 KiB steps above today's file (a third lands at 5,701,823, 191 B
  over). The probe alone took two steps. With RT-WEB-2 and RT-EXP-1 merged first this package **will** cross
  the budget: it must rise before the gate (shared file, section 9).
- RAM per stream in the process: 16 KiB buffer + 4 KiB reader + a goroutine stack (8 to 16 KiB): about 36 KiB;
  2 streams 72 KiB. Kernel: up to the receive ceiling per stream, bounded by the guard. Not measured on a
  device or guest (the analyst runs neither).

## 9. Files

New: the packages of 4.1 with their `fakeserver` and tests; `spec/vectors/speed/` vectors for chunked bodies,
frames, locate answers, the admission table; `docs/` manual text for the engines and the ndt7 consent.

Touched, **shared with other packages (merge order matters)**:

| File | Change | Shared with |
|---|---|---|
| `internal/speed/speed.go`, `reason.go` | `Plan.RecvBuf`, reasons `memory_low`, `memory_unknown`, `tls_required`, `redirect_refused`, `terms_not_accepted` (B2, B3) | M-09a, every engine |
| `internal/speed/runner/` (`runner.go`, `schedule.go`, `server.go`, `row.go`, `verbs.go`, `plan.go`) | several engines (`Options.Engines`), selection of 6.2, guard call, refusal pause, `engine` member of the verb, the row's engine code from the engine | **RT-WEB-2** (it changes the runner and the verbs now), M-04a/b |
| `internal/speed/iperf3/engine.go`, `sequence.go` | obey `Plan.RecvBuf` (FIX-oom) | FIX-rcvbuf code |
| `internal/config/speedconf/` (`fields.go`, `speedconf.go`, generated `keys_gen.go`) and `spec/config/keys.json`, `rules.json`, vectors | new keys, grown allowed lists | **RT-WEB-2** (settings form), F-04a owner |
| `cmd/nmbd/profile_router.go`, `main.go` | engines wired, `--engine` | RT-WEB-2, RT-EXP-1 |
| `internal/web/lite`, `web/pages`, `web/i18n` | engine select, consent text, reason texts | **RT-WEB-2** |
| `tools/router/build.sh` | `BUDGET_STRIPPED` (orchestrator's) | every package |
| `tools/router/router-only-deps.txt`, `deps.sh` | new packages listed | every router package |
| `tools/router/files/etc/sysctl.d/90-nmb-rmem.conf` | only if FIX-oom changes a ceiling | FIX-rcvbuf, the uninstall script |

Not touched: `CHANGELOG.md`, `WORK_STATUS.md`, `go.mod` (no new module).

## 10. Security check

| Outside input | Threat | Handling | Privilege |
|---|---|---|---|
| Response head of any server | huge or endless headers, smuggling forms | bounds of S2-R02, both length forms refused | uid 372, jail, seccomp unchanged |
| Body | endless, slow, wrong length | never stored, deadline of the window, budget stop | same |
| Redirect | steering the box to another host, to https, to the LAN | never followed (S2-R03); no URL from a server is ever dialled, except the locate URLs under the checks of S2-R23 | same |
| Locate JSON | large, nested, hostile URLs | 16 KiB, streaming reader with a depth bound of 8, host suffix and path fixed | same |
| WebSocket frames | giant length, masked, fragments | S2-R24 | same |
| Server list (LibreSpeed) | none at run time: built-in table; the owner's items are checked config | 4.5 | same |
| Owner's URL | request forgery to local services | scheme, port and character rules of 4.7; behind the login; GET and a zero-filled POST only | same |
| Plain HTTP itself | an on-path party can change headers, slow or speed the transfer, or answer in the server's place | the result is a measurement of the path, not a secret; nothing received is executed, stored beyond bounded fields, or used as an address; `client_ip` from a header is validated as an address; the manual says results over plain HTTP can be shaped by the network (which is itself a finding for this product) | same |
| Data use | a server that sends faster or longer than asked | the engine's byte stop plus the link counters the runner already samples; the cap admission before the run | same |
| Memory | section 5 | guard, fixed buffers | same |
| Privacy | the service sees the box's public address; M-Lab publishes it | consent key for ndt7; no telemetry upload to LibreSpeed; no identifier beyond the program name and version is sent | same |

No new capability, no new syscall expected (sockets, `setsockopt(SO_RCVBUF)`, `getsockopt(TCP_INFO)` are in
the filter for iPerf3; the implementer confirms with the seccomp trace test). No secret is added. The ndt7
access token is a short-lived bearer for one test; it stays in memory.

## 11. Blocked (contract changes, not designed around)

- **B1** `spec/config/keys.json`: allowed lists of `speedtest.automated_engine` and `speedtest.mixed_engines`,
  the new rows of 6.1, a rule for `ndt7_terms_accepted` like the Ookla rule (`rules.json` 290-303). Owner: F-04a/M-04.
- **B2** `speed.Plan` gains `RecvBuf int` (0 = autotune). Owner: M-09/M-04.
- **B3** engine codes `librespeed`, `ndt7`, `http` in F-04b's engine list; reason codes of section 9 in the
  reason list.
- **B4** `BUDGET_STRIPPED` (orchestrator).
- **B5** device run M1 (orchestrator, owner's router): `MemAvailable`, `/proc/meminfo` readability in the jail,
  `tcp_wmem`, the kernel log of an OOM, then 1 stream and 2 streams of iPerf3 under the guard. Until M1 the
  router runs 1 stream.

## 12. Outside sources

| Source | Version / date read | Point used |
|---|---|---|
| ndt7 protocol, `m-lab/ndt-server` `spec/ndt7-protocol.md` | v0.11.0, read 2026-11-30 | paths, subprotocol, message sizes (2^10..2^24, start 2^13), 10 s and 13 s, text messages may be ignored, query at most 4,096 B, non-interactive schedule |
| M-Lab Locate API v2 page and `m-lab/locate` `USAGE.md` | read 2026-11-30 | `access_token`, "should not remove any existing parameters", both `ws` and `wss` templates, next result on rejection |
| M-Lab privacy policy | v4, 2025-02-17 | data and IP address public and kept indefinitely; third-party clients must comply |
| M-Lab acceptable use policy | 2025-07-15 | 4 automated tests a day, randomised, user consent, a published privacy policy of the client, 40 interactive a day |
| RFC 6455 | - | handshake, frames, masking (from memory of the standard; the implementer reads sections 4.2.2, 5.2, 5.3 before coding) |
| RFC 9112 | - | chunked coding, the rule against both length forms (same note: sections 6.1-6.3, 7.1) |
| LibreSpeed `speedtest` and `speedtest-cli` READMEs | master, read 2026-11-30 | LGPL-3.0 (no code is taken), `http` by default, `servers.php` list |
| speedtest.net terms of use | page as served 2026-11-30 (no date found in the text read) | clauses quoted in 3.4 |
| Live services | 2026-11-30 | section 3 |

Second sources: each protocol statement used for a decision has the document and the live probe; where they
disagree (ndt7 over `ws`) it is written in 3.3. Cloudflare's endpoints have no document: the probe and the
Python client are the two sources. Cloudflare's terms for `speed.cloudflare.com` were **not read** (gap, Q5).

## 13. Questions for the owner (recommended default in bold)

- **Q1 Ookla protocol engine.** Build a native client of Ookla's legacy TCP protocol as engine `ooklatcp`,
  owner-configured servers only? It works technically; the terms grant no such use and Ookla may block the
  line's address. **Default: no; revisit after the three engines run.** Q1b if yes: may root fetch Ookla's
  static list over plain HTTP outside the jail? **Default: no (the terms' retrieval clause).**
- **Q2 M-Lab publishes the IP address of every test, forever, and asks third-party clients for a published
  privacy policy.** Ship `ndt7` switched off until you accept this on the web page, and add a privacy text to
  the project? **Default: yes, off until accepted; at most 4 automated tests a day.**
- **Q3 Order and rotation.** Router default `mixed_engines = cloudflare,librespeed,iperf3`, one engine per
  scheduled cycle in turns? **Default: yes.** (With the current interval that is each engine every third cycle.)
- **Q4 LibreSpeed list.** Built-in table of the eight servers that accept plain HTTP plus your own, no run-time
  refresh. **Default: yes;** the table is refreshed with releases.
- **Q5 Cloudflare.** `speed.cloudflare.com` over plain HTTP with the program's own name in the agent is not a
  documented API and its terms were not read. Use it, and stop on the first 429 with a pause? **Default: yes.**
- **Q6 Memory first.** Until the device run M1, every engine (iPerf3 too) runs with 1 stream on the router, and
  a test is refused when memory is short (a skipped row says `memory_low`). **Default: yes.**
- **Q7 TLS helper.** Not built now (section 4.9); fast.com and RTR stay Pi/PC-only engines. **Default: agreed.**

## 14. Split

1. `FIX-oom` (section 5; runner, `speed.Plan`, iPerf3; device run M1). First, on its own.
2. `RT-SPD-2a`: `plainhttp`, `xfer`, engine `cloudflare`, several engines in the runner, selection, pause, keys, CLI and verb. After RT-WEB-2 is merged (shared runner and form).
3. `RT-SPD-2b`: `librespeed`, `http`.
4. `RT-SPD-2c`: WebSocket part, `ndt7`, consent (needs Q2).

After 2a the router has one engine besides iPerf3; after 2b two, which meets the aim without waiting for Q2.
