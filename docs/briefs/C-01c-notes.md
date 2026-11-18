# C-01c implementer's notes: the configuration key table

Part C-01c of brief C-01 (`af97d46:docs/briefs/C-01.md`, section 12): the key table in `spec/config/`, the T-30
allow-list `spec/files/openers.json`, the `req/`, `keys/` and `rules/` vectors of `spec/vectors/config/`, the
generated `internal/config/schema`, `internal/config/migrate`, `internal/identity`, T-20, T-21 and
`tools/openercheck`. Branch `pkg/C-01c` from native `main` `2f0d14c`. Contracts: F-04 at `11f8cd9` (F-04a whole for
3.3-3.5, 3.11, 3.12, 5, 6; F-04c 3.9.3 row `box_uid`); F-07's brief at `pkg/F-07` `74e4d19` for the vector envelope.
Written 2026-11-12 (first implementer, stopped at about 17:00) and 2026-11-13 (resumed; fix round 1 after the three
verifiers' review, section 10) on the development PC (WSL2, 4 threads, about 1.8 GB RAM, `nice`, `GOMAXPROCS=2`,
`GOFLAGS=-p=1` or `-p=2`).

## 1. What was built

| Path | Content |
| :--- | :--- |
| `spec/config/keys.json` | the 250 keys and the known and reserved sections; members in `spec/config/README.md` |
| `spec/config/rules.json`, `codes.json`, `weak-values.json`, `migrate-schedule.json`, `migrate-example.json`, `default-addresses.json`, `README.md` | F-04a section 5 and the brief's settlements (section 9) |
| `spec/files/openers.json` | T-30's allow-list (O-F04-199): one row per opener and entry `{package, entry, mode, reading_rules, reason, owner}`; C-01's store writes `CONFIG/nmb.conf` and its lock; P-06's three read-only openers and P-13's check as `pending:<package>`; no P-03; the guarded entries (with the Python entries `python.conf`, `python.conf.lock`) and file names |
| `internal/config/schema` | `spec_gen.go` (generated: key rows, sections, rules, codes, typed section structs, `Defaults()`), `Table` with copies only, `Secret` (C01-R04), `OptInt`; generator `gen` and its checked reader `internal/keysgen` |
| `internal/config/migrate` | schedule shorthand (3.6), user agent lines (3.9), key aliases, removed and compat-ignored keys, `[isp]` example placeholders (3.11), zone-less Python time (O-F04-147), netd's trust answer and the fold (3.10), the admin password step (3.11.4: need, unusable value) |
| `internal/identity` | the box id order of 3.5: `CheckNative`, `PythonAccepts`, `Generate` (no modulo bias), `Resolve`, `RootFiles` (folder handles, reading rules, atomic write 0644) |
| `tools/openercheck` | T-30: no product package outside the allow-list names `nmb.conf`, its lock, its temporary prefix or a path table entry of the file, in any form the compiler evaluates (go/types: constants of any package, concatenations, constant-initialised package variables, slices of constant characters, the parts of a name in one file, go:embed files); a package names only the entries of its rows; a read-only opener's file that names the file holds no write |
| `spec/vectors/config/req/` | 47 files, op `schema` (one per register id whose share is a key row, brief 2.1) |
| `spec/vectors/config/keys/` | 33 files (31 sets) of F-04a 6.2 `keys/` and the brief's additions (6.1) |
| `spec/vectors/config/rules/` | 49 files: save, load and (where a key of the rule is importable) import for each rule of `rules.json`, and `cap-load-undecided`, `import-multi-key` (with the cascade), `firststart-writes-generated` (with the USB and 3.8.3 restore cases), `revert-skips-writers`; R-PROXY, R-COL, R-DD, R-TG, R-LOG and R-PF have no import case because all their keys are access keys, which no partial import writes (3.9.2; the file's `desc` says so) |

The vectors were written with a throw-away script in the session's scratch folder (not committed; F-07: no runner
runs a generator), `provenance.source: written`.

## 2. Key count (T-20)

F-04a 3.5.25 at `11f8cd9`: 247. B3 replaces `[telegram] share_wireguard` by `share_wireguard_qr` and
`share_wireguard_conf` (248); B13 adds `[isp] example_values_confirmed` (249); B14 adds `[storage] usb_copy_enabled`
(250). Per section: as 3.5.25 with `[telegram]` 13, `[isp]` 10, `[storage]` 4. `TestKeyTableComplete` asserts 250,
the per-section counts and every one of the 226 Python keys (`testdata/python-keys-ad3758c.txt`, extracted with
configparser from `config.py@ad3758c` `DEFAULT_CONFIG_TEXT` and `_fill_parser`, plus `[usb_import] enabled`).
Access keys: 50 (`TestAccessKeys`).

## 3. Decisions applied (orchestrator, 2026-11-12)

| Decision | In the table |
| :--- | :--- |
| B3 (question 1) | `share_wireguard_qr`, `share_wireguard_conf`, `share_openvpn`, `share_wifi_password`: bool, default false, class P, writers `api` `cli`, access keys |
| B13 | `[isp] example_values_confirmed` bool false, P, writers `api` `cli`, owner R-01 (R-03 reads it); notice `isp_example_values`; `migrate-example.json`; `migrate.ExampleTable` |
| B14 (question 4) | `[storage] usb_copy_enabled` bool, default true, failsafe false, P, access key, writers `api` `cli`, apply live, owner C-08 |
| B26 (question 2) | `automated_engine` default `all` |
| question 3 | schedule shorthand by the word; `python_read_as: seconds` and `python_ran` in the notice (`migrate.ConvertSchedule`) |
| B11 | `internal/identity` reads Python's `box_uid` itself through a folder handle (`RootFiles.Python`); the path table entry is a request (section 8) |
| B22 (O-F04-350/357) | an id Python accepted that the native rule refuses is replaced with `box_uid_replaced`, reason `charset` |
| KF-0409, O-F04-007 | no country, zone, language or currency default; `wifi_ssid`, `wifi_psk`, `admin_password_hash`, `box_id`, `[tailscale] hostname` are `default_rule: generated` |

## 4. Tests by id (each planted fault was seen failing once, then removed)

| Id | Test | Fault planted |
| :--- | :--- | :--- |
| T-20 (REQ-CT-0008, REQ-RM-0149) | `schema.TestKeyTableComplete`, `TestAccessKeys` (the explicit list of 3.9.2 with B3, B14), `TestAmendments`, `TestClasses`, `TestSecurityRows` | `isp.network_operator` removed: 249 keys, `[isp]` 9; the 17 keys.json faults of section 10 |
| T-21 (REQ-RM-1100, -1101, -1107, REQ-PP-0146, KF-0409) | `schema.TestDefaultScan` (every text default against a reviewed list), `TestClassPReasons` (O-F04-145) | a public address in `probe.targets`; an ISP default in `network_operator`; a site default in `speedtest.server_name`, another text in `web.theme` |
| F04a-R24 drift | `schema.TestGeneratedFileIsFresh` | a default changed in `keys.json` without a fresh run |
| generator checks | `keysgen.TestParseRefuses`, `TestParseRefusesFileFaults`, `gen.TestRunWritesTheCommittedFile`, `TestRunRefuses` | one fault per case (24 row faults, 7 file faults) |
| C01-R04 | `schema.TestSecretNeverFormatted` | (the F-06 secret set checks every text form) |
| req/ vectors (2.1, 47 ids) | `schema.TestRequirementVectors/<id>` | a wrong default (REQ-RE-0011) and a wrong minimum in `keys.json` (REQ-RE-0073) |
| keys/, rules/ vectors | `schema.TestKeyVectors`, `TestRuleVectors` (a missing key has its default; an import follows the algorithm of O-F04-168, cascade included) | a wrong default, an unbroken R-DHCP, a channel that may not write, a wrong severity; a share default true; a cascade, a pf-lan and a cap import with the refusal left out |
| REQ-RE-0098, REQ-CL-0427, O-F04-186/187, Q1 | `migrate.TestConvertSchedule`, `TestScheduleNotice`, `FuzzShorthand` | `python_read_as` dropped; `*/90` not rounded |
| KF-0313, O-F04-148 (3.9) | `migrate.TestUserAgentModeIgnored` (all ten Python presets), `TestUserAgentCustomOnlyWithCustomMode`, `TestUserAgentSetRemovesModeLine`, `TestUserAgentBridgeForm` | any mode word counting as custom; `chrome_android` and `nmb_native` missing (the round-0 list) |
| O-F04-004, -143, REQ-CL-0432 | `migrate.TestClassifyKeys`, `TestAliasesToWrite` | the alias winning over the canonical line |
| decision Q2, KF-0295 | `migrate.TestExampleUnconfirmed`, `TestExampleTableMatchesSpec` | numbers compared as text |
| O-F04-147 | `migrate.TestTermsTimeZoneless` | — |
| O-F04-159 | `migrate.TestParseTrustAnswer` (with case variants and members seen twice), `TestTrustFold`, `TestTrustFoldFull`, `FuzzTrustAnswer` | the 32-entry limit off by one; any id accepted; the exact-name walk removed |
| 3.11.4 with 3.3, 3.6, KF-0181 | `migrate.TestAdminHashNeeded` (the keep mark, 129 and 300 bytes, CR, LF, C0, C1, DEL, invalid UTF-8: never hashed), `TestUnusablePassword` | the rejection limit removed (bias); the reader's check dropped from `AdminHashNeeded` |
| O-F04-136 | `migrate.TestScheduleNoticeShownText` | the Python text put into `old` as is |
| O-F04-189 | `migrate.TestNoticesMatchCodes` | (found the two parameter mismatches fixed in `2c566b8`) |
| REQ-RE-0169, KF-0296, C01-R02, C01-R09, T-13, F04c-R15 | `identity.TestBoxUIDOrder`, `TestGenerate`, `TestCheckNative`, `TestBoxUIDFileWritten`, `TestBoxUIDTakenFromPython`, and on the real files `TestBoxUIDUnreadableNativeKept`, `TestBoxUIDPythonUnreadable`, `TestBoxUIDWriteFails`, `TestWriteNativeCleansUp`, `TestWriteNativeNoRandom`, `TestStatusValuesMatchCodes` | the charset check removed; the collector condition removed; an unreadable native file treated as absent (now also on the real reader: EACCES mapped to absent); the mode 0644 not set on the descriptor; the temporary file's removal after a failed rename dropped |
| O-F04-040, B22 | `identity.TestCheckNative` (10/40 kept, 9/41 `length`, 20 characters with a non-ASCII letter `charset`, 40 characters in 41 bytes `charset`) | as above; the charset and length checks swapped |
| O-F04-190, O-F04-429, C01-R06 | `identity.TestBoxUIDPythonLinkRefused` (symlink inside the folder, hard link, FIFO, over 64 bytes, other owner, no owner list: each with its reason), `TestBoxUIDNativeSymlinkInside` (reason `symlink`), `TestReadReplacedAfterLook` (a file swapped between Lstat and open) | the one-link check removed; the Lstat removed (os.Root followed the in-folder link: found by the test); the SameFile check removed; the owner check off for a nil list |
| T-30 (REQ-CL-0390, O-F04-005, -198, -199, -645) | `openercheck.TestRepositoryOpeners`, `TestPlantedOpener`, `TestAllowListRules`, `TestNameBuiltAtCompileTime`, `TestNoFindingForOtherNames`, `TestReadOpenerMayNotWrite`, `TestEntryOfOwnRowsOnly`, `TestUntrackedOutputSkipped`, `FuzzParseAllowList` | literal matching off; the temporary prefix not matched; P-03 allowed; each new test failed on the round-0 tool (section 10) |
| REQ-RM-1078 (fuzz) | `keysgen.FuzzParseKeys` (keys.json reader of the generator; the output is a Go file with only the generator's functions and no directive), `migrate.FuzzShorthand` (with the notice's shown text), `FuzzTrustAnswer`, `FuzzPythonValues` (user agent lines, plain password, example values, zone-less time), `identity.FuzzBoxUIDFile`, `FuzzBoxUIDRead` (the reader on a real file), `openercheck.FuzzParseAllowList` | — |

## 5. Contract amendments and differences recorded

1. `[speedtest] user_agent_mode` (removed, `write_rule`) lists `migration` beside `api`, `cli`: the bridge form is
   written through `config.bridge_handover` with channel `migration` (F-04a 3.5.8). The removed keys keep `api`,
   `cli` for the owner's explicit `Remove` (3.10.1); `9a9d3dd` had taken them away by mistake, `a567375` restores
   them and the generator now checks the rule.
2. **The user agent rule needs an input the contract does not name**: "only `custom` counts" is the rule of a
   *Python* file (F-04a 3.5.8), while a native set removes the mode line, so a native file holds `user_agent`
   without a mode line and that value must count. `migrate.ResolveUserAgent` takes `Origin` (python or native).
   How the store knows the origin (proposal: a migrated file is "python" until the store's first native save of it;
   a native box's file is "native") is for C-01b and the orchestrator.
3. `shorthand_refused` names the default in effect as `default` (codes.json), `schedule_converted` uses `new`;
   `trust_fold_full` carries `count`. `python_ran` is given only where the text has one of the table's forms (or
   `every N`), where Python's result is known from `normalize_cron_expression`; for other refused texts F-05's goldens
   record it.
4. `wifi_country_code` with a code the database lacks: the vector uses `not_allowed` (no own code exists); the list
   count limits (`minitems`, `maxitems`) use `length`. Both are choices of these vectors for C-01a to confirm.
5. F-04c 3.9.3's claim "a migration never changes an id Python accepted" is wrong for hand-edited ids (B22 as the
   brief says); `identity` follows B22.

## 6. Open format questions (F-07 not merged)

1. `$schema` names of the `spec/config/` files (`meta/config-keys.schema.json`, `-rules`, `-codes`,
   `-weak-values`, `-migrate-schedule`, `-migrate-example`, `meta/default-addresses`), and
   `meta/file-openers.schema.json`: proposals; `spec/meta/` does not exist.
2. Members of `keys.json` beyond F-04a section 5's list: `desc`, `checks`, `separators`, `schemes`, `cidr_form`,
   `prefix_min`/`prefix_max`, `minlen`, `minitems`, `access_key`, `write_rule`, and the `sections` member
   (README.md says each).
3. Vectors use F-07 4.1's envelope (`$schema`, `format`, `area: config`, `op`, `vectors` with `id`
   `config.<op>.<name>`, `req`/`kf`/`local`, `input`, `expect.output` or `expect.error`, `private_ok`,
   `provenance`); C-01's `given` (6.1) is F-07's `input`, C-01's `expect` members are `expect.output`'s.
   `spec/vectors/config/ops.json` and the op schemas are not written: their meta-schemas do not exist and the file
   lies outside this part's write list (request below). Ops used: `schema` (new: the rows `Schema()` gives, compared
   member by member as `json_subset`), `load`, `save`, `import`, `revert`.
4. Forms chosen for the ops: `load` input `{file, origin?}`, output `{values (canonical text, null = no effective
   value), issues, notices?, status?, rules?}`; broken rules go to `rules` (`[{id, severity}]`, the status list of
   F-04a 3.14), not to `issues`, so a vector about one key is not changed by the rules a new file breaks by default
   (R-WIFI without a password, R-OOKLA with the mixed run). `save` input `{file, channel, changes, bridge?,
   version_text?}`, output `{file?, saved_keys, warnings}` (warnings: the warn rules of the changed keys) or error
   `{code, params.issues}` with `code` the first issue's code (`rule:<id>`, `writer_not_allowed`; O-F04-197). `import`
   input `{current, text, channel, mode}`, output `{changed, kept, refused [{key, code}]}`. `revert` input `{file,
   versions, pending, reason}`. Secret values in vectors are made-up text.
5. The vectors' `pf_rules` element form (`ext` as text, `port` as a number) follows F-04a 3.5.24 as read; C-01a's
   `FuzzJSONValues` owner confirms it.
6. `spec/files/openers.json`: the rows have O-F04-199's members `{package, entry, mode, reading_rules, reason,
   owner}` (one row per opener and entry, so the store has two: the file and its lock); the top-level `entries` (every
   path table entry that names the file, the Python entries `python.conf` and `python.conf.lock` of F-04d 4.9.6 and
   F-06's `host.DefaultPython` included) and `names` (file names, temporary prefix) are this part's additions: the
   guarded set, which a row's `entry` must be one of. Entry ids follow the test bed until P-10's path table names
   them; P-10 and the owners of the pending rows change them through review.
7. The header of `spec_gen.go` has F-07's form ("// Code generated by <generator> from <inputs with SHA-256>. DO NOT
   EDIT.", F-07 brief 4.15, F-04.md 1.3 point 5) with the generator `internal/config/schema/gen`, since
   `tools/specgen` does not exist; package `schema` runs it by a `go:generate` line. When F-07's framework lands, the
   generator becomes its `config` generator (owner C-01).

## 7. Not done, and why

- The vectors of `keys/` and `rules/` describe C-01a's reader and C-01b's store, which do not exist: here they are
  checked against the table and a model of the comparison rules, most named checks and the import algorithm of
  O-F04-168 (`pf_no_overlap` and `pf_not_box_port` are not modelled: they need C-01a's parser and N-11's ports; a
  vector whose rule needs them is checked without the algorithm), not run. `load/`, `types/`, `mark/`, `save/`, `bootcopy/`,
  `import/`, `migrate/`, `pyread/`, `arch/`, `bridge/`, `identity/` vector sets belong to C-01a and C-01b.
- `migrate`: the admin hash itself needs `internal/pwhash` (C-01a); the fold's IPC and the socket-owner check, the
  in-memory derived hash and the bridge handover are C-01b's. `ResolveUserAgent` takes C-05's `ParseCustom` as a
  function.
- `identity`: `Resolve` gets the store's facts (mode, collector) and the folder handles from C-01b's wiring;
  "once per boot" for `box_uid_unreadable` is the caller's. No real `Paths` exists yet, so `RootFiles` takes
  `*os.Root` handles; a symlinked folder is the path table's to refuse (fsx, C-01b).
- T-22 (reader registry) is C-01b's gate; T-30's wiring into `tools/gate.sh` is the orchestrator's (request 1);
  until then `TestRepositoryOpeners` runs T-30 in every `go test`.
- No F-05 comparison was run (no capture root run in this part); Python's schedule results in
  `TestConvertSchedule` come from reading `scheduler.py@ad3758c:23-138`.
- Binary size: nothing in `cmd/nmbd` imports these packages yet. The gate verifier of round 1 measured `Load()` plus
  `Defaults()` at about 292 KiB on amd64 and 256 KiB on arm v7 (stripped, `-trimpath`), more than half of brief 5.6's
  450 KiB budget for all of C-01; not reduced in this round (the rows are struct literals; a compact data form is a
  possible saving), for C-01a and C-01b to weigh in their budget.
- `migrate.ConvertSchedule` gives `python_ran` only for the table's forms; for refused texts that Python ran (`5
  perces`, `1a2 min`, `2h`) the notice has none (optional under B24; F-05's goldens record what Python ran).
- `openFailure`'s `ELOOP` branch is reached only in a race (a link planted after the Lstat); the tests reach the
  other branches on the real reader (coverage of `identity` 89.8 %, `openFailure` 60 %).

## 8. Requests to the orchestrator

1. **T-30 in the gate** (O-F04-198): in `tools/analyse.sh`, a step `openercheck` added to the list `all` and the
   usage line, beside `cleancode`:

   ```bash
   step_openercheck() {
   	nmb_build_helper openercheck
   	"$NMB_BIN/openercheck" .
   }
   ```

   (exit 1 on a finding, 2 on a read or parse error; it reads `spec/files/openers.json` and walks the tree without
   `build/` and `dist/`, so the gate's own work folders do not change its result, section 10 gate blocking 2).
2. **privscan allow entries** (F-04.md section 7; `tools/privscan/allow.txt`), needed for `scan:tree` to pass on
   this branch:
   - `ipv4 208.67.222.222 OpenDNS public anycast DNS resolver, Python's default in [network] dns_fallback_servers (config.py@ad3758c:282) kept in spec/config/keys.json; public infrastructure, no personal or site data`
   - `ipv6 2606:4700:4700::1111 Cloudflare's public anycast DNS resolver (the IPv6 of 1.1.1.1), Python's default in the dns lists of [wireguard], [openvpn] and [proxy] (config.py@ad3758c:405, 414, 425) kept in spec/config/keys.json; public infrastructure, no personal or site data`
3. **B11**: a read-only Python entry `python.box_uid` (`/var/lib/nmb/box_uid`) in the path table and in
   `internal/testbed/host.DefaultPython` (F-06), so C-01b can open its folder for `identity.RootFiles`.
4. **`spec/vectors/config/ops.json`** and the op schemas of area `config` once F-07's meta-schemas exist (owner
   C-01); then `speccheck` replaces the envelope checks of `schema/vectors_test.go`.
5. `CHANGELOG.md`, `WORK_STATUS.md`: an entry for this part (shared files).
6. The `Origin` question of section 5 point 2.
7. **Event registry** (brief 10): the event kinds `box_uid_created` (info), `box_uid_unreadable` (warn, once per boot)
   and `box_uid_replaced` (warn, parameter `reason`: `format`, `length`, `charset`; never the old text) for C-07's
   event registry; today they exist only as `identity.EventCreated`, `EventUnreadable`, `EventReplaced` (no
   `spec/events/` exists to write them to).
8. **The box id's writer while the collector is Python** (review round 1, a minor of the contract and the security
   lens): `identity` writes an accepted Python id to `STATE/identity/box_uid` in the mode `writes` whatever the
   collector is, as brief 3.5 step 3 says ("in the mode writes it is written to the native path"); B11(c) and brief
   3.8's last bullet ("the box id's writer follows collector") can be read to forbid that write until the collector
   is native. The copy never makes a new id and Python's client keeps reading its own file, so the reading of step 3
   was kept; `TestBoxUIDOrder` "python taken over, collector on python" pins it. Please decide; the other reading is
   one condition in `takePython` and one test row.

9. dns default form (review round 2): the contract writes `1.1.1.1, 2606:4700:4700::1111` (Python's form);
   `keys.json` writes `1.1.1.1,2606:4700:4700::1111`. Which one is canonical for the written file? Until
   decided, `keys.json`'s form stands.

## 9. Verification on the PC

Per package during the work: `gofmt`, `go vet` (amd64, arm64, arm v7, mips softfloat), `staticcheck -checks all`,
`gocyclo -over 15`, `tools/cleancode`, `go test -count=1`, each fuzz target 15-30 s; `go test -race` once over the
six packages (exit 0); `tools/openercheck .` (exit 0); `tools/hermeticcheck .` finds nothing in these packages.
Round 1 (2026-11-13): the same over the six packages after the fixes (all exit 0; `-race` exit 0; fuzz targets
`FuzzParseKeys` 30 s, `FuzzPythonValues`, `FuzzShorthand`, `FuzzTrustAnswer` 15-20 s, `FuzzParseAllowList`,
`FuzzBoxUIDRead` 20 s: no finding); the full gate result is in section 10.

## 10. Review round 1

The three verifiers' findings (contract, security and gate lens) and what was done; "test" names the test that
failed before the fix (planted with `go test -overlay` on the code, or on a copy of the tree for `keys.json`, and
seen failing once) or, for a new behaviour, failed on the round-0 code.

| Finding | Cause | Fix | Test |
| :--- | :--- | :--- | :--- |
| contract B1, security B1, gate B1: T-30 bypassed by an exported constant, a concatenation, `Sprintf`/`Join` of parts, a byte slice, the Python entries `python.conf`/`.lock`, a `go:embed` file; `mode` never enforced | the scan matched string literals only, the entries listed only the CONFIG ids, `Allowed` ignored `mode` | `openercheck` type-checks the module with `go/types` (stand-in standard library): every constant expression, constants of other packages, constant-initialised package variables, slices of constant characters, the parts of a name in one file, embedded files; Python entries guarded; per-row `entry` (a package names only its rows' entries); a read-only opener's file that names the file holds no write function, flag or method. Run-time building from non-constant parts stays outside (package doc; T-31's recorder and review) | `TestNameBuiltAtCompileTime` (8 cases), `TestReadOpenerMayNotWrite`, `TestEntryOfOwnRowsOnly`, `TestNoFindingForOtherNames`; all failed on the round-0 tool; the security verifier's module (evil1-9) now gives 13 findings, its `nmb.conf.1.<ts>.request` (a version file, not the file) none |
| gate B2: the walk covered `build/` and `dist/` (gate work folders): spurious failures, exit 2 on a locked leftover | `skip` knew hidden, `_`, testdata, vendor and nested modules only | the untracked root folders `build/` and `dist/` are skipped | `TestUntrackedOutputSkipped` (leftover file, `chmod 0` folder); failed before |
| contract B2: `TestAccessKeys` could not see a moved mark | it counted marks and checked writers | the explicit list of 3.9.2 with B3 and B14 | `TestAccessKeys`; the mark moved from `web.port` to `isp.example_values_confirmed` (copy of the tree, regenerated) fails |
| security B2: the security rows were not pinned (12 secret classes, share defaults, `auth_enabled`, `usb_import` failsafe, token type, URL scheme, two writer sets) | tests checked counts, B-decisions' types and writers, not these values; a missing key's value in a vector was never compared with the default | `TestClasses` (13 S, 41 I, the `Secret` fields), `TestSecurityRows`, the vector check compares a missing key with the default, the generator ties `write_rule` to status and writers | the security verifier's 17 `keys.json` faults (regenerated each time): all caught, 15 by a test, 2 by the generator (`scratch c01cfix_mut/keysmut.py`) |
| contract B3: `AdminHashNeeded` hashed the keep mark and invalid values | the inputs were taken as already valid | `PlainPasswordIssue` (3.3 `str(128)`, 3.6) gates the hash: an invalid plain value is never hashed, the hash stays missing (`generated_missing`) | `TestAdminHashNeeded` (11 new cases); the gate dropped (overlay) fails it |
| contract B4: `chrome_android`, `nmb_native` gave `other` | two of Python's ten presets were left out of the list | the ten keys of `USER_AGENT_PRESETS` | `TestUserAgentModeIgnored`; vectors `user-agent-preset-android`, `-nmb-native` |
| contract B5: no import vector for R-PSK, R-PF-LAN, R-CAP, R-WIFI; no cascade; firststart lacked the USB and 3.8.3 restore cases; R-PROXY unexplained | the import cases were written only where the first key looked importable | `rules/{psk,pf-lan,cap,wifi-weak}/import.json`, `import-multi-key-cascade` (R-PF-LAN refuses `gateway_ip`, then R-DHCP the moved range), `firststart-from-usb`, `-restore-merge`, `-after-restore`; the file's `desc` says why R-PROXY, R-COL, R-DD, R-TG, R-LOG, R-PF have none (all access keys); the model runs O-F04-168's algorithm with `pf_ip_in_lan` | `TestRuleVectors`: the cascade, the pf-lan and the cap-zero vector with the refusal left out fail |
| security B3: a nil owner list switched the owner check off | `owners != nil &&` in `checkInfo` | no list accepts no owner | `TestBoxUIDPythonLinkRefused/no_owner_list`; the old condition (overlay) fails it |
| gate B3: no test of the real reader's permission mapping or `WriteNative`'s failure paths | only the fake `Files` was tested | tests on real files; found and fixed on the way: a failed `O_EXCL` create removed a file of that name that was not its own (removal now only after the own create); the temporary name has the pid (`.<name>.<pid>.<random>.tmp`, F-04c 3.9.1) | `TestBoxUIDUnreadableNativeKept`, `TestBoxUIDPythonUnreadable`, `TestBoxUIDWriteFails`, `TestWriteNativeCleansUp`; EACCES mapped to absent and the rename cleanup removed (overlay) fail them |
| minor: `CheckNative` order unproven | no case where the two orders differ | 40 characters in 41 bytes with `é` | `TestCheckNative`; swapped checks fail |
| minor: link tests asserted no reason; SameFile race guard untested | — | reasons asserted; a test-only hook between Lstat and open (`afterLook`) | `TestBoxUIDNativeSymlinkInside`, `TestReadReplacedAfterLook`; Lstat or SameFile removed fails |
| minor: `ParseTrustAnswer` took case variants and duplicates | encoding/json folds case and keeps the last | `exactMembers` token walk (exact names, once, depth 8) | `TestParseTrustAnswer` (7 cases) |
| minor: keysgen took `"ACCESS_KEY"` beside `"access_key"` | duplicates compared exactly | case-insensitive duplicate check | `TestParseRefusesFileFaults/case-variant_member` |
| minor: control characters and line breaks in defaults, enum words, aliases | no text check | `checkTexts` (also failsafe, alternatives, api aliases; U+2028/2029) | 6 `TestParseRefuses` cases |
| minor: `write_rule` not tied to writers | — | `checkWriteRule` | 3 `TestParseRefuses` cases |
| minor: `ScheduleNotice` copied the raw text | — | `shownText`: O-F04-136's escaping and 64 bytes, until C-03's function exists | `TestScheduleNoticeShownText`, `FuzzShorthand` |
| minor: `WriteNative` panicked without a random source | `io.ReadFull` on a nil reader | an error | `TestWriteNativeNoRandom` |
| minor: fuzz coverage | — | `FuzzParseKeys` checks the output's declarations and directives; `FuzzPythonValues`, `FuzzBoxUIDRead`, `FuzzParseAllowList` | ran 20-30 s each, no finding |
| minor: `openers.json` moved `entry` to the top | — | per-row `entry` as O-F04-199; top-level `entries`/`names` stay as the guarded set (section 6 point 6) | `TestAllowListRules` (entry not listed, no entry, second write package, no writer) |
| minor: T-21 checked a fixed key list | — | every text default against a reviewed list | `TestDefaultScan`; a `speedtest.server_name` and a `web.theme` default fail |
| minor: O-F04-145 reasons missing for the DHCP range and three VPN subnets | — | reasons written in `keys.json` | `TestClassPReasons` (6 of 7 failed before) |
| minor: `TestUserAgentModeIgnored` missing; no broken-comment vector | — | the test; `user-agent-broken-comment` | — |
| minor: generated header without input versions, no `go:generate`, `gen` untested | — | header with each input's SHA-256 (section 6 point 7), `go:generate` line, `gen/main_test.go` (coverage 86.1 %) | `TestParseRealFiles` (header form and hashes), `TestRunWritesTheCommittedFile`, `TestRunRefuses` |
| minor: status values not checked against codes.json | — | — | `TestStatusValuesMatchCodes` |
| minor: request 1 not exact | — | rewritten in the gate's form (section 8 point 1) | — |
| minor: event kinds not in a registry | no registry file exists | request 7 | — |
| minor: the box id's write while the collector is Python | brief 3.5 step 3 against B11(c)/3.8 | kept step 3; pinned by a test; request 8 | `TestBoxUIDOrder` row |
| minor: binary size, `python_ran` for refused texts, `identity/` vectors | — | recorded (section 7); the `identity/` set stays C-01a's and C-01b's | — |

Gate (`NMB_GATE_JOBS=1 nice -n 10 tools/gate.sh`, `GOMAXPROCS=2`, on the commit before this section's result):

- First run, 2026-11-13 05:54 UTC on `38bfec8` (`build/gate/20261113T055446Z-gate-562631/`): cut off during
  fuzzing by the session's end (46 entries); one failure, `analyse:gosec` rc 3: G302 on
  `TestBoxUIDWriteFails`'s constant `os.Chmod(dir, 0o500)`. Fixed in `cb81b2f` at its cause: `dropWrite` takes
  only the write bits off the folder and restores the folder's own mode at cleanup (no constant mode, no
  `#nosec`); the openercheck test restores its stat'ed mode the same way. Two `#nosec G302` removed (test-only
  change; `TestBoxUIDWriteFails` and `TestUntrackedOutputSkipped` pass as before).
- Every row of the table above was checked against the tree at `cb81b2f`: each named test, vector case and fix
  is present; nothing was missing.
- Full run, 2026-11-18 14:15 UTC on `cb81b2f`, clean tree (`build/gate/20261118T141553Z-gate-12469/`): **exit 0,
  75 entries, 0 failed**. Ran: prepare, deps, cross builds amd64/arm64/armv7/mips/mipsle (CGO_ENABLED=0), all
  analysers, tests A/B on the PC amd64, C/D under QEMU user mode arm64, E/F under QEMU user mode arm v7, mips and
  mipsle tests compile only, 16 fuzz targets 30 s each on the PC amd64, register check and test, tree and dist
  scans, the gate self-test (15 entries) on a copy of the repository.
- Never ran: tests on mips/mipsle (compile only); any real ARM or MIPS hardware or a QEMU system guest; clock
  shifting; ICMP in the namespace; the history scan (before a push, not per package).

## 11. Review round 2

The contract-lens verifier's findings. "Plant" names the fault that was put in (on a copy of the tree with
`spec_gen.go` regenerated, or with `go test -overlay`) and seen failing the new test once.

| Finding | Cause | Fix | Test | Plant |
| :--- | :--- | :--- | :--- | :--- |
| `proxy.auth_enabled` default `false` not pinned | `TestSecurityRows` had no row for it; `TestGeneratedFileIsFresh` only compares generator and file | the security defaults are pinned against a table in the test (proxy and web auth, the four share keys, `web.terminal_enabled`) | `TestSecurityDefaults` | default `true` in `keys.json`, regenerated: fails |
| `data_cap.decision_<link>` writers (O-F04-164) not pinned | no test read these writer sets | the four keys' writers must be exactly `api bot cli reset revert`; `bootcopy`, `usb`, `restore` refused | `TestDecisionWriters` | `usb` added to `decision_wired`, regenerated: fails |
| T-30: a write row of a non-C-01 owner was refused only by chance | the `second writer` case used a pending row, which other checks refuse first | a case with a non-pending P-06 write row of the store's package | `TestAllowListRules/writer of another owner` | owner check replaced with `case false:` (overlay): fails |
| minor: `containsToken`'s `before` boundary untested | no negative case | negative cases `xnmb.conf`, `a_nmb.conf`, and `nmb.confx`, `nmb.conf.lock` for the end | `TestContainsTokenBoundary` | `before := true` (overlay): fails |
| minor: dns default form | Python writes `1.1.1.1, 2606:4700:4700::1111` (config.py@ad3758c:405, 414, 425, 775, 786, 799); `keys.json` holds `1.1.1.1,2606:4700:4700::1111` | not changed: `keys.json`'s form (no space) is recorded as the native written form; Python's form with the space is the same list once read. The orchestrator decides if the contract's text form must be used instead (section 8 point 9) | — | — |

Gate of round 2 (`NMB_GATE_JOBS=1 nice -n 10 tools/gate.sh`, `GOMAXPROCS=2`), 2026-11-18 on `cac1073`, clean tree
(`build/gate/20261118T174437Z-gate-229591/`): **exit 0, 75 entries, 0 failed**. Same split as round 1: PC amd64 (tests A/B, analysers, 16 fuzz
targets 30 s each), QEMU user mode arm64 (C/D) and arm v7 (E/F), mips/mipsle compile only. Never ran: mips/mipsle
tests, real hardware or a QEMU system guest, clock shifting, ICMP in the namespace, the history scan.
