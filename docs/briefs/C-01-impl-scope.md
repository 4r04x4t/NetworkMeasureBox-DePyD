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

Open: nothing except declared tier skips.

- TestOutsideReplacementOwnerRoot (the owner case of O-F04-251) needs root to
  give the file another owner: `tier.Need(tier.Netns, feature box, users)`;
  it is skipped with an NMB-NOT-RUN line in a unit run.
- Noted dependency, not a skip: TestAddressChecksUseClassifier proves C-01's
  checks go through one classifier file (`value/addrclass.go`); C-05's shared
  classifier does not exist in this tree yet, so that file holds the checks
  until C-05 lands.
