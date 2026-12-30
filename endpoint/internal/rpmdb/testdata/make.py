"""Writes rpmdb.sqlite, a small rpm database, with the real SQLite library.

The two tables are the ones rpm's lib/backend/sqlite.cc makes. A page has 512
bytes, not rpm's 4096, so that a few packages are enough for a tree of more than
one level and for rows that go on over several pages.

    python make.py
"""
import os
import sqlite3
import struct


def header(name, version, more):
    """A package header with the name, the version and more bytes of a summary."""
    values, index = b"", b""
    for tag, text in ((1000, name), (1001, version), (1002, "1.fc44"), (1004, "s" * more)):
        index += struct.pack(">4I", tag, 6, len(values), 1)
        values += text.encode() + b"\0"
    return struct.pack(">2I", len(index) // 16, len(values)) + index + values


PACKAGES = [("lib%02d" % i, "%d.%d" % (i, i * 3), 40 * i) for i in range(30)]
PACKAGES[4] = ("cursor", "3.36.19", 1200)
PACKAGES[21] = ("claude-code", "2.1.352", 3000)

path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "rpmdb.sqlite")
if os.path.exists(path):
    os.remove(path)
db = sqlite3.connect(path)
db.execute("PRAGMA page_size = 512")
db.execute("CREATE TABLE IF NOT EXISTS 'Packages' (hnum INTEGER PRIMARY KEY AUTOINCREMENT,blob BLOB NOT NULL)")
db.execute(
    "CREATE TABLE IF NOT EXISTS 'Name' (key 'TEXT' NOT NULL, hnum INTEGER NOT NULL, idx INTEGER NOT NULL, "
    "FOREIGN KEY (hnum) REFERENCES 'Packages'(hnum))"
)
for name, version, more in PACKAGES:
    row = db.execute("INSERT INTO 'Packages' (blob) VALUES (?)", (header(name, version, more),)).lastrowid
    db.execute("INSERT INTO 'Name' VALUES (?, ?, 0)", (name, row))
db.execute("CREATE INDEX IF NOT EXISTS 'Name_key_idx' ON 'Name'(key ASC)")
db.commit()
db.close()
