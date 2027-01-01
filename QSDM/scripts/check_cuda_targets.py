#!/usr/bin/env python3
"""Lists the GPU programs inside a CUDA executable and checks that the cards we support have one.

    python check_cuda_targets.py <file> [--need 75,86,89,90,120] [--need-ptx]

Reads the fat binaries (magic 0xBA55ED50) in the file, so it needs neither a GPU nor the CUDA toolkit. A program built
for one compute capability runs on later ones of the same major version only; PTX runs on its own and all later ones.
Exit 1 when a needed target is missing.
"""

import argparse
import struct
import sys

MAGIC = struct.pack("<I", 0xBA55ED50)
PTX, ELF = 1, 2


def targets(data):
    """{(kind, compute capability as 75, 120, ...)} of every entry of every fat binary in data."""
    found, at = set(), data.find(MAGIC)
    while at >= 0:
        _, _, header, size = struct.unpack_from("<IHHQ", data, at)
        pos, end = at + header, at + header + size
        if header < 16 or end > len(data):
            at = data.find(MAGIC, at + 4)
            continue
        while pos + 64 <= end:
            kind, _, entry_header, payload = struct.unpack_from("<HHIQ", data, pos)
            arch, = struct.unpack_from("<I", data, pos + 28)
            if kind not in (PTX, ELF) or entry_header < 32:
                break
            found.add((kind, arch))
            pos += entry_header + payload
        at = data.find(MAGIC, end)
    return found


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("file")
    ap.add_argument("--need", default="", help="compute capabilities, for example 75,86,120")
    ap.add_argument("--need-ptx", action="store_true", help="also require PTX, for cards that come later")
    a = ap.parse_args()
    with open(a.file, "rb") as f:
        t = targets(f.read())
    elf = sorted(x for k, x in t if k == ELF)
    ptx = sorted(x for k, x in t if k == PTX)
    print("programs: %s; PTX: %s" % (", ".join("sm_%d" % x for x in elf) or "none",
                                     ", ".join("compute_%d" % x for x in ptx) or "none"))
    missing = []
    for need in (int(x) for x in a.need.split(",") if x):
        runs = any(x // 10 == need // 10 and x <= need for x in elf) or any(x <= need for x in ptx)
        if not runs:
            missing.append("compute capability %d.%d" % divmod(need, 10))
    if a.need_ptx and not ptx:
        missing.append("PTX for later cards")
    if missing:
        sys.exit("MISSING: " + ", ".join(missing))


if __name__ == "__main__":
    main()
