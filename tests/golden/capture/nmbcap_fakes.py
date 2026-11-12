"""Recording fakes of the capture (brief F-05 3.9): nothing is executed and nothing outside the
case is written; every call is recorded with its argument vector and its stdin text, and answered
from the case (default: exit 0, empty output). A write into a declared sink under /proc/sys/ or
/sys/ records the path and the value and then fails with PermissionError, so the code's own
fallback is recorded too.
"""
import builtins
import io
import shutil
import socket
import subprocess


class Recorder:
    """The calls and sink writes of one run."""

    def __init__(self, sinks):
        sinks = sinks or {}
        self.which = sinks.get("which")
        self.answers = {tuple(a["argv"]): a for a in sinks.get("answers", [])}
        self.writes = tuple(sinks.get("writes", []))
        self.calls = []
        self.sink_events = []

    def answer(self, argv, stdin):
        self.calls.append({"argv": argv, "stdin": stdin})
        a = self.answers.get(tuple(argv))
        if a is None:
            return 0, "", ""
        return a["rc"], a["stdout"], a["stderr"]


def _argv(args, shell):
    if isinstance(args, (str, bytes)):
        text = args.decode() if isinstance(args, bytes) else args
        return ["/bin/sh", "-c", text] if shell else [text]
    return [a.decode() if isinstance(a, bytes) else str(a) for a in args]


def _stdin_text(value):
    if value is None:
        return ""
    return value.decode("utf-8", "surrogateescape") if isinstance(value, bytes) else str(value)


def _wants_text(kwargs):
    return bool(kwargs.get("text") or kwargs.get("universal_newlines") or kwargs.get("encoding") or kwargs.get("errors"))


def _out(value, text):
    return value if text else value.encode("utf-8")


class FakePopen:
    """Stands in for subprocess.Popen: records at communicate() (or at wait() without stdin)."""

    def __init__(self, recorder, args, kwargs):
        self._rec, self.args = recorder, args
        self._argv = _argv(args, kwargs.get("shell", False))
        self._text = _wants_text(kwargs)
        self.returncode = None
        self.pid = 4243
        self.stdin = io.StringIO() if self._text else io.BytesIO()
        self.stdout = self.stderr = None

    def communicate(self, input=None, timeout=None):  # noqa: A002 - the name of the real API
        if self.returncode is None:
            rc, out, err = self._rec.answer(self._argv, _stdin_text(input))
            self.returncode = rc
            self._result = (_out(out, self._text), _out(err, self._text))
        return self._result

    def wait(self, timeout=None):
        self.communicate()
        return self.returncode

    def poll(self):
        return self.returncode

    def kill(self):
        pass

    terminate = kill

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.wait()
        return False


def install(recorder, kinds, sinks):
    """Install the fakes that the group allows and the case uses (which, run, write); a case
    without sinks gets none, so a real process start is an event that fails it."""
    if sinks is None:
        return
    if "which" in kinds and recorder.which is not None:
        table = recorder.which
        shutil.which = lambda name, mode=None, path=None: table.get(name)
    if "run" in kinds:
        _install_run(recorder)
    if "write" in kinds and recorder.writes:
        _install_sink_open(recorder)


def refuse_connections():
    """socket.create_connection always refuses (5.3 point 5)."""
    def refused(*args, **kwargs):
        raise PermissionError("refused by the capture: socket.create_connection")
    socket.create_connection = refused


def _install_run(recorder):
    def run(args, *a, input=None, check=False, **kwargs):  # noqa: A002 - the name of the real API
        p = FakePopen(recorder, args, kwargs)
        out, err = p.communicate(input)
        cp = subprocess.CompletedProcess(args, p.returncode, out, err)
        if check and p.returncode:
            raise subprocess.CalledProcessError(p.returncode, args, out, err)
        return cp

    def check_output(args, *a, **kwargs):
        kwargs.pop("stdout", None)
        return run(args, check=True, **kwargs).stdout

    def call(args, *a, **kwargs):
        return run(args, **kwargs).returncode

    def check_call(args, *a, **kwargs):
        run(args, check=True, **kwargs)
        return 0

    subprocess.run, subprocess.check_output = run, check_output
    subprocess.call, subprocess.check_call = call, check_call
    subprocess.Popen = lambda args, *a, **kwargs: FakePopen(recorder, args, kwargs)


class _SinkFile(io.StringIO):
    """A file opened for writing in a declared sink: every write is recorded, then refused."""

    def __init__(self, recorder, path):
        super().__init__()
        self._rec, self._path = recorder, path

    def write(self, s):
        self._rec.sink_events.append({"event": "open", "arg": self._path, "value": str(s), "outcome": "recorded"})
        raise PermissionError(13, "Permission denied (declared sink of the capture)", self._path)


def _install_sink_open(recorder):
    real_open = builtins.open

    def sink_open(file, mode="r", *args, **kwargs):
        name = str(file) if not isinstance(file, int) else ""
        if name.startswith(recorder.writes) and any(c in mode for c in "wax+"):
            return _SinkFile(recorder, name)
        return real_open(file, mode, *args, **kwargs)

    builtins.open = sink_open
    io.open = sink_open
