# nmb-wifi

The Wi-Fi uplink of the NMB router image (TP-Link TL-WR1043ND v1; brief RT-1043u 4.3 and 4.6, package
RT-1043u2): it stores the network name, the passphrase and the country of the one Wi-Fi network the router
joins as a client (station), and switches the station on and off. The router is never an access point.
`nmb-wifi` is a busybox shell script in `/usr/sbin`, run by root over ssh; it is never run at boot or from a
hook, and `nmbd` never starts it. It has run in a copy of the image's root file system under the PC's QEMU
user mode (`tools/router/wifi-selftest.sh`) only; it has not run on a router.

## Usage

The block below is the exact output of `nmb-wifi --help`. `tools/router/wifi-selftest.sh` compares the two
byte for byte (case `help-equals-doc`), so this entry and the program cannot disagree.

<!-- usage -->
```text
Usage: nmb-wifi set --country CC | on | off | clear | status | --help

The Wi-Fi station of the NMB image: it joins one WPA2 network as a client.
It is never an access point. Run as root over ssh.

  set --country CC  store the network name and the passphrase and switch the
                    station on. CC is the country the unit is used in, two
                    capital letters. Standard input: line 1 the network name,
                    line 2 the passphrase; on a terminal both are asked for
                    and the passphrase is not shown. Prints "connected" or,
                    after 40 seconds, "not-connected"; the credentials are
                    kept in both cases.
  on                switch the station on with the stored credentials
  off               switch the station off; the credentials are kept
  clear             switch the station off and delete the network name, the
                    passphrase and the country
  status            print the state in fixed words; never the network name,
                    the passphrase or an address
  -h, --help        print this text and exit

The network name and the passphrase are never taken from the command line.
Network name: 1 to 32 bytes, no control character. Passphrase: 8 to 63
printable ASCII characters, or 64 hexadecimal digits.

Exit status: 0 done (set: also when not-connected), 1 refused or failed,
2 wrong usage (nothing is read from standard input then).
```
<!-- /usage -->

## Commands

### `nmb-wifi set --country CC`

Reads two lines from standard input: line 1 the network name, line 2 the passphrase. On a terminal it asks
for both and the passphrase is not shown. `CC` is the country the router is used in (two capital letters);
it sets the radio's regulatory domain and is stored only on the router, never in the repository or the
image. Checks, before anything is written:

- network name: 1 to 32 bytes, no byte below 0x20 and not 0x7F (UTF-8 names are allowed);
- passphrase: 8 to 63 bytes, each 0x20 to 0x7E, or exactly 64 hexadecimal digits;
- exactly two lines (a last line without its line feed counts), no NUL byte, at most 128 bytes in all.

Then it writes them into `/etc/config/wireless` with one `uci batch` on standard input, switches the
supplicant service (`/etc/init.d/wpad`) on and starts it, switches the radio on (`wifi up RADIO`), waits up
to 40 seconds and prints `connected` or `not-connected`. The credentials are kept in both cases: an access
point that is off now is joined later by the supplicant itself. Log line: `nmb-wifi: credentials set`.

From the owner's PC, with FILE (two lines, mode 0600) kept outside the repository:

```sh
ssh -l root ROUTER nmb-wifi set --country CC < FILE
```

or `ssh -t -l root ROUTER nmb-wifi set --country CC` and type at the prompts.

### `nmb-wifi on`

Switches the station, the radio and the supplicant service on with the stored credentials. Refused (exit 1)
when no name, passphrase or country is stored. Prints `radio: on`. Log line: `nmb-wifi: radio on`.

### `nmb-wifi off`

Switches the radio off, stops the supplicant service and switches it off; the credentials stay stored. Removes
the supplicant's working file in RAM (`/var/run/wpa_supplicant-wlan0.conf`). Prints `radio: off`. Log line:
`nmb-wifi: radio off`.

### `nmb-wifi clear`

As `off`, and deletes the network name, the passphrase and the country. Prints `credentials: absent`. Log
line: `nmb-wifi: credentials cleared`.

### `nmb-wifi status`

Prints fixed words and numbers only, one per line; never the network name, the passphrase or an address:

```text
credentials: present|absent
radio: on|off
service: on|off
link: connected|not-connected
signal_dbm: N        (only when the radio reports it)
freq_mhz: N          (only when the radio reports it)
address: yes|no
```

`connected` means associated and the WPA2 handshake done (the access point's entry is authorized).

## Exit status

0 done (for `set` also when `not-connected`: the output says it), 1 refused or failed (one line on standard
error naming the rule, never the value), 2 wrong usage (the usage text follows; nothing was read from
standard input). Every other argument, including anything after `--country CC`, is wrong usage: nothing typed
on the command line is ever taken as a name or a passphrase.

## What it changes, and what never

Changes: `/etc/config/wireless` (the first radio's section and the station section `nmb_uplink` only), the
start links of `/etc/init.d/wpad`, and the radio through `wifi up` / `wifi down`. Never: `network`,
`firewall`, `dropbear`, `system`, the network service, `reload_config`, a reboot. So no input, right or
wrong, can change the cable side, the fixed address of `lanfix` or ssh.

Before the first write `/etc/config/wireless` must be a plain file of root, not a link; it is made 0600. One
run at a time (a lock in `/var/run`); a second run at the same time is refused. It refuses to run under a
shell trace (`sh -x`, `SHELLOPTS=xtrace`), under allexport (`sh -a`, `SHELLOPTS=allexport`) and when not
run by root, and it removes every variable of the caller's environment but `PATH` before it starts a
program.

An interruption (Ctrl-C, `TERM`, `HUP`) before the new settings are written ends with `nmb-wifi:
interrupted: nothing was changed`; one after they are written, before they are applied, ends with
`nmb-wifi: interrupted: the new settings are stored but not all applied; the same command again, or a
reboot, applies them`. Both exit 1.

`off` and `clear` also work on a station section that names no radio, or one that is not there: the station
is switched off and the name and passphrase are deleted; no radio section is touched then.
`status` and the Wi-Fi hook read the file as it is in flash: changes someone left waiting in `/tmp/.uci`
are not taken for the state.

The Wi-Fi hook `/etc/hotplug.d/ieee80211/20-nmb-wifi-sta` keeps the supplicant service's switch in line with
the settings at every boot, and `91-nmb-uplink` does the same when a sysupgrade that keeps the settings
runs it again: on when the station names an existing radio, neither of the two is switched off
(`disabled '1'` or `'true'`, the two words netifd reads as true; any other word it ignores), and the
station has a network name and a passphrase; off otherwise. Both use the one rule
file `/usr/libexec/nmb-wifi-state`. The hook also deletes, at every boot, every Wi-Fi interface section but
the station that is not a station (the access point a radio found later comes with).

## Where the secrets rest

- `/etc/config/wireless` on the flash, root 0600. It survives reboots and a settings-keeping sysupgrade, and
  it is in every settings backup (`sysupgrade -b`): treat such a backup as a secret. A factory reset
  (`firstboot`) removes it.
- Known limit KL-1: while the radio is on, OpenWrt's own script writes the supplicant's working file
  `/var/run/wpa_supplicant-wlan0.conf` in RAM with the name and the passphrase, readable by every local user
  (the supplicant runs as user `network` and must read it). `off` and `clear` remove it. `ubus call
  network.wireless status` shows the passphrase to root.
- A station that searches for its network sends the name on the air.

## What the small supplicant cannot do

`wpa-supplicant-mini`: WPA2-PSK only. No WPA3 (SAE), no OWE, no 802.1X/EAP, no WPS. A main router set to
"WPA2/WPA3 mixed" works through its WPA2 half; "WPA3 only" does not. Whether protected management frames
work is not known (brief RT-1043u UNC-4).
