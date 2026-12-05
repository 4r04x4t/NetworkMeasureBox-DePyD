# spec/config/

The configuration contract of `nmb.conf` in machine-read form (F-04a section 5; brief C-01 section 12, part
C-01c). Every code base builds its key table from these files; the Go table is generated
(`internal/config/schema/spec_gen.go`, generator `internal/config/schema/gen`) and the gate fails when the
committed output differs from a fresh run (F04a-R24).

## Files

| File | Holds | Owner |
| :--- | :--- | :--- |
| `keys.json` | every key of `nmb.conf` (252) and the known and reserved sections | F-04a 3.5 (contract); C-01 writes it |
| `rules.json` | the cross-key rules of F-04a 3.9.3 and R-PSK, R-GUEST-PSK, R-PF-LAN (C-01 brief section 9) | as above |
| `codes.json` | the codes of F-04a 3.9.1, the codes C-01 adds, and the code lists the store writes | as above |
| `weak-values.json` | values never accepted as a password (KF-0076) | as above |
| `migrate-schedule.json` | the schedule shorthand table of F-04a 3.11.5, read only by the migration | C-01 |
| `migrate-example.json` | the example's `[isp]` placeholders of decision Q2 (C-01 brief 3.11) | C-01 |
| `default-addresses.json` | T-21's ranges and the public service addresses the defaults use (O-F04-201) | C-01 |

`format.md`, `types.md` and `operations.md` (F-04a section 5) are not written yet: they are the prose of C-01a
(dialect, types) and C-01b (operations). The vectors are in `spec/vectors/config/`.

## Changing these files (O-F04-130)

Every `nmb.conf` key, those of the reserved sections `[sandbox]`, `[remote_hub]` and `[addons]` included, follows
F-04a 2.4: a key, type, default, class, writer list or rule changes only through a contract change with the
orchestrator, first here and with a vector that shows it. The registry rule of F-04.md 1.7 (a package adds entries
to its own registry) does not cover keys. C-01's own registry entries (codes, code lists, status members, notices)
follow 1.7 and are reviewed by the integrator.

## `keys.json`

`{"$schema", "format", "desc", "keys": {<section>.<key>: row}, "sections": {<section>: row}}`.

A **key row** has these members (absent optional members take the value in brackets):

| Member | Meaning |
| :--- | :--- |
| `type` | `bool`, `int`, `float`, `str`, `enum`, `any` (a removed key: any text is read, nothing checked), `list<T>` with `T` a type name or `enum`, `json:<schema>`, or a named type of `spec/types.json` (`ifname`, `host`, `hostport`, `ip`, `ipv4`, `ipv6`, `ipv4mask`, `cidr4`, `cidr6`, `mac`, `port`, `url`, `email`, `cron`, `lease`, `time`, `path`, `phc`, `psk`, `ssid`, `user64`, `lang`, `file_name`, `dns_label`, `chat_id`, `user_agent`, `pppoe_service`, `telegram_token`, `dyndns_token`, `tailscale_key`) |
| `min`, `max` | numeric limits of `int`, `float` and `port` (for `list<...>` the limits of each item) |
| `minlen`, `maxlen` | length limits in bytes of UTF-8 (`maxlen` of a list: the whole value) |
| `minitems`, `maxitems` | item count limits of a list (`minitems` absent: an empty list is valid) |
| `allowed` | the words of an `enum` (or of `list<enum>`), in their written form |
| `aliases` | read forms that map to a word of `allowed` (F-04a 3.11.2), any case |
| `alternatives` | literal words valid beside the type, each with the value it means: `[{word, means}]` (`means` `""` = not set) |
| `empty_allowed` | (false) `""` is valid beside the type and means "not set" (or "detect", with `default_rule: detect`) |
| `unknown_items` | (`refuse`) for lists: `drop` drops an invalid item with a warning instead of refusing the value |
| `separators` | (`[",", ";"]`) read separators of a list; white space always separates too (no item type admits it; SCHEDFIX2); the written separator is always `,` |
| `schemes` | URL schemes a `url` key takes (O-F04-133) |
| `cidr_form` | `interface` (host bits kept as written) or `network` (host bits zero) (O-F04-154) |
| `prefix_min`, `prefix_max` | prefix length limits of a `cidr4`/`cidr6` or `ipv4mask` key |
| `checks` | further checks by name, below |
| `default` | the effective value when the key is missing or invalid, as canonical `nmb.conf` text |
| `default_rule` | instead of `default`: `generated` (made at first start; missing or invalid: no effective value, status `generated_missing`, F-04a 3.5.27) or `detect` (the effective value is `""`, detect at run time) |
| `failsafe` | (the default) the effective value while the file is unreadable (F-04a 3.4.2) |
| `class` | `plain`, `personal` or `secret` (F04a-R13; the one class list) |
| `status` | `active`, `alias`, `removed` or `compat-ignored` |
| `alias_of` | the canonical key of an alias (F-04a 3.11.2) |
| `writers` | the channels that may change the key (F-04a 3.9.2), below |
| `access_key` | (false) an access key of F-04a 3.9.2: writers within `api`, `cli` and the named exceptions; a change gives `config_security_change` |
| `write_rule` | the store's own writes of a key no channel writes (O-F04-182): `migration_only` (`[web] admin_password`, 3.11.4; a compat-ignored key with writers exactly `migration`) and `removed_with_user_agent_or_bridge_form` (`[speedtest] user_agent_mode`, 3.5.8; a removed key with writers exactly `api`, `cli`, `migration`); the generator refuses any other pairing |
| `apply` | `live` or `restart:<component>` (F-04a 3.5.26) |
| `confirm` | `none` or `timed` (F-04a 3.5.26) |
| `own_action` | (false) a change opens a C-07 own-action window (F-04a 3.14) |
| `owner` | the package that implements the key's effect (T-22) |
| `doc` | translation key base `config.<section>.<key>` (`.label`, `.help`; F-04f 4.2.2) |
| `python` | the Python source reference of the key, or `none` for a native key |
| `proposed` | (false) a limit marked † in F-04a: the owner confirms it in its brief |
| `api_name`, `api_aliases` | the member name in Python's flat `GET /api/config` map and the other names `POST /api/config` takes (F-04e 4.9; `web/server.py@ad3758c:3790-4196`); absent where the key is not in that map |
| `desc` | English, for people; a key of a person's own addresses that stays class P says why (`class P: ..., a generic default (O-F04-145)`) |

No value text (`default`, `failsafe`, `allowed`, `aliases`, `alternatives`, `api_aliases`) holds a control character
(U+0000-U+001F, U+007F-U+009F) or a line break (U+2028, U+2029 too; F-04a 3.3), and no object holds a member name
twice, in any case (encoding/json would match a case variant and keep the last one): the generator refuses both.

**Writers.** Channels: `api`, `cli`, `bot`, `bootcopy`, `usb`, `restore`, `firststart`, `migration`, `system`,
`revert`, `reset`, `collector` (code list `config_channel`). An active key without a restriction lists every channel
but `collector`, which never writes a setting. `revert`, `reset` and a whole-file restore (`ImportWhole` with a
restore id) skip the per-key writer check but never the type check (F-04a 3.9.2, O-F04-001, O-F04-191); a partial
import with channel `restore` is checked like any other channel. An alias is written by the store with its canonical
key and lists no writer; a compat-ignored key is never written by native code (it lists none, or the `migration`
channel of its `write_rule`); a removed key lists `api` and `cli`, the channels of the owner's explicit `Remove`
(F-04a 3.10.1), and `[speedtest] user_agent_mode` also `migration`, the channel of its bridge form (3.5.8).

**Checks** (the named type does its own checks first):

| Check | Meaning |
| :--- | :--- |
| `name_chars` | only ASCII letters, digits, `.`, `_`, `-` |
| `country_alpha2` | two ASCII letters, read in any case, written upper case |
| `country_data` | a country data file of C-10 exists for the code |
| `zone_chars` | only `A-Z a-z 0-9 _ + / -` |
| `zone_known` | the zone is in the platform's zone database (F-04d 4.9.1) |
| `unicast_host` | a unicast host address: never in `0.0.0.0/8`, `127.0.0.0/8`, `224.0.0.0/4`, `240.0.0.0/4` or `255.255.255.255` (code `range`; O-F04-011) |
| `private_v4` | inside RFC 1918 or `100.64.0.0/10` (C-05's one address classifier, KF-0317) |
| `ula` | inside `fc00::/7` |
| `not_network_address`, `not_broadcast_address` | not the network or the broadcast address of the value's own prefix |
| `network_address_24` | the network address of its `/24` |
| `not_weak` | not on `weak-values.json` (code `weak_value`) |
| `wifi_country` | `00` or two ASCII letters, any case, written upper case |
| `printable_ascii` | only 0x20-0x7E |
| `no_double_quote` | no `"` |
| `characters_12_256` | 12-256 characters (Unicode code points) |
| `no_surrounding_space` | no white space at either end |
| `addon_id` | P-09's add-on id grammar `[a-z0-9][a-z0-9-]{0,31}` |
| `addon_installed` | an installed add-on (P-09's registry, checked on read and on write) |
| `remote_log_target` | `syslog+udp://`, `syslog+tcp://` or `syslog+tls://` followed by a `hostport` |
| `matches_provider` | a `dyndns_token` of the form its `[duckdns] provider` takes |

## `rules.json`

One object per rule: `id`, `code` (`rule:<id>`), `effect` (`refuse` or `warn`), `keys` (every key of the rule; an
import refuses the keys of a broken `refuse` rule that it changed, O-F04-168), `when` (all must hold for the rule to
apply; empty = always), `require` (all must hold, else the rule is broken), `load` (what a broken rule does on load),
`source`, `desc`. A condition is `{key, op, value?, other?}` with `op` one of `eq` (canonical text equal to `value`),
`ne`, `set` (not `""` and not the empty list), `le` (the value of `key` is not above that of `other`, compared by the
key's type), `ne_key` (differs from `other`'s value, both non-empty and not `auto`); or `{check, keys}` with a named
check implemented by every code base: `dhcp_range_in_lan`, `gateway_outside_range`,
`guaranteed_not_above_contract` (both above 0), `pf_no_overlap`, `pf_not_box_port` (N-11 gives the box's open
ports), `not_weak`, `uses_ookla`, `cap_needs_number` (`decision = cap` needs the number), `raw_psk` (exactly 64 hex
digits), `guest_psk_fits_security`, `pf_ip_in_lan`.

## `codes.json`

`codes`: per code its translation key `config.error.<code>`, `severity` (`error`, `warn`, `info`), `kind` (`issue`,
or `notice` for an entry of the status member `notices`), `details` (the parameter names). `lists`: the code lists
the store writes (`config_channel`, `config_version_reason`, `config_revert_reason`, `box_uid_status`,
`box_uid_replaced_reason`, ...).

## Open format questions

`spec/meta/` does not exist yet (F-07 is not merged), so the `$schema` names of these files are proposals, and so
are the members F-04a section 5 does not list: see `docs/briefs/C-01c-notes.md` section *Open format questions*.

## Changelog items: keys the native version no longer uses (F-04a 3.13, REQ-RM-1241)

P-13 copies this list into the changelog with the code. `TestChangelogItems` (internal/config) fails when a key of
`keys.json` with status `removed` or `compat-ignored` is missing here.

| Key | Status | What the native version does |
| :--- | :--- | :--- |
| `[logging] file_path` | compat-ignored | read and ignored; C-03 takes the log location from the platform part |
| `[speedtest] user_agent_mode` | removed | one warning and the status field `user_agent_mode_ignored`; the bridge word `nmb_identity` gives neither |
| `[system] data_dir` | compat-ignored | read and ignored; the native layout comes from the platform part (REQ-RM-1278) |
| `[system] log_dir` | compat-ignored | read and ignored; no reader in Python either |
| `[system] run_dir` | compat-ignored | read and ignored; the run folder comes from the platform part |
| `[system] sqm_algorithm` | removed | an existing line is kept, never written into a file that lacks it |
| `[traffic_gate] cooldown_sec` | removed | read and ignored (REQ-CL-0432) |
| `[traffic_gate] sample_window_sec` | removed | read and ignored (REQ-CL-0432) |
| `[web] admin_password` | compat-ignored | read once to migrate into `admin_password_hash`; written only by the store's migration step |
| `[web] terminal_enabled` | compat-ignored | read and ignored; the browser terminal's switch-on is P-05's state, not a setting |
