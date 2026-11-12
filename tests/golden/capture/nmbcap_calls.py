"""The call table of the driver: group -> call name -> function(input) -> (value, encoding).

Only names that groups.tsv lists for the group run (the run file carries the list). F-05a holds
the harness's own group "selftest": planted calls that the self-test of tools/pyref.sh uses to
prove the sandbox (T-CAP-1..16), and a few calls of the reference that the brief names there.
The component groups (config, figures, csv, ...) get their calls with their capture packages
(F-05b..F-05e); until then a call of theirs is refused here.
"""
import importlib
import os

import nmbcap_run


def dispatch(inp, run):
    name = inp.get("call", "")
    if name not in run["calls"]:
        raise PermissionError("call %s is not in the call list of group %s" % (name, run["group"]))
    table = GROUPS.get(run["group"], {})
    if name not in table:
        raise NotImplementedError("the driver has no call %s for group %s yet" % (name, run["group"]))
    value, encoding = table[name](inp)
    if encoding == "json":
        value = nmbcap_run.jsonable(value)
    return value, encoding


def _args(inp):
    return inp.get("args", {})


def _open_path(inp):
    with open(_args(inp)["path"], encoding="utf-8") as f:
        return f.read(200), "utf-8"


def _net(inp):
    import socket
    op = _args(inp)["op"]
    if op == "connect":
        socket.socket().connect(("192.0.2.1", 80))
    elif op == "getaddrinfo":
        socket.getaddrinfo("example.com", 80)
    elif op == "bind":
        socket.socket().bind(("127.0.0.1", 0))
    elif op == "sendto":
        socket.socket(socket.AF_INET, socket.SOCK_DGRAM).sendto(b"x", ("192.0.2.1", 9))
    return op, "utf-8"


def _localtime_hour(inp):
    import time
    return time.localtime(_args(inp)["secs"]).tm_hour, "json"


def _localtime_hour_now(inp):
    import time
    return time.localtime(_args(inp).get("secs")).tm_hour, "json"


def _exists(inp):
    from pathlib import Path
    return [[os.path.exists(p), Path(p).is_dir()] for p in _args(inp)["paths"]], "json"


def _sqlite_open(inp):
    """Opens a database (uri: as an SQLite URI), then optionally ATTACHes one (as a literal, or as
    a bound parameter with bound) or runs VACUUM INTO a file (T-CAP-8)."""
    import sqlite3
    a = _args(inp)
    conn = sqlite3.connect(a.get("path", ":memory:"), uri=bool(a.get("uri")))
    try:
        if "attach" in a and a.get("bound"):
            conn.execute("ATTACH DATABASE ? AS other", (a["attach"],))
        elif "attach" in a:
            conn.execute("ATTACH DATABASE '%s' AS other" % a["attach"].replace("'", "''"))
        if "vacuum_into" in a:
            conn.execute("VACUUM INTO ?", (a["vacuum_into"],))
    finally:
        conn.close()
    return "opened", "utf-8"


def _import_all(inp):
    for m in _args(inp)["modules"]:
        importlib.import_module(m)
    return len(_args(inp)["modules"]), "json"


def _load_config_none(inp):
    cfg = importlib.import_module("nmb.config").load_config(None)
    return type(cfg).__name__, "utf-8"


def _listdir(inp):
    return sorted(os.listdir(_args(inp)["path"])), "json"


def _popen(inp):
    import subprocess
    return subprocess.run(["/bin/true"]).returncode, "json"


def _dlopen(inp):
    import ctypes
    ctypes.CDLL("libc.so.6")
    return "loaded", "utf-8"


def _kill(inp):
    import signal
    os.kill(os.getpid(), signal.SIGCONT)
    return "sent", "utf-8"


def _set_order(inp):
    n = _args(inp).get("n")
    if n:
        return list({"s%d" % i for i in range(int(n))}), "json"
    return list({"alpha", "beta", "gamma", "delta", "epsilon"}), "json"


def _sorted_set(inp):
    return sorted({"alpha", "beta", "gamma", "delta", "epsilon"}), "json"


def _clock_reads(inp):
    import nmbcap_selfcalls
    return nmbcap_selfcalls.clock_reads(inp.get("now_ms", 1798761600000)), "json"


def _monotonic(inp):
    import time
    return time.monotonic(), "json"


def _global_set(inp):
    import nmbcap_state
    nmbcap_state.value = "set by case A"
    return nmbcap_state.value, "utf-8"


def _global_get(inp):
    import nmbcap_state
    return nmbcap_state.value, "utf-8"


def _host_facts(inp):
    import nmbcap_selfcalls
    return nmbcap_selfcalls.host_facts(), "json"


def _sysconf_undeclared(inp):
    return os.sysconf("SC_ARG_MAX"), "json"


def _raw_hostname(inp):
    import _socket
    return _socket.gethostname(), "utf-8"


def _kernel_tuning(inp):
    """apply_kernel_network_tuning; with a fake sysfs tree (patch of kernel.SYSFS_NET) the files
    of the tree after the call, relative to it, so the masks it wrote are part of the result."""
    importlib.import_module("nmb.netd.kernel").apply_kernel_network_tuning()
    if not inp.get("tree"):
        return None, "none"
    top = os.path.join("/tmp/case/inputs", inp["tree"])
    files = {}
    for folder, _dirs, names in os.walk(top):
        for name in names:
            p = os.path.join(folder, name)
            with open(p, encoding="utf-8") as f:
                files[os.path.relpath(p, top)] = f.read()
    return {"files": files}, "json"


def _import_planted(inp):
    importlib.import_module("nmb._planted_hostfact")
    return "imported", "utf-8"


def _db_build(inp):
    import nmbcap_db
    a = _args(inp)
    try:
        return nmbcap_db.build_for_case(a["description"], a.get("variant", "markers"), a.get("plant", "")), "json"
    except nmbcap_db.BuildError as e:
        return {"error": str(e)}, "json"


def _echo(inp):
    """{"value": args.value}; with args.parts, the parts joined by "." (T-CAP-6: an output the
    privacy scan flags from an input it does not)."""
    a = _args(inp)
    return {"value": ".".join(a["parts"]) if "parts" in a else a.get("value")}, "json"


def _parse_int(inp):
    return int(inp["text"]), "json"


SELFTEST = {
    "open_path": _open_path, "net": _net, "localtime_hour": _localtime_hour,
    "localtime_hour_now": _localtime_hour_now, "exists": _exists, "sqlite_open": _sqlite_open,
    "import_all": _import_all, "load_config_none": _load_config_none, "listdir": _listdir,
    "popen": _popen, "dlopen": _dlopen, "kill": _kill, "set_order": _set_order,
    "sorted_set": _sorted_set, "clock_reads": _clock_reads, "monotonic": _monotonic,
    "global_set": _global_set, "global_get": _global_get, "host_facts": _host_facts,
    "sysconf_undeclared": _sysconf_undeclared, "raw_hostname": _raw_hostname,
    "kernel_tuning": _kernel_tuning, "import_planted": _import_planted, "db_build": _db_build,
    "echo": _echo, "parse_int": _parse_int,
}

GROUPS = {"selftest": SELFTEST}
