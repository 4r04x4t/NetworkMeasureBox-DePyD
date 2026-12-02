# packaging/

Debian and OpenWrt packages and the images built from them. Filled by P-10 and P-11.

| File | Is |
| :--- | :--- |
| `systemd/nmbd.service` | the unit of the native measuring daemon of the full profile (P-10a); the tests of `internal/fulld` hold its rules |
| `sysusers.d/nmbd.conf` | the system user `nmbd` the unit runs as; id 372 is asked for |
| `nmbd-ping-range.sh` | install step, as root: gives the group of user `nmbd` the ping socket only when the kernel's default range gives it to nobody; never widens the range to everyone, never changes a range that was set; its cases are `tools/general/ping-range-cases.sh` |

Nothing here is installed by a script yet (P-11). The install order is: the binary to `/usr/bin/nmbd`,
`systemd-sysusers`, `nmbd-ping-range.sh`, then the unit. No file here names another unit of the box, a
packet filter or a file of its network set-up (`TestPackagingNeverTouchesSSH` holds that): installing the
package must never touch the remote access to the box. `nmbd --daemon` of the full build refuses to start
until `internal/sandbox` has seccomp allow lists for amd64, arm64 and arm (P-10a-1), so the unit is
not to be enabled before that.
