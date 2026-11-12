# Planted register (test data of goldenfile; made-up entries in the register's format)

### KF-0901: A planted fault of the harness

- Area: Harness
- What went wrong: The planted code   did a thing	twice.
- Correct behaviour: The planted code does the thing once (brief F-05 section 4).
- Source: tests/golden/goldenfile/testdata/register-planted.md
- Python fix commit: none
- Package that proves it: X-91 (also Y-92, Z-93a)
- Spec vector: none yet (F-07)
- Native test, Go: none yet
- Native test, C: none yet (step 2)
- Status, Go: open
- Status, C: not started
- Status, Python: open

### KF-0902: Another planted fault, measured in µs

- Area: Harness
- What went wrong: The second planted value was 5 °C off.
- Correct behaviour: The value is exact.
- Source: tests/golden/goldenfile/testdata/register-planted.md
- Python fix commit: none
- Package that proves it: Y-92
- Spec vector: none yet (F-07)
- Native test, Go: none yet
- Native test, C: none yet (step 2)
- Status, Go: open
- Status, C: not started
- Status, Python: fixed
