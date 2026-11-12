"""Running one input in the driver: the call table, commands of bin/ in-process or as hooked
children, the log, the conversion of results to JSON, and the result file (brief F-05 3.8, 5.3)."""
import contextlib
import dataclasses
import hashlib
import io
import json
import logging
import os
import sqlite3
import stat
import subprocess
import sys

CASE = "/tmp/case"
EXPORT = "/tmp/case/export"
CHILD_EVENTS = "/tmp/case/child-events"
MAX_SAFE_INTEGER = 2 ** 53
SKIP_IN_SNAPSHOT = {"result.json", "child.json", "child-events", "export", "run.json", "input.json"}


class LogCapture(logging.Handler):
    """Every record at INFO and above, as (level name, message)."""

    def __init__(self):
        super().__init__(logging.INFO)
        self.records = []

    def emit(self, record):
        self.records.append({"level": record.levelname, "message": record.getMessage()})


def capture_log():
    handler = LogCapture()
    root = logging.getLogger()
    root.handlers[:] = [handler]
    root.setLevel(logging.INFO)
    return handler


def jsonable(v):
    """The JSON form of a Python result; sets keep Python's own order (so an order that depends
    on the hash seed differs between the runs and is caught); an integer above 2^53 becomes its
    decimal text, as the case format wants it (a float of that size fails the merge instead)."""
    if dataclasses.is_dataclass(v) and not isinstance(v, type):
        return jsonable(dataclasses.asdict(v))
    if isinstance(v, dict):
        return {str(k): jsonable(x) for k, x in v.items()}
    if isinstance(v, (list, tuple, set, frozenset)):
        return [jsonable(x) for x in v]
    if isinstance(v, (bytes, bytearray)):
        return bytes(v).hex()
    if isinstance(v, int) and not isinstance(v, bool) and abs(v) > MAX_SAFE_INTEGER:
        return str(v)  # integers above 2^53 are decimal strings (brief 5.6)
    if isinstance(v, float) and (v != v or v in (float("inf"), float("-inf"))):
        raise ValueError("a result holds NaN or infinity, which JSON cannot carry")
    if v is None or isinstance(v, (str, int, float, bool)):
        return v
    if isinstance(v, os.PathLike):
        return os.fspath(v)
    raise TypeError("cannot write a %s as JSON" % type(v).__name__)


def apply_patches(patches, listed):
    """The declared constant changes of a case (brief 3.9): only a constant that groups.tsv lists
    for the group, only to a path inside the case folder, and the constant keeps its type (a Path
    stays a Path). Anything else stops the run: it is a fault of the case, never a result."""
    import importlib
    for p in patches or []:
        key, path = "%s.%s" % (p["module"], p["name"]), p["path"]
        if key not in listed:
            raise PermissionError("patch %s is not listed for the group in groups.tsv" % key)
        if not path.startswith(CASE + "/") or ".." in path.split("/"):
            raise PermissionError("patch %s: %s is not inside %s/" % (key, path, CASE))
        mod = importlib.import_module(p["module"])
        old = getattr(mod, p["name"])
        if not isinstance(old, (str, os.PathLike)):
            raise TypeError("patch %s: the constant is a %s, not a path" % (key, type(old).__name__))
        setattr(mod, p["name"], type(old)(path))


def run_input(inp, run, hook, recorder, log):
    """Run one input; returns the result without its violations."""
    before = snapshot_case()
    output, encoding, exception, extra = None, "none", None, {}
    try:
        if inp["kind"] == "command":
            (output, encoding), extra = run_command(inp, run, hook)
        else:
            import nmbcap_calls
            output, encoding = nmbcap_calls.dispatch(inp, run)
    except BaseException as e:  # the exception type is the result, SystemExit included
        exception = type(e).__name__
    python = {"output": output, "encoding": encoding, "exception": exception, "log": log.records,
              "events": hook.events + recorder.sink_events + extra.get("child_events", [])}
    if recorder.calls:
        python["calls"] = recorder.calls
    import nmbcap_hook
    modules = set(nmbcap_hook.ref_modules()) | set(extra.get("child_modules", []))
    if inp["kind"] == "command" and isinstance(output, dict):
        output["case_folder_changed"] = changed(before, snapshot_case())
        modules.add("bin/" + inp["command"])
    return {"python": python, "modules": sorted(modules), "violations": extra.get("child_violations", []),
            "versions": {"python": sys.version.split()[0], "sqlite": sqlite3.sqlite_version},
            "child_hook": extra.get("child_hook")}


def snapshot_case():
    """The state of every entry of the case folder but the driver's own, by path: a folder by its
    mode, a file by its mode and SHA-256, a link by its target (never followed). So a new empty
    folder, a changed mode and a new link change the case folder too (verifier F-05a round 3)."""
    out = {}
    for top, dirs, files in os.walk(CASE):
        if os.path.relpath(top, CASE) == ".":
            dirs[:] = [d for d in dirs if d not in SKIP_IN_SNAPSHOT]
            files = [f for f in files if f not in SKIP_IN_SNAPSHOT]
        for name in dirs + files:
            p = os.path.join(top, name)
            out[os.path.relpath(p, CASE)] = entry_state(p)
    return out


def entry_state(p):
    st = os.lstat(p)
    mode = stat.S_IMODE(st.st_mode)
    if stat.S_ISLNK(st.st_mode):
        return "link " + os.readlink(p)
    if stat.S_ISREG(st.st_mode):
        with open(p, "rb") as fh:
            return "file %o %s" % (mode, hashlib.sha256(fh.read()).hexdigest())
    return "%s %o" % ("folder" if stat.S_ISDIR(st.st_mode) else "special", mode)


def changed(before, after):
    return sorted(k for k in set(before) | set(after) if before.get(k) != after.get(k))


def run_command(inp, run, hook):
    """A bin/ command: a Python script runs in-process with runpy, a shell wrapper as a child
    whose Python is hooked by sitecustomize.py (3.8)."""
    name = inp["command"]
    if name not in run["calls"]:
        raise PermissionError("command %s is not in the group's call list" % name)
    path = "/ref/bin/" + name
    with open(path, "rb") as f:
        first = f.readline()
    argv = list(inp.get("argv", []))
    if first.startswith(b"#!") and b"python" in first:
        return run_inprocess(path, argv), {}
    return run_child(path, argv, inp, hook)


def run_inprocess(path, argv):
    import runpy
    out, err, rc = io.StringIO(), io.StringIO(), 0
    saved = sys.argv
    sys.argv = [path] + argv
    try:
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                runpy.run_path(path, run_name="__main__")
            except SystemExit as e:
                rc = e.code if isinstance(e.code, int) else (0 if e.code is None else 1)
                if not isinstance(e.code, (int, type(None))):
                    err.write(str(e.code))
    finally:
        sys.argv = saved
    return {"rc": rc, "stdout": out.getvalue(), "stderr": err.getvalue()}, "json"


def run_child(path, argv, inp, hook):
    """The only child a case may start: /bin/sh /ref/bin/<name>; its Python child writes its
    events to child-events/ through the driver's sitecustomize.py, or the case fails."""
    os.makedirs(CHILD_EVENTS, exist_ok=True)
    with open(os.path.join(CASE, "child.json"), "w", encoding="utf-8") as f:
        json.dump({"now_ms": inp.get("now_ms"), "host": inp.get("host"), "declare": inp.get("declare", [])}, f)
    cmd = ["/bin/sh", path] + argv
    hook.allow_once.add(("subprocess.Popen", " ".join(cmd)))
    hook.allow_once.add(("os.posix_spawn", "/bin/sh"))
    env = {k: os.environ[k] for k in ("PATH", "LANG", "COLUMNS", "HOME", "TZ", "PYTHONHASHSEED") if k in os.environ}
    p = subprocess.run(cmd, capture_output=True, text=True, env=env, timeout=60, stdin=subprocess.DEVNULL)
    extra = read_child_events()
    return ({"rc": p.returncode, "stdout": p.stdout, "stderr": p.stderr}, "json"), extra


def read_child_events():
    """What the Python children wrote: whether a hook loaded, their events and violations, and the
    /ref modules they loaded, for the source search (verifier F-05a round 3: the search must see
    the imports of a wrapper's child too). A child that loaded its hook but wrote no module list
    ended without running atexit, so its imports are unknown: a violation (fail closed)."""
    out = {"child_hook": False, "child_events": [], "child_violations": [], "child_modules": set()}
    for name in sorted(os.listdir(CHILD_EVENTS)):
        loaded, modules = read_child_file(os.path.join(CHILD_EVENTS, name), out)
        out["child_hook"] = out["child_hook"] or loaded
        if loaded and modules is None:
            out["child_violations"].append({"event": "child.modules", "arg": "child %s ended without its module list" % name})
        out["child_modules"].update(m for m in modules or [] if isinstance(m, str))
    out["child_modules"] = sorted(out["child_modules"])
    return out


def read_child_file(path, out):
    loaded, modules = False, None
    with open(path, encoding="utf-8") as f:
        for line in f:
            rec = json.loads(line)
            kind = rec.get("kind")
            loaded = loaded or kind == "loaded"
            if kind == "event":
                out["child_events"].append(rec["event"])
            elif kind == "violation":
                out["child_violations"].append(rec["event"])
            elif kind == "modules" and isinstance(rec.get("event"), list):
                modules = rec["event"]
    return loaded, modules


def write_result(result):
    text = json.dumps(result, ensure_ascii=False, sort_keys=True, separators=(",", ":"), allow_nan=False)
    with open(os.path.join(CASE, "result.json"), "w", encoding="utf-8") as f:
        f.write(text)
