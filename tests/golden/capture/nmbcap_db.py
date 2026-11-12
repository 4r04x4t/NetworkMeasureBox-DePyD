"""Fixture databases written by the reference's own code (brief F-05 5.2, T-CAP-15).

A description (tests/golden/inputs/<group>/<name>.json) gives rows as values:
    {"markers": "both"|"markers"|"nomarkers", "now_ms": <epoch ms>, "tables": {<table>: [{col: value}]},
     "rollup": true|false, "maintain": true|false}
The file is built with database.connect and database.init (the markers that connect() writes
on the empty file are taken out again), plain INSERTs in the given order for
the rows (component packages add the Python writers of their tables), rollup_minutes and, for the
variant "markers", corrections.apply and setup_backfill.apply, all under the case clock (now_ms).
Then the WAL rule: PRAGMA wal_checkpoint(TRUNCATE) must answer not busy with every frame copied,
every connection is closed, no -wal or -shm file may be left, and only then the file is hashed.
"""
import hashlib
import json
import os
import re
from pathlib import Path

OUT = "/tmp/case/export"
MARKER_KEYS = ("data_correction_2026_11_10", "data_correction_2026_11_10b", "data_correction_2026_11_10c",
               "setup_backfill_2026_11_10")
IDENT = re.compile(r"^[a-z_][a-z0-9_]{0,63}$")


class BuildError(Exception):
    """A fixture that breaks the WAL rule or the marker rule; the message names the file or key."""


def build_for_case(description, variant, plant=""):
    """Build one variant of a description that the case copied into /tmp/case/inputs/."""
    with open(os.path.join("/tmp/case/inputs", description), encoding="utf-8") as f:
        desc = json.load(f)
    name = Path(description).stem + ("-nomarkers" if variant == "nomarkers" else "") + ".db"
    return build(desc, variant, os.path.join(OUT, name), plant)


def build(desc, variant, path, plant=""):
    from nmb.db import corrections, database, setup_backfill
    if variant not in ("markers", "nomarkers"):
        raise BuildError("variant must be markers or nomarkers")
    conn = database.connect(Path(path))
    database.init(conn)
    # connect() runs the correction passes on the empty file and writes their markers; they are
    # taken out again, so the passes run on the fixture rows (variant markers) or never
    # (variant nomarkers, as a database older than the passes looks).
    conn.execute("DELETE FROM kv WHERE k IN (%s)" % ",".join("?" * len(MARKER_KEYS)), MARKER_KEYS)
    insert_rows(conn, desc.get("tables", {}))
    now_ms = int(desc["now_ms"])
    if desc.get("rollup"):
        database.rollup_minutes(conn, upto_ms=now_ms)
    if variant == "markers":
        corrections.apply(conn, now_ms)
        setup_backfill.apply(conn, now_ms)
    if desc.get("maintain"):
        database.maintain(conn)
    if plant == "drop_marker":
        conn.execute("DELETE FROM kv WHERE k = ?", (MARKER_KEYS[2],))
    keys = marker_state(conn)
    other = None
    if plant == "second_connection":
        other = database.connect(Path(path))
        other.execute("BEGIN")
        other.execute("SELECT count(*) FROM kv").fetchone()
    checkpoint_and_close(conn, path)
    if other is not None:
        other.close()
    check_markers(keys, variant, path)
    return {"file": os.path.basename(path), "variant": variant, "sha256": sha256(path),
            "size": os.path.getsize(path), "markers": keys["markers"], "corrections": keys["corrections"]}


def insert_rows(conn, tables):
    for table, rows in tables.items():
        if not IDENT.match(table):
            raise BuildError("table name %r" % table)
        for row in rows:
            cols = list(row)
            if not all(IDENT.match(c) for c in cols):
                raise BuildError("column names of %s" % table)
            conn.execute("INSERT INTO %s (%s) VALUES (%s)" % (table, ",".join(cols), ",".join("?" * len(cols))),
                         [row[c] for c in cols])


def marker_state(conn):
    rows = conn.execute("SELECT k FROM kv WHERE k LIKE 'data_correction_%' OR k LIKE 'setup_backfill_%' ORDER BY k").fetchall()
    has_table = conn.execute("SELECT 1 FROM sqlite_master WHERE name = 'speedtest_correction'").fetchone()
    originals = conn.execute("SELECT count(*) FROM speedtest_correction WHERE old_value IS NOT NULL").fetchone()[0] if has_table else 0
    total = conn.execute("SELECT count(*) FROM speedtest_correction").fetchone()[0] if has_table else 0
    return {"markers": [r[0] for r in rows], "corrections": total, "originals": originals}


def checkpoint_and_close(conn, path):
    busy, log, done = conn.execute("PRAGMA wal_checkpoint(TRUNCATE)").fetchone()
    if busy != 0 or log != done:
        conn.close()
        raise BuildError("%s: wal_checkpoint(TRUNCATE) answered busy=%d log=%d checkpointed=%d" %
                         (os.path.basename(path), busy, log, done))
    conn.close()
    for suffix in ("-wal", "-shm"):
        if os.path.exists(path + suffix):
            raise BuildError("%s: %s file left after checkpoint and close" % (os.path.basename(path), suffix))


def check_markers(keys, variant, path):
    found = keys["markers"]
    if variant == "markers":
        missing = [k for k in MARKER_KEYS if k not in found]
        extra = [k for k in found if k not in MARKER_KEYS]
        if missing or extra:
            raise BuildError("%s: marker keys missing %s, unexpected %s" % (os.path.basename(path), missing, extra))
        if keys["originals"] == 0:
            raise BuildError("%s: speedtest_correction holds no row with an original value" % os.path.basename(path))
    elif found or keys["corrections"]:
        raise BuildError("%s: the nomarkers variant holds %s and %d corrections" % (os.path.basename(path), found, keys["corrections"]))


def sha256(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()
