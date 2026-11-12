"""Case clock and host facts of the capture (brief F-05 5.3 point 6).

Installed before any module of the reference is imported, in the driver and in the hook of child
interpreters. Every replaced call answers from the case: the wall clock from now_ms, the host
facts from the case's host block over the default Pi 4 profile. Monotonic clocks are not frozen,
so an output that depends on them differs between the four runs and fails the capture.
"""
import datetime as _datetime
import os
import socket
import time as _time

DEFAULT_NOW_MS = 1798761600000
DEFAULT_HOST = {
    "cpus": 4,
    "affinity": [0, 1, 2, 3],
    "page_size": 4096,
    "clk_tck": 100,
    "uname": ["Linux", "nmb-test", "6.12.0-test", "#1 SMP", "aarch64"],
    "hostname": "nmb-test",
    "uid": 1000,
    "gid": 1000,
    "pid": 4242,
    "ppid": 1,
    "loadavg": [0, 0, 0],
    "sysconf": {},
}


class UndeclaredHostFact(PermissionError):
    """A host fact the case did not declare (os.sysconf of another name)."""


def host_of(case_host):
    """The case's host block over the defaults."""
    host = dict(DEFAULT_HOST)
    host.update(case_host or {})
    if "affinity" not in (case_host or {}):
        host["affinity"] = list(range(int(host["cpus"])))
    return host


# The wall clocks of clock_gettime on Linux (<linux/time.h>): CLOCK_REALTIME 0,
# CLOCK_REALTIME_COARSE 5, CLOCK_REALTIME_ALARM 8, CLOCK_TAI 11. Python names only the first and
# the last, so the ids are listed. Each answers the case clock (TAI without an offset, as on a
# kernel whose TAI offset was never set). The boot clocks (CLOCK_BOOTTIME 7 and 9) count like the
# monotonic clock and are not frozen.
WALL_CLOCKS = frozenset({0, 5, 8, 11})


def freeze_clock(now_ms):
    """Replace every wall-clock read of 5.3 point 6 by the case's now_ms."""
    ns = int(now_ms) * 1_000_000
    secs = ns / 1e9
    real = {n: getattr(_time, n) for n in (
        "localtime", "gmtime", "ctime", "asctime", "strftime", "clock_gettime", "clock_gettime_ns")}
    _time.time = lambda: secs
    _time.time_ns = lambda: ns
    _time.localtime = lambda s=None: real["localtime"](secs if s is None else s)
    _time.gmtime = lambda s=None: real["gmtime"](secs if s is None else s)
    _time.ctime = lambda s=None: real["ctime"](secs if s is None else s)
    _time.asctime = lambda t=None: real["asctime"](real["localtime"](secs) if t is None else t)
    _time.strftime = lambda fmt, t=None: real["strftime"](fmt, real["localtime"](secs) if t is None else t)
    _time.clock_gettime = lambda clk: secs if clk in WALL_CLOCKS else real["clock_gettime"](clk)
    _time.clock_gettime_ns = lambda clk: ns if clk in WALL_CLOCKS else real["clock_gettime_ns"](clk)
    _datetime.datetime = _case_datetime(_datetime.datetime, secs)


def _case_datetime(base, secs):
    """A subclass of the real datetime whose now(), utcnow() and today() give the case time; its
    instances are real datetime and date instances, and its repr is the real class's text."""

    class datetime(base):  # noqa: N801 - it stands in for datetime.datetime
        @classmethod
        def now(cls, tz=None):
            return cls.fromtimestamp(secs, tz)

        @classmethod
        def utcnow(cls):
            return cls.utcfromtimestamp(secs)

        @classmethod
        def today(cls):
            return cls.fromtimestamp(secs)

        def __repr__(self):
            plain = base(self.year, self.month, self.day, self.hour, self.minute, self.second,
                         self.microsecond, self.tzinfo, fold=self.fold)
            return base.__repr__(plain)

    datetime.__module__ = "datetime"
    datetime.__qualname__ = "datetime"
    return datetime


def freeze_host(case_host, on_undeclared):
    """Replace the host facts of 5.3 point 6 by the case's values; on_undeclared(name) is called
    for an os.sysconf name the case did not declare, before PermissionError is raised."""
    h = host_of(case_host)
    cpus = int(h["cpus"])
    conf = {"SC_NPROCESSORS_ONLN": cpus, "SC_NPROCESSORS_CONF": cpus, "SC_PAGE_SIZE": h["page_size"],
            "SC_PAGESIZE": h["page_size"], "SC_CLK_TCK": h["clk_tck"]}
    conf.update(h["sysconf"])
    uname = os.uname_result(tuple(h["uname"]))

    def sysconf(name):
        key = name if isinstance(name, str) else str(name)
        if key not in conf:
            on_undeclared(key)
            raise UndeclaredHostFact("undeclared host fact: os.sysconf(%s)" % key)
        return conf[key]

    os.cpu_count = lambda: cpus
    if hasattr(os, "process_cpu_count"):
        os.process_cpu_count = lambda: cpus
    os.sched_getaffinity = lambda pid: set(h["affinity"])
    os.sysconf = sysconf
    os.uname = lambda: uname
    socket.gethostname = lambda: h["hostname"]
    for name, key in (("getuid", "uid"), ("geteuid", "uid"), ("getgid", "gid"), ("getegid", "gid"),
                      ("getpid", "pid"), ("getppid", "ppid")):
        setattr(os, name, (lambda v: (lambda: v))(int(h[key])))
    os.getloadavg = lambda: tuple(float(x) for x in h["loadavg"])
    return h
