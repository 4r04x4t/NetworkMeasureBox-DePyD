"""Audit hook and allow list of the capture (brief F-05 5.3 point 5).

Every watched event outside the allow list is recorded as a violation and refused (the hook raises
PermissionError, so nothing outside the case happens); a violation fails the capture of the case.
An event the case declares as the behaviour under test is recorded and refused too, but is no
violation. Allowed, read only: the standard library, /usr/share/zoneinfo/, the export /ref, the
driver /cap, /proc/meminfo, and the listing of / (the top of the capture root, the same on every
machine: a child started with "cd /" and python3 -c has "" on its path); read and write: the case folder /tmp/case/, /dev/null, :memory:
databases. An SQLite database may be opened only in the case folder or in memory, through a plain
name, an SQLite URI or an ATTACH.
"""
import os
import sys
import sysconfig

CASE = "/tmp/case/"
WRITE_FLAGS = os.O_WRONLY | os.O_RDWR | os.O_CREAT | os.O_TRUNC | os.O_APPEND

READ_EVENTS = {"open", "os.listdir", "os.scandir", "os.walk", "os.fwalk", "glob.glob", "glob.glob/2",
               "pathlib.Path.glob", "pathlib.Path.rglob"}
WRITE_EVENTS = {"os.mkdir", "os.remove", "os.rename", "os.rmdir", "os.chmod", "os.chown", "os.truncate",
                "os.utime", "os.symlink", "os.link", "shutil.chown", "shutil.copyfile", "shutil.move",
                "shutil.rmtree", "tempfile.mkstemp", "tempfile.mkdtemp"}
OUTSIDE_EVENTS = {"sqlite3.enable_load_extension", "sqlite3.load_extension", "socket.connect", "socket.bind",
                  "socket.sendto", "socket.sendmsg", "socket.getaddrinfo", "socket.gethostbyname",
                  "socket.gethostbyaddr", "socket.getnameinfo", "socket.gethostname", "socket.sethostname",
                  "os.kill", "http.client.connect", "urllib.Request", "smtplib.connect", "subprocess.Popen",
                  "os.system", "os.exec", "os.posix_spawn", "os.spawn", "os.fork", "os.forkpty", "pty.spawn",
                  "ctypes.dlopen"}
SQLITE_EVENTS = {"sqlite3.connect", "sqlite3.connect/handle"}
WATCHED = READ_EVENTS | WRITE_EVENTS | OUTSIDE_EVENTS | SQLITE_EVENTS
DIR_FD_EVENTS = {"os.mkdir", "os.remove", "os.rmdir", "os.chmod", "os.chown", "os.utime", "shutil.rmtree"}
TWO_PATHS = {"os.rename", "os.link", "os.symlink", "shutil.copyfile", "shutil.move"}


def _text(v):
    if isinstance(v, (bytes, bytearray)):
        return os.fsdecode(bytes(v))
    if isinstance(v, os.PathLike):
        return os.fsdecode(os.fspath(v))
    return str(v)


def _path(v):
    """The absolute, resolved form of a path argument (relative to the working folder)."""
    p = _text(v)
    if not p.startswith("/"):
        p = os.path.join(os.getcwd(), p)
    return os.path.realpath(p)


def event_arg(event, args):
    """The printable argument of an event that declarations match exactly."""
    if not args:
        return ""
    if event in ("socket.connect", "socket.bind", "socket.sendto", "socket.sendmsg"):
        return _text(args[1]) if len(args) > 1 else ""
    if event == "subprocess.Popen":
        argv = args[1] if len(args) > 1 else args[0]
        return " ".join(_text(a) for a in argv) if isinstance(argv, (list, tuple)) else _text(argv)
    if event == "os.kill":
        return "%s %s" % (args[0], args[1] if len(args) > 1 else "")
    return _text(args[0])[:1024]


class Hook:
    """The audit hook of one run; violations and declared events are collected for the result."""

    def __init__(self, declared, sink_writes, extra_read=()):
        paths = sysconfig.get_paths()
        stdlib = {paths["stdlib"], paths["platstdlib"]}
        self.read_prefixes = tuple(sorted({p.rstrip("/") + "/" for p in stdlib} | {
            "/usr/share/zoneinfo/", "/ref/", "/cap/", CASE} | set(extra_read)))
        self.read_exact = {p.rstrip("/") for p in self.read_prefixes} | {"/proc/meminfo", "/dev/null"}
        self.declared = {(d["event"], d["arg"]) for d in declared}
        self.sink_writes = tuple(sink_writes)
        self.violations = []
        self.events = []
        self.allow_once = set()
        self.unguarded = set()
        self.on_record = None

    def install(self):
        """Wraps sqlite3.connect so that every connection gets the ATTACH guard (guard_attach),
        then adds the audit hook. The guard cannot be set from the sqlite3.connect/handle event
        (the connection is not ready then: ProgrammingError on 3.13.5), so that event only notes
        the connection; one that never got the guard (made without sqlite3.connect) is a
        violation at the end of the run (finish)."""
        import atexit
        import sqlite3
        import sqlite3.dbapi2
        real = sqlite3.connect

        def connect(*args, **kwargs):
            conn = real(*args, **kwargs)
            self.guard_attach(conn)
            self.unguarded.discard(id(conn))
            return conn
        sqlite3.connect = sqlite3.dbapi2.connect = connect
        atexit.register(self.finish)
        sys.addaudithook(self)

    def finish(self):
        """A connection that has no ATTACH guard is a violation (once)."""
        if self.unguarded:
            rec = {"event": "sqlite3.connect/handle", "arg": "%d connections without the ATTACH guard" % len(self.unguarded)}
            self.unguarded.clear()
            self.violations.append(rec)
            if self.on_record is not None:
                self.on_record("violation", rec)

    def __call__(self, event, args):
        if event not in WATCHED:
            return
        try:
            verdict = self.judge(event, args)
        except Exception as e:  # fail closed: an event the hook cannot judge is a violation
            verdict = False
            args = ("hook could not judge it: %s" % type(e).__name__,) + tuple(args)
        if verdict is True:
            return
        arg = event_arg(event, args)
        if (event, arg) in self.allow_once:
            self.allow_once.discard((event, arg))
            return
        if verdict == "sink" or (event, arg) in self.declared:
            kind, rec = "event", {"event": event, "arg": arg, "outcome": "refused"}
            self.events.append(rec)
        else:
            kind, rec = "violation", {"event": event, "arg": arg}
            self.violations.append(rec)
        if self.on_record is not None:
            self.on_record(kind, rec)
        raise PermissionError("refused by the capture: %s %s" % (event, arg))

    def judge(self, event, args):
        """True when allowed; "sink" for a declared write sink; False otherwise."""
        if event == "open":
            return self.judge_open(args)
        if event in ("os.listdir", "os.scandir") and args and _text(args[0]) == "/":
            return True  # the top of the capture root, made by sandbox.sh, the same everywhere
        if event in READ_EVENTS:
            return self.readable(args[0]) if args else False
        if event in WRITE_EVENTS:
            return self.judge_write(event, args)
        if event == "sqlite3.connect":
            return self.judge_sqlite(_text(args[0])) if args else False
        if event == "sqlite3.connect/handle":
            self.unguarded.add(id(args[0]))
            return True
        return False

    def judge_sqlite(self, db):
        """A database string as SQLite may read it. The event does not say whether uri=True was
        given, so a "file:" name is judged both ways, as a plain relative file name and as an SQLite
        URI (https://sqlite.org/uri.html), and must be allowed both ways; a URI the hook cannot
        read is refused (fail closed). Allowed: in-memory databases and files in the case folder."""
        plain = db == ":memory:" or self.writable(db)
        if not db.startswith("file:"):
            return plain
        path, memory = sqlite_uri_path(db)
        return plain and (memory or self.writable(path))

    def guard_attach(self, conn):
        """ATTACH (and VACUUM INTO, which attaches its target, seen on 3.12) opens a database file
        in C with no audit event, so every connection gets an authorizer that refuses an attached
        file outside the case folder, recorded as a violation. An ATTACH whose file name is not a
        literal (a bound parameter) reaches the authorizer without the name: refused, as is any
        name the hook cannot judge."""
        import sqlite3

        def authorize(action, arg1, arg2, dbname, source):
            if action != sqlite3.SQLITE_ATTACH:
                return sqlite3.SQLITE_OK
            try:
                ok = arg1 is not None and self.judge_sqlite(arg1)
            except Exception:  # fail closed
                ok = False
            if ok:
                return sqlite3.SQLITE_OK
            rec = {"event": "sqlite3.attach", "arg": "(not a literal)" if arg1 is None else arg1[:1024]}
            self.violations.append(rec)
            if self.on_record is not None:
                self.on_record("violation", rec)
            return sqlite3.SQLITE_DENY
        conn.set_authorizer(authorize)

    def judge_open(self, args):
        target = args[0]
        if isinstance(target, int):
            return True
        mode = args[1] if len(args) > 1 else None
        flags = args[2] if len(args) > 2 else 0
        writing = (isinstance(mode, str) and any(c in mode for c in "wax+")) or \
            (isinstance(flags, int) and flags & WRITE_FLAGS)
        if not writing:
            return self.readable(target)
        if self.writable(target):
            return True
        return "sink" if self.is_sink(target) else False

    def judge_write(self, event, args):
        if event in TWO_PATHS and len(args) >= 2:
            src_ok = self.readable(args[0]) if event == "shutil.copyfile" else self.writable(args[0])
            return src_ok and self.writable(args[1])
        if not args:
            return False
        dir_fd = args[-1] if event in DIR_FD_EVENTS else None
        if isinstance(args[0], int):
            return True
        return self.writable(_at(dir_fd, args[0]))

    def readable(self, v):
        if isinstance(v, int):
            return True
        p = _path(_glob_root(_text(v)))
        return p in self.read_exact or p.startswith(self.read_prefixes)

    def writable(self, v):
        if isinstance(v, int):
            return True
        p = _path(v)
        return p.startswith(CASE) or p in (CASE.rstrip("/"), "/dev/null")

    def is_sink(self, v):
        return any(_text(v).startswith(s) for s in self.sink_writes)


URI_PARAMS = {"mode": {"ro", "rw", "rwc", "memory"}, "cache": {"shared", "private"},
              "immutable": {"0", "1"}, "nolock": {"0", "1"}}


def sqlite_uri_path(uri):
    """The file of an SQLite URI file name and whether it is an in-memory database, read as
    SQLite does (sqlite3ParseUri): an empty or "localhost" authority, the path up to "?" or "#",
    %HH escapes decoded. Refused (ValueError): another authority, a %00, a parameter other than
    mode, cache, immutable and nolock (vfs= would choose another file layer) or a value outside
    their lists."""
    rest = uri[len("file:"):].split("#", 1)[0]
    if rest.startswith("//"):
        authority, slash, tail = rest[2:].partition("/")
        if authority not in ("", "localhost"):
            raise ValueError("sqlite URI authority %r" % authority)
        rest = slash + tail
    path, _, query = rest.partition("?")
    params = {}
    for item in query.split("&") if query else []:
        key, _, value = item.partition("=")
        key, value = _uri_unquote(key), _uri_unquote(value)
        if value not in URI_PARAMS.get(key, ()):
            raise ValueError("sqlite URI parameter %s=%s" % (key, value))
        params[key] = value
    path = _uri_unquote(path)
    return path, path == ":memory:" or params.get("mode") == "memory"


def _uri_unquote(text):
    out, i = bytearray(), 0
    raw = text.encode("utf-8", "surrogateescape")
    hexdigits = b"0123456789abcdefABCDEF"
    while i < len(raw):
        if raw[i:i + 1] == b"%" and len(raw) >= i + 3 and raw[i + 1] in hexdigits and raw[i + 2] in hexdigits:
            octet = int(raw[i + 1:i + 3], 16)
            if octet == 0:
                raise ValueError("%00 in an sqlite URI")
            out.append(octet)
            i += 3
            continue
        out.append(raw[i])
        i += 1
    return out.decode("utf-8", "surrogateescape")


def _at(dir_fd, path):
    """A path relative to an open folder descriptor, made absolute through /proc/self/fd (the
    case's own procfs); a plain path (no descriptor, or -1, as CPython passes it) is returned as
    it is."""
    if not isinstance(dir_fd, int) or dir_fd < 0:
        return path
    base = os.readlink("/proc/self/fd/%d" % dir_fd)
    return os.path.join(base, _text(path))


def ref_modules():
    """The modules of this interpreter loaded from the export /ref, relative to it: the list the
    source search of 5.3 point 6 reads, from the driver and from every hooked child."""
    out = set()
    for m in list(sys.modules.values()):
        f = getattr(m, "__file__", None)
        if isinstance(f, str) and f.startswith("/ref/"):
            out.add(f[len("/ref/"):])
    return sorted(out)


def _glob_root(p):
    """The literal folder of a glob pattern: the path up to its first wildcard."""
    for i, c in enumerate(p):
        if c in "*?[":
            return p[:i].rsplit("/", 1)[0] or "/"
    return p
