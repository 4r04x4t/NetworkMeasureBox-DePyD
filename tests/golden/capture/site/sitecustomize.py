"""The hook of child interpreters (brief F-05 3.8), bound read only over
/usr/lib/python3/dist-packages of the capture root, so that a Python started by a bin/ shell
wrapper imports it through site before any NMB code. It loads only while /etc of the root is
empty (Debian's stdlib sitecustomize.py is a link into /etc/python3.13/). It freezes the clock
and the host facts as the driver does, installs the same audit hook, and writes its events, first
of all the line that it loaded, to /tmp/case/child-events/<pid>.jsonl; a case whose child wrote
no such line fails. At its exit the child writes the modules it loaded from /ref (the last
atexit handler to run), so the source search of 5.3 point 6 covers them; a child that loaded the
hook but wrote no module list fails the case (fail closed: it ended without running atexit)."""
import atexit
import json
import os
import sys


def _start():
    events = open("/tmp/case/child-events/%d.jsonl" % os.getpid(), "a", encoding="utf-8", buffering=1)

    def record(kind, ev):
        events.write(json.dumps({"kind": kind, "event": ev}) + "\n")

    record("loaded", {})
    sys.dont_write_bytecode = True  # the export is read only; a child started with -I ignores PYTHONDONTWRITEBYTECODE
    sys.path.insert(0, "/cap")
    try:
        import nmbcap_freeze
        import nmbcap_hook
        with open("/tmp/case/child.json", encoding="utf-8") as f:
            cfg = json.load(f)
        nmbcap_freeze.freeze_host(cfg.get("host"), lambda name: record("violation", {"event": "host.sysconf", "arg": name}))
        now_ms = cfg.get("now_ms")  # null when the case gives none; 0 is a case clock like any other
        nmbcap_freeze.freeze_clock(nmbcap_freeze.DEFAULT_NOW_MS if now_ms is None else now_ms)
    finally:
        sys.path.remove("/cap")
    atexit.register(lambda: record("modules", nmbcap_hook.ref_modules()))
    hook = nmbcap_hook.Hook(cfg.get("declare", []), (), extra_read=("/usr/lib/python3/dist-packages/",))
    hook.on_record = record
    hook.install()


_start()
