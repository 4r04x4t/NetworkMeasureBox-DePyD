# Checking a signed report

Every SLA dossier (HTML) the box gives out through the Web UI or the Telegram bot `/report`, and every CSV file of
the Web UI's report page, is signed by the box (brief R-03 4.13, B4). The signature lets a reader check two things: the file was made by a box that holds
a given key, and not one byte of it was changed after that.

## How it works

- The first time a report is made, `nmbd` makes the box's own Ed25519 key in its state folder
  (`/var/lib/nmbd/report-sign.key`, user `nmbd`, mode 0600). The key never leaves the box: it is not in the
  settings backup, a log line, a report or a CSV.
- The dossier's footer names the key's fingerprint (`SHA256:…`). The signature itself is the file's last line:
  an HTML comment in a dossier, a line starting with `#nmb-signature` in a CSV. Spreadsheet programs show that
  line as a last row; delete it only in a copy.
- When the key cannot be made or read, the file is sent unsigned and the footer says "This file is not signed".

## Checking a file

On any computer with `nmbd` (no root needed):

```
nmbd --verify-report nmb-dossier_box-1_20261201T0000Z_20261202T0000Z_en.html
```

`GOOD: signed with key SHA256:…` (exit 0) means the file is unchanged since the box with that key signed it.
`BAD: …` (exit 1) means it was changed, or carries no signature. A detached signature (the signature line in a
separate file) is checked with `nmbd --verify-report FILE SIG`.

A good signature only proves which key signed the file. Anyone can make a key of their own, so compare the
fingerprint with the one in a report you took from your box yourself (Web UI or bot), and write it down once.

## Not covered yet

- The key is not shown in the Web UI's settings or in `nmbd --status`; the footer of a report is where it is seen.
- There is no key change or revocation; a reflashed or reset box makes a new key.
