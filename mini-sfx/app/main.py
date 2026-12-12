import os
import sys


def run(dest):
    with open(os.path.join(dest, "app", "note.txt"), encoding="utf-8") as f:
        note = f.read().strip()
    print("hello from inside a single-file python sfx!")
    print("note.txt says :", note)
    print("command args  :", sys.argv[1:])
    print("payload bytes :", os.path.getsize(os.path.abspath(__file__)), "(this source file)")
