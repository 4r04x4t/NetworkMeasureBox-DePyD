# pkg/C-01-impl: what this branch delivers (partial step)

This branch is a **partial step** of C-01 (brief section 12). It is not the
whole package and must not be recorded as C-01 done.

Delivered (commits 3eda2c3, d86da9d):

- C-01a, part: `internal/config/ini`, `internal/config/value`, load vectors.
- C-01b, part: load, validation, defaults, the lock, change sets, the
  refusing cross-key rules on save, the atomic locked save, versions,
  access-key events, T-01 across two processes.

Delivered in the C-01a round (commit after 11fd4b8):

- C-01a rest: `internal/config/mask` (`Mask`, `BootCopyText`, `PythonMask`,
  `DriveBody`, `EditedByRecord`, `EditedWithoutRecord`; FuzzMask,
  FuzzPythonMask; vectors `pymask/mask-secrets.json` recorded from Python's
  `mask_secrets`, `bootcopy/mask.json`, `bootcopy/edited.json`),
  `internal/pwhash` (TestPwhash*, FuzzPHC), the per-line tokenizer view
  `ini.Doc.Entries` that masking shares with the reader, and the reader's
  continuation join made linear. C-01a is complete with this round.

- C-01b, durable save: TestSaveDurableOrder (REQ-RM-1176; both folders are
  synced whatever the wiring's rule says), TestSaveKilledAtEveryStep
  (REQ-TS-0143; SIGKILL after each of 8 disk steps), TestRecorderOnlyOwnPaths
  (REQ-TS-0098, REQ-CL-0236), TestPathFromPathsOnly and
  TestNoEnvironmentNoFlag (REQ-RM-1278, REQ-PP-0045); `Options.Ops`.

- C-01b, round 4 groups: revert, timed confirm, pending.json
  (TestRevertRestoresVersion, TestConfirmPendingStoresNoMono,
  TestTimedRevertOnlyPendingKeys); imports, Reset, BeginRestore, channel
  binding, boot-copy take-over at start (TestChannelBinding,
  TestRestoreIdSingleUse, TestImportPartialOrder, TestImportRulesRefuseKeys,
  TestResetRemovesVersions, TestBootCopyTakeOverAtStart, FuzzImport,
  FuzzChangeSet); status and the config.get/status/import verbs
  (TestStatusNoSecretValue, TestIPCImportLimits, TestSecretsNeverLeak); the
  watcher (TestOutsideReplacementCaught, TestWatchInPlaceWaitsOnePoll);
  `bridgemode` with the hourly check (TestBridgeModes, TestBridgeHourlyCheck,
  TestDerivedAdminHash); the box id at Open (TestBoxUIDAtOpen).

- C-01b, round 5 groups: apply restarts, subscribers, base-snapshot conflict,
  event severities (TestApplyRestart, TestApplyFailureReported,
  TestSubscriberNoticesMerge, TestPasswordChangeNotified,
  TestBaseOfOtherRunIsConflict, TestEventsSeverities); bridge-config-read and
  the fewer-keys retry (TestPythonWritesReadThroughRoot,
  TestWatchFewerKeysRetried); the migration save with the trust fold and
  config.bridge_handover (TestTrustFoldAtStart, TestMigrationSave,
  TestBridgeHandover, TestLinePlanReadBack); the debounced boot-copy sync,
  B17 and B19 (TestBootCopySyncDebounced, TestBootCopyTakeOverEditedLinesOnly,
  TestUnreadableKeptAside); the other 6.3 rows (TestRuntimeValuesNeverWritten,
  TestResetReadable, TestWriterRestrictions, TestWriterCollectorRefused,
  TestEnumsCheckedOnRead, TestMaskUsesClassColumn, TestSchemaNotSetMarks,
  TestNoExampleCopied, TestBadValuesLoggedEverywhere, TestChangelogItems,
  TestEveryKeyHasManualEntry, TestBootPartitionFromLayout,
  TestAddressChecksUseClassifier).

- Fix round (verifiers): the store vectors of brief 6.1 below
  `spec/vectors/config/` (load/, types/, mark/, save/, import/, revert/,
  migrate/, bridge/, identity/, pyread/, bootcopy/no-fallback,
  bootcopy/edited-then-api-change) and the runners in
  `internal/config/storevectors*_test.go`, which run every save, import,
  revert, migrate, bridge, identity, open, type, watch, takeover and pyread
  vector (the C-01c rules/ and keys/ ones included) against the real store;
  `TestEveryVectorOpHasRunner` fails on an op without a runner. Load
  evaluates the cross-key rules (KF-0294; the load gap list is gone).

- Last round: `load/control-in-names` (op status: names escaped by
  O-F04-136), `bootcopy/ini-ignored`, `bootcopy/after-restore` (op
  restore), `migrate/owner-handover`, `aliases-written`,
  `read-before-writer`, `bridge-saves-repeated` (op switches),
  `removed-keys-python-writes`, `admin-hash-derived`,
  `save/version-name-collision` (op versions; version names now carry a
  six-digit seq), `save/group-not-member`; pyread goldens for the save,
  migrate and bootcopy mask outputs, made with F-05's Debian 13 root
  (`build/pyref/root-debian13`, Python 3.13.5, run directly, no system
  guest; the version is in each vector's provenance); `arch/digest.json`
  with TestArchDigest, which passes on amd64 and under qemu-aarch64-static
  and qemu-arm-static (arm64, armv7), so the load/ and save/ results are
  byte-identical.

- Fix round 2: the F-04a 6.2 / brief 6.1 names the verifiers found missing
  (load/: empty-section-name, indented-header, unreadable-reset,
  bad-values-every-key with TestBadValuesEveryKey over every key, percent,
  web-port-invalid, python-example, colon-delimiter, crlf, default-section,
  duplicate-key, empty-key, indented-comment, inline-hash, long-line,
  missing, multiline-value, no-delimiter, section-case, section-spaces,
  unknown-key-kept; types/cron-invalid; bootcopy/: edited-while-running,
  owner-takeover, masks-every-secret, round-trip, restore-no-marks,
  empty-secret, empty-personal, refused-key). The vectors found and the
  round fixed: cron steps of 0 and out-of-range fields were accepted; the
  mark in user_agent was taken as a custom agent; an empty generated key
  gave `type` instead of `generated_missing`; boot-copy-sync's "edited"
  answer was not shown.

Open: nothing in C-01's scope, except what is declared here. Proof:
`TestBriefVectorsExist` (internal/config/briefvectors_test.go) extracts
every `group/name` that docs/briefs/C-01*.md and F-04a.md section 6.2 cite
(single names, the `group/` (`a`, `b`) form and the 6.2 list form) and
fails when one has no vector file, folder or id and is not declared below.

Deviation noted: the import rule algorithm refuses the changed keys of a
broken rule even when the current file already broke it; the brief's
O-F04-168 text says such a rule "refuses nothing". The C-01c vectors
`rules/import-multi-key` and `rules/guest-psk/import` pin the stricter
reading, which the store follows; the brief text should be aligned (B24).

Declared, not a vector:

- `load/invalid-utf8`, and `load/reader-codes` for a line that is not UTF-8: F-07's vector format is
  JSON text and has no byte form, so the case is the Go test
  TestLoadNonUTF8Line (internal/config/arch_test.go). It becomes a vector
  when F-07 adds a byte form.

Declared tier skip:

- TestOutsideReplacementOwnerRoot (the owner case of O-F04-251) needs root to
  give the file another owner: `tier.Need(tier.Netns, feature box, users)`;
  it is skipped with an NMB-NOT-RUN line in a unit run.
- Noted dependency, not a skip: TestAddressChecksUseClassifier proves C-01's
  checks go through one classifier file (`value/addrclass.go`); C-05's shared
  classifier does not exist in this tree yet, so that file holds the checks
  until C-05 lands.
