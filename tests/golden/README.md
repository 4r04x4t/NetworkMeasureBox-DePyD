# tests/golden/: the Phase 0 reference

Golden cases captured from the Python version (the reference at commit `ad3758c` of the Python repository), each
reviewed against the fault register `KNOWN_PYTHON_FAULTS.md` before it is used, and the harness that compares the
native build with them (brief `docs/briefs/F-05.md`). The gate never runs Python: it reads the committed cases.

| Path | What |
| :--- | :--- |
| `cases/<group>/<name>.json` | one case: input, `python` (what the reference gave), `expected` (the intended output), `review`, `provenance` |
| `cases/<group>/_search.tsv` | written by the capture: the source search of the group's Python modules for host-fact calls and SQL clock reads, every hit allowed by `groups.tsv` or the capture fails |
| `inputs/<group>/...` | made-up inputs: settings files, database descriptions, tool output text, hex packets, exchanges |
| `groups.tsv` | the groups: owner package, Go package of the adapter, input kinds, call list, local-time calls, recording fakes, patchable constants, allowed search hits, bridge calls, error kinds |
| `ADAPTER_PROTOCOL.md` | the language-neutral protocol of the differential runs (version 1) |
| `PHASE0.md` | the Phase 0 checks of the roadmap with owner, where each runs, and its evidence |
| `PYREF_SELFTEST.tsv` | the last result of `tools/pyref.sh selftest` and the hash of the harness it tested |
| `capture/` | the Python capture driver: audit hook and allow list, case clock, host facts, recording fakes, the hook of child interpreters (`sitecustomize.py`), the database builder, the outer stage of the sandbox |
| `goldenfile/` | Go: load and validate cases, review states, comparison, adapter protocol, report |
| `goldentool/` | Go: the command the two scripts use for JSON (merging a capture into a case, protocol files, comparison) |
| `selftest/` | Go adapter of the harness's own group `selftest` |
| `*_test.go` here | the checks T-CASE, T-REV, T-P0 and T-CL of every gate |

## A case

One canonical JSON file (UTF-8, keys sorted, two-space indent, final newline; `goldenfile.EncodeCase` writes it):

- `id` (`<group>/<name>`, equal to the file path), `group`, `owner` (the group's owner package), `phase0` (Phase 0
  requirement ids, may be empty), `error_kinds` (optional: Python exception type to native error kind);
- `input`: one input object of `ADAPTER_PROTOCOL.md`;
- `python`: `{"output", "encoding", "exception", "log", "events"}` (plus `calls`, `frames`), or `{"runs_differ": [...]}`
  when the four runs gave different outputs; `null` before the first capture, and always `null` in an `exchange` case,
  whose Python side is its recording (`input.frames`);
- `expected`: `{"output", "encoding"}` plus optional `error_kind`, `log`, `calls`, `frames`; compared only where given
  (the output and the error kind always); `null` for an `open` case. A `--help` case (a `command` input with the
  argument `--help`) has `"encoding": "properties"` and the properties of 3.8 as `output`, never bytes: `rc` (0-255),
  `stdout` and `stderr` (`"empty"` or `"text"`), `case_folder_changed` (`true` or `false`), and optionally `events`
  (the number of audit events the run raised, compared only with a side that records them: the Python driver);
- `review`: `verdict` (`same`, `python_wrong`, `open`, `not_comparable`), `kf` (the KF or `F05-Pnn` ids of the fault),
  `checked_kf` (every register entry the reviewer went through), `register_hashes` (per checked id, the hash of that
  entry's defining fields), `python_sha256` (the hash of the `python` field as reviewed), `register` (the register
  commit read, information only), `note` (the reason of an `open` case);
- `provenance`: commit ids and versions of the capture, the four runs; `stale` when a re-capture changed a reviewed
  `python` field.

## Review (brief section 4)

The capture writes only `python` and `provenance`; a person or agent who did not implement the component writes
`expected` and `review`. `goldentool hash-kf <id>` prints an entry's hash and `goldentool hash-python <case>` the hash
of a case's `python` field (of an `exchange` case: of its recording, `input.frames`). A case is stale when an entry it
checked changed, when a new entry names its owner, or when its `python` field (its recording) changed since the review;
a stale case is reported as `open (stale: ...)` and gates nowhere, except that it fails in the gate of the package that
proves the changed or new entry, or that owns the case (`NMB_GATE_PACKAGE`). A reviewed case (any verdict but `open`)
carries `python_sha256`. `python_wrong` with `expected` equal to the Python side is refused (a fault frozen), and so is
`same` with `expected` different from it; for an `exchange` case the Python side is the recording, and a `same`
exchange carries the recording itself as `expected.frames`, its length-only fields included.

## Gate use (brief 5.5)

A component's `TestGolden` (`goldenfile.RunCases(t, "<group>")`) runs its group's cases in runs A-F; a gating case
that differs or gives no native result fails there. Every gate also checks each group of `groups.tsv` in
`tests/golden` (`TestGateUseOfEveryGroup`, its lines shown with `-v`): a group whose `go_package` is `-` prints `not
built: N cases`, and fails once its owner is accepted in `WORK_STATUS.md` while it has cases; a group with a
`go_package` must have a Test function there that calls `RunCases` with the group's name; a stale case fails the gate of
the package responsible for it (`NMB_GATE_PACKAGE`) whether or not its group's package is built.

## Capture and differential runs (PC only)

```sh
tools/pyref.sh root                 # once: the Debian 13 root with its Python 3.13 (snapshot NMB_PYREF_SNAPSHOT)
tools/pyref.sh capture <group> [<case>...]   # four runs per case in the sandbox; writes python and provenance
tools/pyref.sh selftest             # the harness tests T-CAP-1..16 and T-DIFF-1..9, writes PYREF_SELFTEST.tsv
tools/differential.sh --group <group> --sides python,go[,c|mixed:<id>] --in <dir>
```

The sandbox is a root of its own built without root (user, mount, network and PID namespaces, `pivot_root`): only the
Debian 13 root's `/usr` (read only, `/usr/local` hidden), the exported reference at `/ref` (read only), the driver at
`/cap` (read only), an empty `/etc`, a fresh `/tmp` per run holding `/tmp/case/` and its `HOME`, a procfs of its own
with the case's `/proc/meminfo`. Every case runs four times, in UTC and Pacific/Chatham with hash seeds 0 and 1, each
run a fresh interpreter (`python3 -s -S -P -B`); the four outputs must agree, or the case records `runs_differ`. An
audit event outside the allow list fails the case; the wall clock and the host facts are frozen to the case's values
before `nmb` is imported. The source search reads every module that the driver and every hooked Python child of a `bin/`
wrapper loaded from `/ref` (a child writes its list at exit; a child that ends without writing it fails the case). A
command's `case_folder_changed` lists every path of the case folder whose kind, mode, bytes or link target changed, new
and removed folders included. A process that a run leaves behind (a wrapper's detached child) is killed after the run, and
that run fails. An SQLite database may be opened only in the case folder or in memory, by a plain name, an SQLite URI
or an ATTACH. A run has 120 s (a capture) or 10 s (a differential input). The merged cases are scanned by `privscan`
before they are written into this folder.

## Privacy

Inputs hold reserved values only: addresses from 192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24 and 2001:db8::/32,
names under example.com/.net/.org, MACs `02:00:00:...`, obviously fake tokens; a Python test fixture is rewritten with
such values, never copied. A Python output that the privacy scan would flag or that Quality Bar 8 forbids is stored as
`{"sha256": <hash>, "withheld": <reason>}`; a public service address named by the Python defaults gets an exact entry in
`tools/privscan/allow.txt` with its reason instead. `provenance` holds commit ids and version numbers only, never a
path or a host name (the capture freezes the host name to `nmb-test`). Differential reports stay in `build/` and print
values, and the object keys of field paths, only as hashes. Never in this folder: the real box's database or logs, anything captured on the box, real
tokens.
