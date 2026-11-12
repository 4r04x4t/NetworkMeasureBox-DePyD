# Adapter protocol, version 1

The language-neutral protocol of the differential runs (brief `docs/briefs/F-05.md` section 5.5; REQ-RM-1402,
REQ-RM-1465, REQ-RM-1467). Every side speaks it: the Python reference (`tools/pyref.sh adapter`), the Go adapter of a
group (its `TestDifferential`, wrapped by `tools/differential.sh`), a later C adapter (a plain executable, step 2) and a
mixed state of the migration (a launcher of P-13). `tools/differential.sh` compares any two or three sides with one
comparison code (`tests/golden/goldenfile`).

## Invocation

```
<adapter> --protocol 1 --group <group> --in <dir> --out <file>
<adapter> --protocol 1 --group <group> --kinds
```

No other arguments. No network; no writes outside `<file>` and the adapter's own temporary folder. `--kinds` prints one
line, `{"calls":[...],"kinds":[...]}` (canonical, both lists sorted): the input kinds the adapter decodes and, for kind
`call`, `text` and `bytes` the call names, for kind `command` the command names. Any other protocol version is refused
with exit 2.

## Sides

| Side | Name | Accepts |
| :--- | :--- | :--- |
| Python reference | `python` | `call`, `text`, `bytes`, `command` with the names of the group's `calls` in `groups.tsv`; never `exchange` (the Python side of an exchange is its recording) |
| Go | `go` | what the group's adapter declares with `Accepts()` |
| C (step 2) | `c` | what its adapter declares; for a component of step 2 the same as `go` |
| Mixed state | `mixed:<state_id>` | bridge surfaces only: `command`, `exchange`, and `call` only for the group's `bridge` calls; the state ids are those of F-04b's `spec/db/bridge.json` |

`differential.sh` sends each side only the inputs it accepts; an input that another side answers but this side does
not accept is reported as `not applicable` for this side (counted, never a finding, never a failure). A mixed state
whose `--kinds` line names a kind or call beyond its bridge surfaces stops the run with exit 2 (`goldentool
kinds-within`): no function-level call reaches it.

A `c` or `mixed:` adapter runs offline (`nmb_offline`), with an empty environment but `PATH`, an empty `HOME` and a
`TMPDIR` of its own, its input folder read only, and its time limit (below); the Python side runs each input in the
capture sandbox with 10 s per run, after which the interpreter is killed. A Python run that fails, is not hermetic or is
killed stops the differential run with exit 2; `pyref.sh adapter` names that input and keeps the batch folder with its
runs (a protocol line for a killed input is not defined in version 1).

## Input

Every `*.json` file of `<dir>`, read only, processed in byte order of the file names, each on its own: no state of one
input may reach the next (a side that cannot guarantee that in-process starts a process per input, as the Python side
does). Each file is one input object, the `input` field of a case:

| Kind | Fields (all others refused) |
| :--- | :--- |
| `call` | `call` (required), `args` (object), `now_ms` (the case clock, epoch ms; default 1798761600000), `db`, `file`, `meminfo`, `tree` (paths relative to `tests/golden/inputs/`, inside it, no symbolic link), `zone` (only for a local-time call of `groups.tsv`), `host`, `sinks`, `patch`, `declare` |
| `text` | `call` (the parser), `text` |
| `bytes` | `call` (the parser), `hex` (lowercase hex of the wire bytes) |
| `command` | `command`, `argv` (no shell), `now_ms`, `host`, `declare` |
| `exchange` | `role` (`client` or `server`), `frames`: `[{"dir": "to_box" or "from_box", "data": <hex>, "note": "", "length_only": [{"offset", "length", "reason"}]}]`; no time field exists |

`host` (frozen host facts; a missing field takes the default Pi 4 profile): `cpus` 4, `affinity` [0, 1, 2, 3],
`page_size` 4096, `clk_tck` 100, `uname` ["Linux", "nmb-test", "6.12.0-test", "#1 SMP", "aarch64"], `hostname`
"nmb-test", `uid` 1000, `gid` 1000, `pid` 4242, `ppid` 1, `loadavg` [0, 0, 0], `sysconf` (further `SC_` names the case
declares, with their values; `SC_NPROCESSORS_ONLN`, `SC_NPROCESSORS_CONF`, `SC_PAGE_SIZE`, `SC_PAGESIZE` and
`SC_CLK_TCK` follow the fields above).

`sinks` (recording fakes, nothing is executed): `which` (tool name to absolute path, `null` = not installed),
`answers` (`[{"argv", "rc", "stdout", "stderr"}]`; any other argument vector answers exit 0 with empty output),
`writes` (path prefixes under `/proc/sys/` or `/sys/` whose writes are recorded with their value and refused with
`PermissionError`). `patch`: `[{"module", "name", "path"}]`, only constants that `groups.tsv` lists for the group, the
path inside `/tmp/case/`. `declare`: `[{"event", "arg"}]`, audit events that are the behaviour under test; they are
recorded and refused.

Limits: 1 MiB per input file, 4,096 frames of at most 64 KiB, integers up to 2^53 (larger ones as decimal strings).

Every input is checked as a case's input of the group before a side gets it (brief section 9, "the same strict loader
as a case"): the Python side in `goldentool stage`, the Go side in `RunDifferential` (`Suite.ValidateInput`). The kind,
the call, `patch`, `sinks` and the local-time rule follow the group's row of `groups.tsv` (a `write` sink only in a
group that lists it; the time argument of a local-time call as naive ISO text, `YYYY-MM-DD` or
`YYYY-MM-DDTHH:MM[:SS[.ffffff]]` without an offset, or a declared `zone`), and no part of an input file's path below
`tests/golden/inputs/` may be a symbolic link. An input that fails stops the run with exit 2, before anything is staged.

## Output

UTF-8, one line per accepted input, in input order, each a canonical JSON object:

```
{"error_kind":null,"events":[],"id":"<input file name>","log":[],"output":{"encoding":"utf-8","output":"..."},"side":"python"}
```

- `id`: the input's file name; `side`: the side name above.
- `output`: `{"encoding", "output"}` plus optional `calls` (`[{"argv", "stdin"}]`, recorded calls in order) and
  `frames` (exchange frames the side sent and received, in order: `{"dir", "data", "note"}`, never `length_only`, which
  belongs to the recorded frame). Encodings: `utf-8` (a string), `hex` (lowercase hex of bytes; also every text that is
  not valid UTF-8), `json` (any JSON value), `none` (`null`). The result of a `command` input is the JSON object
  `{"rc": <integer>, "stdout": <text>, "stderr": <text>, "case_folder_changed": [<path changed in the case folder>...]}`
  on every side.
- `error_kind`: `null`, or the side's error kind. The Python side writes the exception type mapped through a table, or
  `python:<type>` when the type has no entry (so it never equals a native kind): for the input of a case (the file of
  the case's name holding the case's input, as `differential.sh --cases` writes it) the case's own `error_kinds`, as the
  gate reads the case's python field; for any other input the group's `errors` column of `groups.tsv`.
- `log`: `[{"level", "message"}]`, or `null` for a side that records no log; logs are compared only when both sides
  give one. `events`: the capture's audit events (Python), `null` or `[]` for the others; compared only as the
  `events` property of a `--help` input, and only when both sides record events.

Every field of a line is checked as the same field of a case: the encoding and its output, the error kind (a native
kind, or `python:<type>` from side `python` only), the log levels, watched audit events, frames with a direction,
lowercase hex data, at most 4,096 frames of at most 64 KiB and no `length_only`. A line that fails a check stops the
run with exit 2: outputs are data, never trusted.

Canonical JSON: keys sorted by bytes, no insignificant white space, strings escaping only `"`, `\` and the control
characters below U+0020 (`\n`, `\r`, `\t`, the others as `\u00XX`), no duplicate key. Numbers: an integer value up to
2^53 as an integer (`1.0` is `1`, `-0` is `0`); any other value as the shortest decimal that reads back to the same
binary64 value, plain for magnitudes from 1e-6 below 1e21 and as `<digits>e<sign><exponent>` outside; no NaN, no
infinity; integers above 2^53 as decimal strings. A number whose value is an integer above 2^53 and below 1e21 is
refused in every form (`1e16` too), because its plain form would read back as such an integer.

## Exit status

0 when every accepted input has its line (an error kind is a result, not a failure); 2 when the adapter could not run
(its file is then not used). `differential.sh` stops with 2 on a missing line, a line for an unknown input, a second
line for one input, a line of another side, a line that is not canonical, a line above 1 MiB or an output file above
64 MiB, and on an adapter that runs longer than its time limit (10 s per input on average).

## Comparison

Each pair of sides is compared on each input (normalisation of brief 5.5, never wider): text and hex byte for byte;
JSON by value with numbers as exact decimal values (`1` = `1.0`), everything else exact; the error kind exactly; the
recorded calls (argument vectors and stdin text) exactly and in order; exchange frames in order, count and direction
exact, bytes exact except the length-only fields of the recorded frame (the input's `frames`; both sides of a pair
get the same fields, so the result does not depend on the order of the sides). Each side's frames of an `exchange`
input are also compared with the recording itself, the Python side of an exchange. A `command` input with the argument
`--help` is compared by properties only (brief 3.8): `rc`, `stdout` and `stderr` as `empty` or `text`,
`case_folder_changed` as `true` or `false`, and `events` (their number) when both sides record events; the usage text
itself is not compared. No numeric tolerance. A difference on an input
that is a case whose review says Python is wrong there (`python_wrong` or `not_comparable`) is *known* when one of the
two sides is `python` and the other side gives the case's `expected` output (so Python is the side that differs, as
the review says), and when the input file holds the case's own input, not only its name; every other difference is a
*finding*; a difference between a side and the recording of an exchange is *known* in the same way when the review
says the recording (the Python version's own traffic) is wrong there. Report: `build/differential/<UTC
time>/report.tsv` (columns: input, group, field, one column per side and `recording`, `expected`, class, faults; a cell
holds the SHA-256 prefix of the value, `-` for a side not in that row, `n/a` for the side of a not applicable row;
`expected` is the case's expected value at that field, when the input is a case and the comparison tells it) and
`summary.md`; values, and the object keys of field paths, appear only as SHA-256 prefixes (a key can be data); exit 0
without findings, 1 with findings, 2 on an error of the harness.
