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

Not complete. Open items of brief 6.1 (vectors not yet written):

- `load/control-in-names`; a `load/reader-codes` case for a line that is not
  UTF-8 (a JSON vector cannot carry such bytes: it needs a byte form of the
  vector format, F-07);
- `bootcopy/ini-ignored`, `bootcopy/after-restore`;
- `migrate/owner-handover`, `migrate/aliases-written`,
  `migrate/read-before-writer`, `migrate/bridge-saves-repeated`,
  `migrate/removed-keys-python-writes`, `migrate/admin-hash-derived` (the
  behaviour of the last is tested by TestDerivedAdminHash);
- `save/version-name-collision`, `save/group-not-member`;
- `pyread/` goldens of the bootcopy/ and migrate/ outputs, and the goldens
  were made with the PC's Python 3.12.3, not F-05's Debian 13 Python 3.13.5;
- `arch/`: the load/ and save/ sets byte-identical on amd64, arm64, armv7
  (needs the qemu-user runs of the gate).

Declared tier skip:

- TestOutsideReplacementOwnerRoot (the owner case of O-F04-251) needs root to
  give the file another owner: `tier.Need(tier.Netns, feature box, users)`;
  it is skipped with an NMB-NOT-RUN line in a unit run.
- Noted dependency, not a skip: TestAddressChecksUseClassifier proves C-01's
  checks go through one classifier file (`value/addrclass.go`); C-05's shared
  classifier does not exist in this tree yet, so that file holds the checks
  until C-05 lands.
