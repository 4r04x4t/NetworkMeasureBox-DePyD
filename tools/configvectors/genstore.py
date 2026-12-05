"""Generate the C-01 store vectors (brief 6.1) below spec/vectors/config/. Expectations are written
by hand from F-04a and the brief; the Go runner internal/config/storevectors_test.go runs them
against the real store. pyread goldens come from Python's configparser (strict, no interpolation)."""
import configparser, json, os, sys

out = sys.argv[1]
PROV = {"added": "2026-11-30", "by": "C-01", "source": "written"}
M = "__KEEP_CURRENT__"
BASE = "[network]\nwifi_psk = x7x7x7x7x7x7\n[speedtest]\nautomated_engine = cloudflare\n"
files = {}


def vec(group, name, op, desc, inp, outp, extra=None):
    expect = {"output": outp}
    if op in ("save", "import"):
        outp = dict(outp)
        if "error" in outp:
            expect = {"error": {"code": outp.pop("error")}}
            if outp:
                expect["output"] = outp
            else:
                expect.pop("output", None)
        else:
            expect = {"output": outp}
        if op == "import":
            inp = dict(inp)
            inp["current"] = inp.pop("file")
            if "refused" in outp:
                outp["refused"] = [{"code": c, "key": k} for k, c in sorted(outp["refused"].items())]
    v = {"desc": desc, "expect": expect, "id": "config.%s.%s" % (group, name), "input": inp,
         "provenance": dict(PROV)}
    if extra:
        v.update(extra)
    files.setdefault((group, name, op), []).append(v)


def ch(key, value=None, op="set"):
    c = {"key": key, "op": op}
    if value is not None:
        c["value"] = value
    return c

# ---- load/ (C-01a) -------------------------------------------------------------------------
vec("load", "bom", "load", "a byte order mark is removed with an issue (KF-0219)",
    {"file": "﻿[web]\nport = 8081\n"},
    {"issues": [{"code": "bom_removed", "key": "", "line": 1}], "values": {"web.port": "8081"}},
    {"kf": ["KF-0219"]})
vec("load", "duplicate-section", "load", "a repeated section is merged, the later value counts, one issue (KF-0219)",
    {"file": "[web]\nport = 8081\n[web]\nport = 8082\n"},
    {"issues": [{"code": "duplicate", "key": "web", "line": 3}], "values": {"web.port": "8082"}},
    {"kf": ["KF-0219"]})
vec("load", "no-section-header", "load", "a key line before any header is dropped with ignored_line (KF-0219)",
    {"file": "port = 9999\n[web]\nport = 8081\n"},
    {"issues": [{"code": "ignored_line", "key": "", "line": 1}], "values": {"web.port": "8081"}},
    {"kf": ["KF-0219"]})

# ---- open/ unreadable (KF-0279) -------------------------------------------------------------
for form, reason in (("symlink", "not_regular"), ("two-links", "not_regular"), ("fifo", "not_regular"),
                     ("oversize", "oversized")):
    vec("load", "unreadable", "open", "an unreadable nmb.conf (%s): status unreadable, failsafe values, saves refused (KF-0279)" % form,
        {"file": "[web]\nport = 8081\n", "form": form},
        {"state": "unreadable", "reason": reason, "values": {"web.port": "80"}, "save_error": "file_unreadable"},
        {"kf": ["KF-0279"]})

# ---- types/ ----------------------------------------------------------------------------------
vec("types", "string-control", "type", "a control character in a string is refused (KF-0215)",
    {"key": "isp.name", "text": "Fiber\u0007Net"}, {"codes": ["control_char"]}, {"kf": ["KF-0215"]})
vec("types", "string-control", "type", "a DEL character is refused too",
    {"key": "isp.name", "text": "Fiber\u007fNet"}, {"codes": ["control_char"]})
vec("types", "string-plain", "type", "an ordinary string is its own text",
    {"key": "isp.name", "text": "Fiber Net"}, {"text": "Fiber Net"})
vec("types", "port-range", "type", "a port above 65535 is out of range",
    {"key": "web.port", "text": "70000"}, {"codes": ["range"]})
vec("types", "bool-words", "type", "bool words read in any case and are written canonically",
    {"key": "web.auth_enabled", "text": "Yes"}, {"text": "true"})

# ---- mark/ ----------------------------------------------------------------------------------
vec("mark", "never-stored", "save", "Set with the mark is a no-op: nothing is written (KF-0181, REQ-RM-1214)",
    {"file": "[web]\nport = 8080\n", "channel": "api", "changes": [ch("web.port", M)]},
    {"file": "[web]\nport = 8080\n", "values": {"web.port": "8080"}}, {"kf": ["KF-0181"]})
vec("mark", "never-stored", "load", "a stored mark is invalid on read and the key keeps its default",
    {"file": "[web]\nport = " + M + "\n"},
    {"issues": [{"code": "keep_mark", "key": "web.port", "line": 2}], "values": {"web.port": "80"}})
vec("mark", "api-forms", "save", "*** is a value, not a keep: a port of *** is refused",
    {"file": "[web]\nport = 8080\n", "channel": "api", "changes": [ch("web.port", "***")]},
    {"error": "type", "file": "[web]\nport = 8080\n"})
vec("mark", "every-key", "save", "the mark keeps any key, a non-secret one too, beside a real change",
    {"file": "[web]\nport = 8080\n[iperf]\nduration = 17\n", "channel": "api",
     "changes": [ch("web.port", M), ch("iperf.duration", "20")]},
    {"file": "[web]\nport = 8080\n[iperf]\nduration = 20\n"})

# ---- save/ ----------------------------------------------------------------------------------
vec("save", "only-changed-lines", "save", "comments, unknown and removed keys and their order stay; only the changed line changes (KF-0384)",
    {"file": "# my notes\n[web]\n; keep\nport = 8080\nno_such_key = 1\n[system]\nsqm_algorithm = cake\n",
     "channel": "api", "changes": [ch("web.port", "8081")]},
    {"file": "# my notes\n[web]\n; keep\nport = 8081\nno_such_key = 1\n[system]\nsqm_algorithm = cake\n"},
    {"kf": ["KF-0384"]})
vec("save", "old-copy-keeps-token", "save", "an explicit change set never writes keys it does not name (KF-0190)",
    {"file": "[telegram]\ntoken = 123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\n[web]\nport = 8080\n", "channel": "api",
     "changes": [ch("web.port", "8081")]},
    {"file": "[telegram]\ntoken = 123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\n[web]\nport = 8081\n"}, {"kf": ["KF-0190"]})
vec("save", "refused-keeps-file", "save", "one invalid value refuses the set: nothing written",
    {"file": "[web]\nport = 8080\n[iperf]\nduration = 17\n", "channel": "api",
     "changes": [ch("iperf.duration", "20"), ch("web.port", "nope")]},
    {"error": "type", "file": "[web]\nport = 8080\n[iperf]\nduration = 17\n"})
vec("save", "secret-empty-refused", "save", "an empty secret is refused; Clear removes it",
    {"file": "[smtp]\npassword = s3cret-example\n", "channel": "api", "changes": [ch("smtp.password", "")]},
    {"error": "secret_empty_use_clear", "file": "[smtp]\npassword = s3cret-example\n"})
vec("save", "clear-secret", "save", "Clear takes the secret's line out",
    {"file": "[smtp]\npassword = s3cret-example\nport = 587\n", "channel": "api", "changes": [ch("smtp.password", op="clear")]},
    {"file": "[smtp]\nport = 587\n"})
vec("save", "new-key-in-section", "save", "a key the section lacks goes after the section's last line",
    {"file": "[web]\nport = 8080\n\n[iperf]\nduration = 17\n", "channel": "api", "changes": [ch("web.host", "0.0.0.0")]},
    {"file": "[web]\nport = 8080\nhost = 0.0.0.0\n\n[iperf]\nduration = 17\n"})
vec("save", "new-section", "save", "a missing section is appended after a blank line",
    {"file": "[web]\nport = 8080\n", "channel": "api", "changes": [ch("iperf.duration", "20")]},
    {"file": "[web]\nport = 8080\n\n[iperf]\nduration = 20\n"})
vec("save", "no-final-newline", "save", "a file without a final newline gets one; no line is joined (KF-0014)",
    {"file": "[web]\nport = 8080\n[iperf]\nduration = 17", "channel": "api", "changes": [ch("web.port", "8081")]},
    {"file": "[web]\nport = 8081\n[iperf]\nduration = 17\n"}, {"kf": ["KF-0014"]})
vec("save", "normalise-duplicates", "save", "a repeated section is written once, readable by Python's strict parser",
    {"file": "[web]\nport = 8080\n[web]\nhost = 0.0.0.0\n", "channel": "api", "changes": [ch("web.port", "8081")]},
    {"file": "[web]\nport = 8081\nhost = 0.0.0.0\n"})
vec("save", "runtime-port-not-written", "save", "an invalid port reads as the default; a later save never writes the fallback (KF-0061)",
    {"file": "[web]\nport = abc\n[iperf]\nduration = 17\n", "channel": "api", "changes": [ch("iperf.duration", "20")]},
    {"file": "[web]\nport = abc\n[iperf]\nduration = 20\n", "values": {"web.port": "80"}}, {"kf": ["KF-0061"]})
vec("save", "removed-key-not-added", "save", "a removed key is never written into a file that lacks it",
    {"file": "[system]\nlanguage = en\n", "channel": "api", "changes": [ch("system.sqm_algorithm", "cake")]},
    {"error": "unknown_key", "file": "[system]\nlanguage = en\n"})
vec("save", "percent", "save", "a percent sign is written as is (no interpolation)",
    {"file": "[isp]\nname = x\n", "channel": "api", "changes": [ch("isp.name", "100% Fiber")]},
    {"file": "[isp]\nname = 100% Fiber\n"})

# ---- bootcopy/ (store side) ------------------------------------------------------------------
vec("bootcopy", "no-fallback", "save", "a failed save writes nowhere else and leaves no temporary file (KF-0004, REQ-RM-1123)",
    {"file": "[web]\nport = 8080\n", "channel": "api", "changes": [ch("web.port", "8081")], "fail": "rename"},
    {"error": "save_failed", "file": "[web]\nport = 8080\n", "folder": ["nmb.conf", "nmb.conf.lock", "nmb.conf.queue"]}, {"kf": ["KF-0004"]})
vec("bootcopy", "edited-then-api-change", "takeover",
    "an edited copy sets back no key a newer API change set: only lines that differ from the copy last written are taken (KF-0181, O-F04-169)",
    {"file": "[smtp]\nport = 587\n\n[iperf]\nduration = 17\n", "api": [ch("smtp.port", "2525")],
     "copy": "[smtp]\nport = 587\n[iperf]\nduration = 30\n", "last_written": "[smtp]\nport = 587\n[iperf]\nduration = 17\n"},
    {"values": {"smtp.port": "2525", "iperf.duration": "30"}}, {"kf": ["KF-0181"]})

# ---- import/ --------------------------------------------------------------------------------
vec("import", "usb-only-given-keys", "import", "keys missing from the stick stay",
    {"file": "[iperf]\nduration = 17\n[web]\nport = 8080\n", "channel": "usb", "mode": "partial", "text": "[iperf]\nduration = 20\n"},
    {"changed": ["iperf.duration"], "values": {"iperf.duration": "20", "web.port": "8080"}})
vec("import", "usb-mark-any-key", "import", "the mark keeps any key",
    {"file": "[iperf]\nduration = 17\n", "channel": "usb", "mode": "partial", "text": "[iperf]\nduration = " + M + "\n"},
    {"changed": [], "values": {"iperf.duration": "17"}})
vec("import", "usb-empty-secret", "import", "an empty secret over a set one is kept",
    {"file": "[smtp]\npassword = s3cret-example\n", "channel": "usb", "mode": "partial", "text": "[smtp]\npassword =\n"},
    {"changed": [], "kept": ["smtp.password"], "file": "[smtp]\npassword = s3cret-example\n"})
vec("import", "usb-section-ignored", "import", "[usb_import] is never imported",
    {"file": "[usb_import]\nenabled = true\n", "channel": "usb", "mode": "partial", "text": "[usb_import]\nenabled = false\n"},
    {"changed": [], "file": "[usb_import]\nenabled = true\n"})
vec("import", "too-large", "import", "one byte over 256 KiB is file_too_large; nothing written",
    {"file": "[web]\nport = 8080\n", "channel": "usb", "mode": "partial", "text_repeat": {"text": "#", "count": 262145}},
    {"error": "file_too_large", "file": "[web]\nport = 8080\n"})
vec("import", "unknown-key-refused", "import", "unknown keys, reserved sections and unknown sections are reported, not applied",
    {"file": "[web]\nport = 8080\n", "channel": "bootcopy", "mode": "partial",
     "text": "[web]\nno_such = 1\n[sandbox]\ndefault_web = x\n[nowhere]\nk = v\n"},
    {"changed": [], "refused": {"web.no_such": "unknown_key", "sandbox.default_web": "unknown_key", "nowhere.k": "unknown_section"}})
vec("import", "weakening-key-refused", "import", "access keys from a stick are refused by name, the ordinary key is applied",
    {"file": "[web]\nport = 8080\n[iperf]\nduration = 17\n", "channel": "usb", "mode": "partial",
     "text": "[web]\nauth_enabled = false\n[network]\nwifi_security = open\n[smtp]\ntls = false\n[tailscale]\nadvertise_exit_node = true\n[ooni]\nenabled = true\n[iperf]\nduration = 20\n"},
    {"changed": ["iperf.duration"], "refused": {"web.auth_enabled": "writer_not_allowed", "network.wifi_security": "writer_not_allowed",
                                                "smtp.tls": "writer_not_allowed", "tailscale.advertise_exit_node": "writer_not_allowed",
                                                "ooni.enabled": "writer_not_allowed"}})
vec("import", "weakening-key-refused", "import", "the same access key through a restore merge is refused too (O-F04-191)",
    {"file": "[web]\nport = 8080\n", "channel": "restore", "mode": "partial", "text": "[web]\nauth_enabled = false\n"},
    {"changed": [], "refused": {"web.auth_enabled": "writer_not_allowed"}})
vec("import", "order-unchanged-not-reported", "import", "an unedited copy plus one edited key reports exactly that key (O-F04-167)",
    {"file": "[web]\nport = 8080\n[iperf]\nduration = 17\n", "channel": "bootcopy", "mode": "partial",
     "text": "[web]\nport = 8080\n[iperf]\nduration = 21\n"},
    {"changed": ["iperf.duration"], "refused": {}})
vec("import", "limits", "import", "a whole restore takes exactly 1 MiB; one byte more is refused",
    {"file": "[web]\nport = 8080\n", "channel": "restore", "mode": "whole", "restore_id": "valid", "text_repeat": {"text": "#", "count": 1048577}},
    {"error": "file_too_large", "file": "[web]\nport = 8080\n"})
vec("import", "whole-needs-id", "import", "a whole restore without a valid restore id is refused (B16)",
    {"file": "[web]\nport = 8080\n", "channel": "restore", "mode": "whole", "text": "[web]\nport = 8081\n"},
    {"error": "restore_id", "file": "[web]\nport = 8080\n"})

# ---- revert/ --------------------------------------------------------------------------------
vec("revert", "timed-only-pending", "revert", "the deadline writes back the pending key only; a later change of another key stays (C01-R11)",
    {"file": "[web]\nport = 8080\n[iperf]\nduration = 17\n", "timed": ch("web.port", "8081"),
     "changes": [ch("iperf.duration", "20")], "expire": True},
    {"values": {"web.port": "8080", "iperf.duration": "20"}})
vec("revert", "stricter-type", "revert", "a kept value a stricter type refuses is written back as text with a status warning, never a failed revert (O-F04-181)",
    {"file": "[web]\nport = 99999\n", "timed": ch("web.port", "8081"), "changes": [], "expire": True},
    {"values": {"web.port": "80"}, "file_contains": ["port = 99999"], "issues": [{"code": "range", "key": "web.port"}]})
vec("revert", "whole-version", "revert", "Revert writes a kept version back whole (REQ-TS-0194)",
    {"file": "[web]\nport = 8080\n[iperf]\nduration = 17\n", "changes": [ch("web.port", "8081"), ch("iperf.duration", "20")], "whole": True},
    {"values": {"web.port": "8080", "iperf.duration": "17"}, "file": "[web]\nport = 8080\n[iperf]\nduration = 17\n"})

# ---- migrate/ -------------------------------------------------------------------------------
EX = "[isp]\nname = Example Fiber Internet\naccount_id = CUST-104928\ncircuit_id = CKT-FIBER-01\ncontract_down_mbps = 1000\ncontract_up_mbps = 500\n"
vec("migrate", "example-placeholders", "migrate", "the example's five [isp] values unchanged together: notice, nothing changed, contract unconfirmed (KF-0295, decision Q2)",
    {"file": EX}, {"file": EX, "issues": [{"code": "isp_example_values", "key": "isp.example_values_confirmed"}], "contract_unconfirmed": True},
    {"kf": ["KF-0295"]})
vec("migrate", "example-placeholders", "migrate", "the owner's answer ends the notice",
    {"file": EX + "example_values_confirmed = true\n"}, {"contract_unconfirmed": False})
vec("migrate", "example-placeholders", "migrate", "one changed value is no longer the example",
    {"file": EX.replace("1000", "300")}, {"contract_unconfirmed": False})
vec("migrate", "admin-hash", "migrate", "a plain admin password gets its PBKDF2 hash in the migration save; the plain line stays",
    {"file": "[web]\nadmin_password = Plain-Admin-Example\n"},
    {"file_contains": ["admin_password = Plain-Admin-Example", "admin_password_hash = $pbkdf2-sha256$i=600000$"], "hash_verifies": "Plain-Admin-Example"})
vec("migrate", "schedule-shorthand", "migrate", "a schedule shorthand the cron type refuses is converted",
    {"file": "[speedtest]\nschedule_cron = every 30 minutes\n"}, {"file_contains": ["schedule_cron = */30 * * * *"]})
vec("migrate", "schedule-kept", "migrate", "a cron schedule stays byte-identical (REQ-CL-0427)",
    {"file": "[speedtest]\nschedule_cron = 5 * * * *\n"}, {"file": "[speedtest]\nschedule_cron = 5 * * * *\n"})
vec("migrate", "compat-ignored-kept", "migrate", "compat-ignored keys are read, reported, never written",
    {"file": "[system]\ndata_dir = /srv/nmb\n[logging]\nfile_path = /srv/nmb.log\n"},
    {"file": "[system]\ndata_dir = /srv/nmb\n[logging]\nfile_path = /srv/nmb.log\n"})
vec("migrate", "trust-fold", "migrate", "netd's migrated trust is folded into [uplink_trust] networks (O-F04-159)",
    {"file": "[web]\nport = 8080\n", "trust": {"owner": True, "answer": {"state_id": "a6-bot", "networks": [{"id": "b" * 64, "marked_ts": 7}]}}},
    {"file_contains": ["networks = [{\"id\":\"" + "b" * 64 + "\",\"label\":\"\",\"marked_ts\":7}]"]})

# ---- bridge/ --------------------------------------------------------------------------------
TABLE = {"states": {"s2": {"version": "3", "components": {"web": "python", "collector": "native"}, "units": ["nmb-web.service"]}},
         "python_units": ["nmb-web.service"]}
STATE = {"state_id": "s2", "bridge_version": "3", "components": {"web": "python", "collector": "native"},
         "nmb_conf_writer": "native", "native_version": "v1", "python_commit": "abc"}
UNITS = {"nmb-web.service": {"present": True, "masked": True, "active": False}}


def bridge(name, desc, state, units, known, own, commit, outp, err=False):
    inp = {"table": TABLE, "units": units, "units_known": known, "own_version": own, "source_commit": commit}
    if state is not None:
        inp["state"] = state
    if err:
        inp["state_error"] = True
    vec("bridge", name, "bridge", desc, inp, outp)


bridge("native-box", "no Python unit, no state file: writes", None, {}, True, "v1", "abc", {"writes": True})
bridge("python-no-state-file", "Python units, no state file: reads only", None, UNITS, True, "v1", "abc",
       {"writes": False, "code": "bridge_state_invalid", "conflict": "no_state_file"})
bridge("status-unknown", "nmbd's status unknown: fail closed", None, {}, False, "v1", "abc",
       {"writes": False, "code": "bridge_state_invalid", "conflict": "no_state_file"})
bridge("state-unknown", "a state id the table lacks", dict(STATE, state_id="zz"), UNITS, True, "v1", "abc",
       {"writes": False, "code": "bridge_state_invalid", "conflict": "unknown_state"})
bridge("state-components-differ", "components differ from the table", dict(STATE, components={"web": "native"}), UNITS, True, "v1", "abc",
       {"writes": False, "code": "bridge_state_invalid", "conflict": "components_differ"})
bridge("state-python-writes", "Python writes nmb.conf: reads only", dict(STATE, nmb_conf_writer="python"), UNITS, True, "v1", "abc",
       {"writes": False, "code": "python_writes", "state_id": "s2"})
bridge("state-native-writes", "native side writes, Python's lock taken", STATE, UNITS, True, "v1", "abc",
       {"writes": True, "state_id": "s2", "take_lock": True})
bridge("python-commit-changed", ".source-commit changed", STATE, UNITS, True, "v1", "def",
       {"writes": False, "code": "bridge_state_invalid", "conflict": "python_commit"})
bridge("native-version-differs", "the store's version differs", STATE, UNITS, True, "v2", "abc",
       {"writes": False, "code": "bridge_state_invalid", "conflict": "version_unknown"})
vec("bridge", "inplace-cut-last-value", "watch", "a write in place cut inside its last value is never published (O-F04-248)",
    {"file": "[web]\nport = 8080\n", "inplace": ["[web]\nport = 80", "[web]\nport = 8099\n"]},
    {"published": ["8080", "8080", "8099"]})

# ---- identity/ ------------------------------------------------------------------------------
def ident(name, desc, native, python, writes, coll, outp):
    vec("identity", name, "identity", desc, {"native": native, "python": python, "writes": writes, "collector_native": coll}, outp,
        {"kf": ["KF-0296"]})


A = {"state": "absent"}
ident("python-id-kept", "Python's accepted id is taken over and written (never box_uid_created)", A,
      {"state": "present", "text": "nmb-abcd-efgh-jkmn\n"}, True, True, {"status": "migrated", "id": "nmb-abcd-efgh-jkmn", "written": True})
ident("python-id-unreadable", "Python's file unreadable: no id, nothing written", A,
      {"state": "unreadable", "reason": "owner"}, True, True, {"status": "unreadable", "id": "", "written": False, "event": "box_uid_unreadable"})
ident("python-id-charset-replaced", "an id Python accepted but the native rule refuses is replaced (reason charset)", A,
      {"state": "present", "text": "nmb-abc_def-ghj\n"}, True, True, {"status": "replaced", "written": True, "event": "box_uid_replaced", "reason": "charset"})
ident("python-id-link-refused", "Python's file is a link: unreadable, nothing written", A,
      {"state": "unreadable", "reason": "symlink"}, True, True, {"status": "unreadable", "id": "", "written": False})
ident("native-id-outside-rule", "a native file outside the rule is replaced", {"state": "present", "text": "nmb-x\n"}, A, True, True,
      {"status": "replaced", "written": True, "event": "box_uid_replaced", "reason": "length"})
ident("collector-python-no-id", "while collector is Python, no id is made", A, A, True, False, {"status": "python_side", "id": "", "written": False})


# ---- more of brief 6.1 ------------------------------------------------------------------------
vec("load", "key-case-folding", "load", "keys are folded to lower case as Python's optionxform does (O-F04-134)",
    {"file": "[web]\nPORT = 8081\n"}, {"issues": [], "values": {"web.port": "8081"}})
vec("load", "reader-codes", "load", "a header with trailing text is read with header_trailing_text",
    {"file": "[web] trailing\nport = 8081\n"}, {"issues": [{"code": "header_trailing_text", "key": "web", "line": 1}], "values": {"web.port": "8081"}})
vec("types", "email", "type", "an e-mail address passes",
    {"key": "smtp.from_addr", "text": "nmb@example.org"}, {"text": "nmb@example.org"})
vec("types", "email", "type", "a text without @ is refused",
    {"key": "smtp.from_addr", "text": "no-at-sign"}, {"codes": ["type"]})
vec("migrate", "mode-kept", "migrate", "a Python mode word loads as is and the start writes nothing (REQ-CL-0049)",
    {"file": "[network]\nmode = mode_a\n"}, {"file": "[network]\nmode = mode_a\n", "values": {"network.mode": "mode_a"}})
vec("migrate", "mode-kept", "migrate", "an invalid mode word gives the default auto and one issue",
    {"file": "[network]\nmode = router\n"}, {"file": "[network]\nmode = router\n", "values": {"network.mode": "auto"},
                                             "issues": [{"code": "not_allowed", "key": "network.mode"}]})
vec("migrate", "removed-keys", "save", "removed keys in a file are kept through a native save (REQ-CL-0432)",
    {"file": "[system]\nsqm_algorithm = cake\n[traffic_gate]\ncooldown_sec = 5\n[iperf]\nduration = 17\n", "channel": "api",
     "changes": [ch("iperf.duration", "20")]},
    {"file": "[system]\nsqm_algorithm = cake\n[traffic_gate]\ncooldown_sec = 5\n[iperf]\nduration = 20\n"})

# ---- the remaining 6.1 names --------------------------------------------------------------------
PYW = {"python_reader": True, "state_id": "s-test", "writer": "python"}
NATR = {"python_reader": True, "state_id": "s-test", "writer": "native"}
vec("load", "control-in-names", "status", "names from the file reach the status escaped by C-03's rule (O-F04-136)",
    {"file": "[web]\nbad\u0001key = 1\nok‮key = 2\n"},
    {"issue_keys": ["web.bad\\u{1}key", "web.ok\\u{202e}key"]})
vec("bootcopy", "ini-ignored", "takeover", "a Python nmb.ini drive file is left alone and the status says so (O-F04-172)",
    {"file": "[iperf]\nduration = 17\n", "edited": False, "ini_ignored": True, "copy": "", "last_written": "", "api": []},
    {"values": {"iperf.duration": "17"}, "boot_copy_ini_ignored": True})
vec("bootcopy", "after-restore", "restore", "after a whole restore the boot copy is rewritten from the result; file 0640 (REQ-CL-0360)",
    {"file": "[web]\nport = 8080\n", "whole": "[web]\nport = 8081\n"},
    {"file": "[web]\nport = 8081\n", "sync_requested": True, "mode": "0640"})
vec("migrate", "owner-handover", "migrate", "after P-13's metadata-only handover the store reads Python's file and the start writes nothing (3.11.1)",
    {"file": "[web]\nport = 8081\n# Python's comment\n", "mode": "0640"},
    {"file": "[web]\nport = 8081\n# Python's comment\n", "values": {"web.port": "8081"}, "versions": 0})
vec("migrate", "aliases-written", "save", "a file with both pairs: a native save writes the canonical key and the alias",
    {"file": "[traffic_gate]\nthreshold_percent = 5.0\n[speedtest]\nidle_threshold_percent = 5.0\n", "channel": "api",
     "changes": [ch("traffic_gate.threshold_percent", "7.5")]},
    {"file": "[traffic_gate]\nthreshold_percent = 7.5\n[speedtest]\nidle_threshold_percent = 7.5\n"})
vec("migrate", "aliases-written", "save", "a file without the alias gets it while a Python reader remains",
    {"file": "[traffic_gate]\nthreshold_percent = 5.0\n", "channel": "api", "bridge": NATR, "changes": [ch("traffic_gate.threshold_percent", "7.5")]},
    {"file": "[traffic_gate]\nthreshold_percent = 7.5\n\n[speedtest]\nidle_threshold_percent = 7.5\n"})
vec("migrate", "aliases-written", "save", "and none after the last Python reader",
    {"file": "[traffic_gate]\nthreshold_percent = 5.0\n", "channel": "api", "changes": [ch("traffic_gate.threshold_percent", "7.5")]},
    {"file": "[traffic_gate]\nthreshold_percent = 7.5\n"})
vec("migrate", "read-before-writer", "migrate", "while Python writes, the shorthand is read as cron and the file stays byte-identical (3.11.1)",
    {"file": "[speedtest]\nschedule_cron = every 30 minutes\n", "bridge": PYW},
    {"file": "[speedtest]\nschedule_cron = every 30 minutes\n", "values": {"speedtest.schedule_cron": "*/30 * * * *"}, "versions": 0})
vec("migrate", "removed-keys-python-writes", "migrate", "while Python writes, its sqm_algorithm line stays and the store writes nothing (O-F04-196)",
    {"file": "[system]\nsqm_algorithm = cake\n", "bridge": PYW},
    {"file": "[system]\nsqm_algorithm = cake\n", "versions": 0, "save_error": "python_writes"})
vec("migrate", "admin-hash-derived", "migrate", "while Python writes, the hash is derived in memory and never written (O-F04-183)",
    {"file": "[web]\nadmin_password = Plain-Admin-Example\n", "bridge": PYW},
    {"file": "[web]\nadmin_password = Plain-Admin-Example\n", "hash_verifies": "Plain-Admin-Example", "versions": 0})
vec("migrate", "bridge-saves-repeated", "switches", "forward, back, forward: each agent-line rewrite is its own migration save (O-F04-188)",
    {"file": "[speedtest]\nuser_agent_mode = nmb_identity\nuser_agent = NetworkMeasureBox/1.0 (python)\n", "version_text": "1.0",
     "steps": ["forward", "back", "forward"]},
    {"files": ["[speedtest]\n", "[speedtest]\nuser_agent_mode = nmb_identity\nuser_agent = NetworkMeasureBox/1.0 (python)\n", "[speedtest]\n"],
     "migration_versions": 3})
vec("save", "version-name-collision", "versions", "two saves in one second and one after the clock went back: distinct names, seq strictly increasing, the UTC part as the clock gave it (O-F04-015)",
    {"file": "[web]\nport = 8080\n", "steps": [{"value": "8081"}, {"value": "8082"}, {"value": "8083", "clock_back_s": 3600}, {"reset": True}]},
    {"names": ["nmb.conf.000001.20261130T100000Z.save", "nmb.conf.000002.20261130T100000Z.save",
               "nmb.conf.000003.20261130T090000Z.save"], "reset_removes": True})
vec("save", "group-not-member", "save", "the folder's group is none of the store's groups: save_failed (reason group), nothing created (O-F04-250)",
    {"file": "[web]\nport = 8080\n", "channel": "api", "changes": [ch("web.port", "8081")], "groups": "none"},
    {"error": "save_failed", "file": "[web]\nport = 8080\n", "folder": ["nmb.conf"]})

# ---- the rest of F-04a 6.2 and brief 6.1 -------------------------------------------------------
LOADS = [
    ("empty-section-name", "[] is no section: it and its lines are ignored (O-F04-009)", "[]\nport = 1\n[web]\nport = 8081\n",
     [{"code": "ignored_line", "key": "", "line": 1}], {"web.port": "8081"}),
    ("indented-header", "an indented [b] after an option continues the value, it starts no section (O-F04-009)",
     "[web]\nport = 8081\n  [iperf]\nduration = 20\n", [{"code": "multiline", "key": "web.port", "line": 2}],
     {"web.port": "80", "iperf.duration": "10"}),
    ("percent", "% is plain text (no interpolation)", "[isp]\nname = 100% Fiber\n", [], {"isp.name": "100% Fiber"}),
    ("web-port-invalid", "an invalid port and host read as their defaults, one issue each (REQ-RM-1172)",
     "[web]\nport = 0\nhost = not an address\n",
     [{"code": "range", "key": "web.port", "line": 2}, {"key": "web.host", "line": 3, "code": "type"}],
     {"web.port": "80", "web.host": "0.0.0.0"}),
    ("colon-delimiter", "key: value is an option", "[web]\nport: 8081\n", [], {"web.port": "8081"}),
    ("crlf", "CRLF line ends read as LF", "[web]\r\nport = 8081\r\n", [], {"web.port": "8081"}),
    ("default-section", "[DEFAULT] is an unknown section, warned; its keys go nowhere (F-04a 3.2 rule 6)",
     "[DEFAULT]\nenabled = true\n[web]\nport = 8081\n", [{"code": "default_section", "key": "DEFAULT", "line": 1}],
     {"web.port": "8081", "duckdns.enabled": "false"}),
    ("duplicate-key", "the last value of a repeated key counts, one warning", "[web]\nport = 8081\nport = 8082\n",
     [{"code": "duplicate", "key": "web.port", "line": 3}], {"web.port": "8082"}),
    ("empty-key", "a line with an empty key is ignored", "[web]\n = 5\nport = 8081\n",
     [{"code": "ignored_line", "key": "web", "line": 2}], {"web.port": "8081"}),
    ("indented-comment", "an indented comment is a comment, not a continuation", "[web]\nport = 8081\n  # note\n", [],
     {"web.port": "8081"}),
    ("inline-hash", "80 # web is the value, an invalid port", "[web]\nport = 80 # web\n",
     [{"code": "type", "key": "web.port", "line": 2}], {"web.port": "80"}),
    ("long-line", "a line over 64 KiB is ignored with line_too_long", "[web]\nport = 8081\nhost = " + "a" * 70000 + "\n",
     [{"code": "line_too_long", "key": "web", "line": 3}], {"web.port": "8081", "web.host": "0.0.0.0"}),
    ("multiline-value", "no key takes a multi-line value: multiline, default", "[isp]\nname = a\n  b\n",
     [{"code": "multiline", "key": "isp.name", "line": 2}], {"isp.name": ""}),
    ("no-delimiter", "a line without = or : is ignored", "[web]\njustaword\nport = 8081\n",
     [{"code": "ignored_line", "key": "web", "line": 2}], {"web.port": "8081"}),
    ("section-case", "section names are case sensitive: [WEB] is unknown", "[WEB]\nport = 8081\n",
     [{"code": "unknown_section", "key": "WEB"}], {"web.port": "80"}),
    ("section-spaces", "[ web ] is the section ' web ', unknown", "[ web ]\nport = 8081\n",
     [{"code": "unknown_section", "key": " web "}], {"web.port": "80"}),
    ("unknown-key-kept", "an unknown key is reported and kept in the file", "[web]\nport = 8081\nfuture_key = x\n",
     [{"code": "unknown_key", "key": "web.future_key", "line": 3}], {"web.port": "8081"}),
]
for name, desc, text, issues, values in LOADS:
    vec("load", name, "load", desc, {"file": text}, {"issues": issues, "values": values})
vec("load", "unknown-key-kept", "save", "a native save keeps the unknown key's line",
    {"file": "[web]\nport = 8081\nfuture_key = x\n", "channel": "api", "changes": [ch("web.port", "8082")]},
    {"file": "[web]\nport = 8082\nfuture_key = x\n"})
vec("load", "python-example", "load", "the shipped Python example (reserved-value copy: the one non-reserved e-mail domain replaced by isp.example.net) loads with no error",
    {"file": open(sys.argv[3], encoding="utf-8").read(), "origin": "python"}, {"no_errors": True})
vec("load", "missing", "open", "a missing nmb.conf: every default, saves work",
    {"file": "", "form": "missing"}, {"state": "missing", "reason": "", "values": {"web.port": "80"}, "save_error": ""})
vec("load", "unreadable-reset", "open", "over an unreadable file Reset is allowed and keeps it aside (O-F04-008)",
    {"file": "[web]\nport = 8081\n", "form": "symlink", "reset": True},
    {"state": "unreadable", "reason": "not_regular", "values": {"web.port": "80"}, "save_error": "file_unreadable", "after_reset": "ok"})
for text, desc in (("*/0 * * * *", "a step of 0"), ("1-70/5 * * * *", "a range out of bounds"), ("* * * *", "four fields")):
    vec("types", "cron-invalid", "type", "an invalid cron: " + desc, {"key": "speedtest.schedule_cron", "text": text}, {"codes": ["type"]})

# bootcopy (store side)
vec("bootcopy", "edited-while-running", "sync", "a copy edited while the box runs is not overwritten; the status says edited (3.7 point 4)",
    {"file": "[web]\nport = 8080\n", "changes": [ch("web.port", "8081")], "sync": "edited"}, {"boot_copy": "edited"})
vec("bootcopy", "owner-takeover", "takeover", "the owner's request takes an edited copy over at once, as a partial update (3.8.2)",
    {"file": "[iperf]\nduration = 17\n", "api": [], "copy": "[iperf]\nduration = 30\n", "last_written": "[iperf]\nduration = 17\n"},
    {"values": {"iperf.duration": "30"}, "changed": ["iperf.duration"]})
vec("bootcopy", "owner-takeover", "takeover", "an unedited copy gives nothing",
    {"file": "[iperf]\nduration = 17\n", "api": [], "edited": False, "copy": "[iperf]\nduration = 30\n", "last_written": ""},
    {"values": {"iperf.duration": "17"}, "changed": []})
vec("bootcopy", "round-trip", "takeover", "a masked copy taken back keeps every value (REQ-CL-0392)",
    {"file": "[web]\nport = 8081\n[smtp]\npassword = s3cret-example\nuser = someone\n", "api": [],
     "copy": "[web]\nport = 8081\n[smtp]\npassword = " + M + "\nuser = " + M + "\n", "last_written": ""},
    {"file": "[web]\nport = 8081\n[smtp]\npassword = s3cret-example\nuser = someone\n", "changed": []})
vec("bootcopy", "empty-secret", "takeover", "an empty secret in the copy keeps the set one (REQ-CL-0323)",
    {"file": "[smtp]\npassword = s3cret-example\n", "api": [], "copy": "[smtp]\npassword =\n", "last_written": ""},
    {"file": "[smtp]\npassword = s3cret-example\n", "kept": ["smtp.password"], "changed": []})
vec("bootcopy", "empty-personal", "takeover", "an empty personal value is applied",
    {"file": "[smtp]\nuser = someone\nport = 587\n", "api": [], "copy": "[smtp]\nuser =\n", "last_written": ""},
    {"file": "[smtp]\nport = 587\n", "changed": ["smtp.user"]})
vec("bootcopy", "refused-key", "takeover", "a refused key is reported, the others are applied",
    {"file": "[iperf]\nduration = 17\n", "api": [], "copy": "[web]\nauth_enabled = false\n[iperf]\nduration = 30\n", "last_written": ""},
    {"values": {"iperf.duration": "30"}, "changed": ["iperf.duration"], "refused": [{"code": "writer_not_allowed", "key": "web.auth_enabled"}]})
vec("bootcopy", "restore-no-marks", "import", "a lost main file restored from the copy: marks leave the default (REQ-CL-0380)",
    {"file": "", "channel": "restore", "mode": "partial", "text": "[web]\nport = " + M + "\n[iperf]\nduration = 30\n"},
    {"changed": ["iperf.duration"], "values": {"web.port": "80", "iperf.duration": "30"}})
# masks-every-secret: generated from keys.json, the classes as the oracle
keys = json.load(open(sys.argv[4]))["keys"]
lines, want = [], []
last = None
for name in sorted(keys):
    k = keys[name]
    if k.get("status", "active") != "active":
        continue
    sec, key = name.split(".", 1)
    if sec != last:
        lines.append("[%s]\n" % sec)
        want.append("[%s]\n" % sec)
        last = sec
    lines.append("%s = v4lue-%s\n" % (key, name.replace(".", "-")))
    val = "v4lue-" + name.replace(".", "-") if k["class"] == "plain" else M
    want.append("%s = %s\n" % (key, val))
files.setdefault(("bootcopy", "masks-every-secret", "mask"), []).append({
    "desc": "every key of class personal or secret of keys.json, generated, is masked; plain keys keep their values (KF-0085, REQ-RM-1213)",
    "expect": {"output": {"text": "".join(want)}}, "id": "config.bootcopy.masks-every-secret", "input": {"text": "".join(lines)},
    "provenance": {"added": "2026-11-30", "by": "C-01", "source": "generated", "ref": "keys.json class column"}})

for name in sorted(keys):
    k = keys[name]
    if k.get("status", "active") != "active":
        continue
    sec, key = name.split(".", 1)
    dflt = k.get("default")
    ctl = "control_char"
    if name == "speedtest.user_agent":
        ctl = "user_agent_invalid"  # ignored on read with its own code (F-04a 3.5.8)
    for bad, code, what in (("a\u0007b", ctl, "a control character"), (M, "keep_mark", "the mark")):
        vals = {name: dflt}
        vec("load", "bad-values-every-key", "load", "%s: %s loads, the key has its default and one issue" % (name, what),
            {"file": "[%s]\n%s = %s\n" % (sec, key, bad)}, {"issues": [{"code": code, "key": name, "line": 2}], "values": vals})

# ---- pyread/ --------------------------------------------------------------------------------
def pymap(text):
    cp = configparser.ConfigParser(interpolation=None, strict=True)
    cp.optionxform = str.lower
    cp.read_string(text)
    return {s: dict(cp[s]) for s in cp.sections()}


sources = sorted(files.items())
mask_file = os.path.join(out, "bootcopy", "mask.json")
if os.path.exists(mask_file):
    sources.append((("bootcopy", "mask", "mask"), json.load(open(mask_file))["vectors"]))
for (group, name, op), vs in sources:
    if op not in ("save", "migrate", "mask") or name == "masks-every-secret":
        continue  # masks-every-secret is synthetic (one line per key), not a box's file
    for v in vs:
        f = v["expect"].get("output", {}).get("file") or v["expect"].get("output", {}).get("text")
        if f:
            files.setdefault(("pyread", group + "-" + name, "pyread"), []).append({
                "desc": "Python's strict parser reads the file of " + v["id"],
                "expect": {"output": {"map": pymap(f)}}, "id": "config.pyread." + group + "-" + name + "." + str(len(files.get(("pyread", group + "-" + name, "pyread"), []))),
                "input": {"file": f},
                "provenance": {"added": "2026-11-30", "by": "C-01", "source": "recorded", "python": "same",
                               "ref": "configparser strict, Python %d.%d.%d, %s" % (sys.version_info[:3] + (sys.argv[2],))}})

for (group, name, op), vs in files.items():
    d = os.path.join(out, group)
    os.makedirs(d, exist_ok=True)
    seen = {}
    for v in vs:  # ids unique within a file
        n = seen.get(v["id"], 0)
        seen[v["id"]] = n + 1
        if n:
            v["id"] += "-%d" % (n + 1)
    doc = {"$schema": "meta/vector.schema.json", "area": "config", "desc": "C-01 store vectors: %s/%s" % (group, name),
           "format": 1, "op": op, "vectors": sorted(vs, key=lambda v: v["id"])}
    fname = name + (".open" if op == "open" else "") + (".load" if op == "load" and group == "mark" else "") + ".json"
    with open(os.path.join(d, fname), "w", encoding="utf-8") as fh:
        json.dump(doc, fh, indent=2, ensure_ascii=True)
        fh.write("\n")
print(len(files), "files")
