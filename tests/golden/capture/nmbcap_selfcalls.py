"""Planted calls of the self-test that read the clock and the host facts (T-CAP-12, T-CAP-16).
Each check compares a frozen read with the value the case clock or host block gives, so the
result is the same in both zones and on every capturing machine."""
import datetime
import logging
import os
import socket
import time


def clock_reads(now_ms):
    secs = now_ms / 1000
    base = datetime.datetime.__mro__[1]
    utc = datetime.timezone.utc
    now = datetime.datetime.now()
    db = __import__("nmb.db.database", fromlist=["now_ms"])
    checks = {
        "time": time.time() == secs,
        "time_ns": time.time_ns() == now_ms * 1_000_000,
        "clock_gettime": time.clock_gettime(time.CLOCK_REALTIME) == secs,
        "clock_gettime_ns": time.clock_gettime_ns(time.CLOCK_REALTIME) == now_ms * 1_000_000,
        "clock_gettime_tai": time.clock_gettime(time.CLOCK_TAI) == secs,
        "clock_gettime_ns_tai": time.clock_gettime_ns(time.CLOCK_TAI) == now_ms * 1_000_000,
        "clock_gettime_realtime_coarse": time.clock_gettime(5) == secs,
        "clock_gettime_realtime_alarm": time.clock_gettime(8) == secs,
        "localtime": time.localtime() == time.localtime(secs),
        "gmtime": time.gmtime() == time.gmtime(secs),
        "ctime": time.ctime() == time.ctime(secs),
        "asctime": time.asctime() == time.asctime(time.localtime(secs)),
        "strftime": time.strftime("%Y-%m-%d %H:%M") == time.strftime("%Y-%m-%d %H:%M", time.localtime(secs)),
        "datetime_now": now == base.fromtimestamp(secs),
        "datetime_now_utc": datetime.datetime.now(utc) == base.fromtimestamp(secs, utc),
        "datetime_utcnow": datetime.datetime.utcnow() == base.fromtimestamp(secs, utc).replace(tzinfo=None),
        "datetime_today": datetime.datetime.today() == base.fromtimestamp(secs),
        "date_today": datetime.date.today() == base.fromtimestamp(secs).date(),
        "db_now_ms": db.now_ms() == now_ms,
        "log_created": logging.LogRecord("x", logging.INFO, "p", 1, "m", None, None).created == secs,
        "isinstance_datetime": isinstance(now, base),
        "isinstance_date": isinstance(now, datetime.date),
        "repr_real_class": repr(now).startswith("datetime.datetime("),
        "gmtime_0": tuple(time.gmtime(0))[:6] == (1970, 1, 1, 0, 0, 0),
        "localtime_0": tuple(time.localtime(0))[:6] == base.fromtimestamp(0).timetuple()[:6],
    }
    return {"checks": checks, "utc": datetime.datetime.now(utc).isoformat()}


def host_facts():
    import platform
    facts = {
        "cpu_count": os.cpu_count(), "affinity": sorted(os.sched_getaffinity(0)),
        "sysconf_nproc": os.sysconf("SC_NPROCESSORS_ONLN"), "page_size": os.sysconf("SC_PAGE_SIZE"),
        "uname": list(os.uname()), "machine": platform.machine(), "node": platform.node(),
        "release": platform.release(), "system": platform.system(), "hostname": socket.gethostname(),
        "uid": os.getuid(), "euid": os.geteuid(), "gid": os.getgid(), "pid": os.getpid(),
        "ppid": os.getppid(), "loadavg": list(os.getloadavg()),
    }
    if hasattr(os, "process_cpu_count"):
        facts["process_cpu_count"] = os.process_cpu_count()
    return facts
