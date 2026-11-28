#!/usr/bin/env python3
"""Compare the pasted texts of a piece setting against the whole-recording reference.

    scripts/utter-coherence.py REF.log CAND.log [--gate 0.95]

Both logs are `go test -v -run TestMacE2ELiveLocal` output: REF with the pieces
off (VOXTNEW_LIVELOCAL_PIECES=-1/0/0/0), CAND with the setting under test.
Each recording's score is the median character similarity (difflib ratio) of
CAND's timed results to REF's first timed result with live clean-up off (the
first RUN of each recording is the untimed warm-up). Exit 1 if a recording is
below the gate.
"""

import argparse
import difflib
import json
import re
import statistics
import sys

RUN = re.compile(r'RUN (\S+\.wav) on=(\w+) .*? result="((?:[^"\\]|\\.)*)"')


def load(path):
    runs, seen = [], set()
    with open(path, encoding="utf-8") as f:
        for line in f:
            m = RUN.search(line)
            if not m:
                continue
            wav, on, text = m[1], m[2] == "true", json.loads('"' + m[3] + '"')
            if wav not in seen:
                seen.add(wav)
                continue
            runs.append((wav, on, text))
    return runs


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("ref")
    ap.add_argument("cand")
    ap.add_argument("--gate", type=float, default=0.95)
    args = ap.parse_args()

    ref = {}
    for wav, on, text in load(args.ref):
        if not on:
            ref.setdefault(wav, text)

    scores = {}
    for wav, _, text in load(args.cand):
        if wav in ref:
            scores.setdefault(wav, []).append(difflib.SequenceMatcher(None, ref[wav], text).ratio())

    failed = not scores
    for wav in sorted(scores):
        med = statistics.median(scores[wav])
        ok = med >= args.gate
        failed |= not ok
        print(f"{wav}: median {med:.4f} min {min(scores[wav]):.4f} n={len(scores[wav])} {'pass' if ok else 'FAIL'}")
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
