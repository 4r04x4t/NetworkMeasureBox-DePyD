# packaging/

Debian and OpenWrt packages and the images built from them. Filled by P-10 and P-11.

| File | Is |
| :--- | :--- |
| `systemd/nmbd.service` | the unit of the native measuring daemon of the full profile (P-10a); the tests of `internal/fulld` hold its rules |
| `sysusers.d/nmbd.conf` | the system user `nmbd` the unit runs as |
| `sysctl.d/90-nmbd-ping.conf` | the ping socket range the probe needs, for distributions that do not set it |

Nothing here is installed by a script yet (P-11). `nmbd --daemon` of the full build refuses to start
until `internal/sandbox` has seccomp allow lists for amd64, arm64 and arm (P-10a-1), so the unit is
not to be enabled before that.
