"""Capture driver of the Phase 0 reference (brief F-05 5.3): one case, one run, one process.

Started by stage2.sh in the capture root as
    env -i PATH=/usr/bin LANG=C.UTF-8 COLUMNS=80 HOME=/tmp/case/home TZ=<zone> PYTHONHASHSEED=<0|1>
        python3 -s -S -P -B /cap/driver.py
It reads /tmp/case/input.json (the case's input object) and /tmp/case/run.json (the group's call
list, its fakes and constants), freezes the clock and the host facts, installs the audit hook,
imports the reference from /ref only then, runs the input and writes /tmp/case/result.json.
"""
import json
import os
import sys

CAP = os.path.dirname(os.path.abspath(__file__))
CASE = "/tmp/case"
ZONEINFO = "/usr/share/zoneinfo"
sys.path.insert(0, CAP)

import nmbcap_freeze  # noqa: E402 - the capture's own modules come from /cap


def read_json(name):
    with open(os.path.join(CASE, name), encoding="utf-8") as f:
        return json.load(f)


def zone_known(zone):
    """The zone is a TZif file of the root's zoneinfo (the name was checked by goldenfile)."""
    if not zone or zone.startswith("/") or ".." in zone.split("/"):
        return False
    try:
        with open(os.path.join(ZONEINFO, zone), "rb") as f:
            return f.read(4) == b"TZif"
    except OSError:
        return False


def main():
    if len(sys.argv) != 1:
        sys.stderr.write("driver.py takes no argument: one case and one run per process\n")
        sys.exit(2)
    zone, seed = os.environ.get("TZ", ""), os.environ.get("PYTHONHASHSEED", "")
    if not zone_known(zone):
        # glibc reads an unknown zone as UTC without a word, so the run would be labelled with a
        # zone it never ran in.
        sys.stderr.write("driver.py: zone %r is not a zone of the capture root's /usr/share/zoneinfo\n" % zone)
        sys.exit(2)
    inp, run = read_json("input.json"), read_json("run.json")
    os.chdir(CASE)
    undeclared = []
    nmbcap_freeze.freeze_host(inp.get("host"), undeclared.append)
    nmbcap_freeze.freeze_clock(inp.get("now_ms", nmbcap_freeze.DEFAULT_NOW_MS))
    import nmbcap_hook
    import nmbcap_fakes
    import nmbcap_run
    recorder = nmbcap_fakes.Recorder(inp.get("sinks"))
    hook = nmbcap_hook.Hook(inp.get("declare", []), recorder.writes)
    log = nmbcap_run.capture_log()
    hook.install()
    nmbcap_fakes.install(recorder, run.get("sinks", []), inp.get("sinks"))
    nmbcap_fakes.refuse_connections()
    sys.path.insert(1, "/ref")
    nmbcap_run.apply_patches(inp.get("patch"), run.get("patch", []))
    result = nmbcap_run.run_input(inp, run, hook, recorder, log)
    hook.finish()
    for name in undeclared:
        hook.violations.append({"event": "host.sysconf", "arg": name})
    result["violations"] = hook.violations + result.get("violations", [])
    result["run"] = [zone, int(seed or 0)]
    result["flags"] = {"isolated": sys.flags.isolated, "no_site": sys.flags.no_site,
                       "dont_write_bytecode": sys.flags.dont_write_bytecode, "hash_seed_env": seed}
    nmbcap_run.write_result(result)


if __name__ == "__main__":
    main()
