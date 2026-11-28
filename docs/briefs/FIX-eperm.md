# FIX-eperm: a send the router itself refused is line loss

Owner decision 2026-11-28 (after real device test 8): `sendto` EPERM (e.g. a local nft output drop) counts as
line loss like ENETUNREACH: `lost_unsendable`, so it can open an outage. Fault KF-0510.

## Before (8d718a3)
EPERM was in brief M-01 3.5's "not measured" row (a † proposal of that brief, not an owner decision and not a
Python port). On the device: `probe_send_failed errno eperm`, then `probe_not_measuring` after 5 s, every request
`not_measured`, no outage.

## Python reference
`nmb/probe/engine.py@ad3758c:225-230`: every OSError of `sendto` (EPERM among them) is a lost sample counted
toward consecutive loss. Python agrees with the new rule for EPERM; it differs (native is stricter) for the
local faults below, which stay not measured (REQ-TS-0075).

## Classes after this change (spec/vectors/probe/send-classify.json, op `send_classify`)
| errno of `sendto` | class |
| :--- | :--- |
| ENETUNREACH, EHOSTUNREACH, ENETDOWN, EHOSTDOWN, ENODEV, EADDRNOTAVAIL | lost_unsendable (unchanged) |
| EPERM | lost_unsendable (changed, was not_measured) |
| EACCES, EINVAL, EMSGSIZE, ENOBUFS, EAGAIN, ENOMEM, any other | not_measured (unchanged) |
| socket cannot be opened (EACCES/EPERM from the group range, EMFILE), option or bind failed | not measured, `probe_unavailable` (unchanged; internal/probe/sock) |

Note: EPERM at socket creation (sock.go) is unchanged: it means the box cannot measure, not that a send was
refused.

## Tests
- TestSendClassifyVectors (internal/probe/engine): every vector of send-classify.json.
- TestSendErrors (internal/probe/engine): EPERM now in the lost row.
- TestDaemonLocalRefusalOpensOutage (internal/routerd): all sends EPERM -> no outage at 14 s, outage open at 16 s
  (checkOpen of TestDaemonRecordsOutage), no `probe_not_measuring`, closed by the first answer.
- TestDaemonNotMeasuring, TestMinuteWithoutSamplesIsAbsent: the local fault is now ENOBUFS.
- Plants: EPERM removed from unsendableErrnos -> the three tests above fail; ENOBUFS added -> the vector test fails.
