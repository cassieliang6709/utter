#!/usr/bin/env python3
"""Compare a piece setting's texts against the whole-recording reference.

    scripts/utter-coherence.py REF.log CAND.log [--gate 0.95] [--text asr|pasted]

Both logs are `go test -v -run TestMacE2ELiveLocal` output: REF with the pieces
off (VOXTNEW_LIVELOCAL_PIECES=-1/0/0/0), CAND with the setting under test.
Each recording's score is the median character similarity (difflib ratio) of
CAND's timed texts to REF's first timed text with live clean-up off (the first
run of each recording is the untimed warm-up). Exit 1 if a recording is below
the gate.

--text asr (default) compares the ASR final text before clean-up, the only text
the piece setting changes. --text pasted compares the pasted text after
clean-up; the clean-up model is not deterministic (two identical 20 s runs
score 0.90 on some recordings), so use it only to look, not as a gate.
"""

import argparse
import difflib
import json
import re
import statistics
import sys

PASTED = re.compile(r'RUN (\S+\.wav) on=(\w+) .*? result="((?:[^"\\]|\\.)*)"')
ASR_HEAD = re.compile(r"TEXT (\S+\.wav) on=(\w+)")
ASR_FINAL = re.compile(r'^\s*final: "((?:[^"\\]|\\.)*)"')


def unquote(s):
    return json.loads('"' + s + '"')


def pasted_texts(lines):
    for line in lines:
        m = PASTED.search(line)
        if m:
            yield m[1], m[2] == "true", unquote(m[3])


def asr_texts(lines):
    head = None
    for line in lines:
        m = ASR_HEAD.search(line)
        if m:
            head = m[1], m[2] == "true"
            continue
        m = ASR_FINAL.search(line)
        if m and head:
            yield head[0], head[1], unquote(m[1])
            head = None


def load(path, kind):
    with open(path, encoding="utf-8") as f:
        lines = f.read().splitlines()
    extract = asr_texts if kind == "asr" else pasted_texts
    runs, seen = [], set()
    for wav, on, text in extract(lines):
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
    ap.add_argument("--text", choices=("asr", "pasted"), default="asr")
    args = ap.parse_args()

    ref = {}
    for wav, on, text in load(args.ref, args.text):
        if not on:
            ref.setdefault(wav, text)

    scores = {}
    for wav, _, text in load(args.cand, args.text):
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
