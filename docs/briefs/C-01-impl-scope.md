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

Not delivered (follow-up packages needed; tests named in brief 6.3 and 12):

- C-01b rest: revert,
  timed confirm, pending (TestRevertRestoresVersion REQ-TS-0194,
  TestConfirmPendingStoresNoMono, TestTimedRevertOnlyPendingKeys); imports
  and Reset (TestChannelBinding C01-R10, TestRestoreIdSingleUse,
  TestApplyFailureReported, TestResetRemovesVersions,
  TestBaseOfOtherRunIsConflict, FuzzImport, FuzzChangeSet); status and IPC
  verbs (TestStatusNoSecretValue, TestIPCImportLimits); TestSecretsNeverLeak;
  the watcher; `bridgemode` with the hourly check (TestBridgeModes,
  TestBridgeHourlyCheck, REQ-RM-1285); box id: TestBoxUID* exist in
  internal/identity from C-01c (REQ-RE-0169); the store's call of it at
  Open is not wired.
