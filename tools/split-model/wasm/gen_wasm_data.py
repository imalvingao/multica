#!/usr/bin/env python3
"""Generate the C data header for the split-model wasm32 module.

The header embeds three artifacts that must stay byte-compatible with the
Python reference implementation in tools/split-model:

  * NFKD/ccc/composition tables generated from Python's unicodedata, so the
    module can apply exact NFKC without libc (Unicode data version is pinned
    by the build image).
  * Lexicon surfaces from spec/lexicons.json, bucket-ordered by first UTF-8
    byte and sorted by (-codepoint_length, surface), matching the greedy
    longest-match order of split_features.load_lexicons().
  * The 37 int32 weights and thresholds unpacked from weights/weights.bin.

Usage:
  python3 gen_wasm_data.py --lexicons spec/lexicons.json \
      --weights weights/weights.bin --out wasm/generated_data.h \
      [--zero-mode none|zero-all|zero-clause-head|zero-pair-head] \
      [--source-label path]

The output is deterministic for a given interpreter (Python version) and
inputs; there are no timestamps or absolute paths in the header.
"""

import argparse
import hashlib
import json
import os
import struct
import sys
import unicodedata

FEATURE_NAMES = [
    "cl.bias", "cl.step.epic", "cl.step.story", "cl.step.issue", "cl.step.sub_issue",
    "cl.has_action", "cl.has_object", "cl.action_count", "cl.object_count", "cl.action_obj",
    "cl.len_short", "cl.len_long", "cl.first", "cl.last", "cl.bullet", "cl.relpos",
    "cl.summary_cue",
    "pr.bias", "pr.step.epic", "pr.step.story", "pr.step.issue", "pr.step.sub_issue",
    "pr.ngram_jaccard", "pr.ngram_overlap", "pr.action_jaccard", "pr.object_jaccard",
    "pr.action_shared", "pr.object_shared", "pr.action_count", "pr.object_count",
    "pr.both_no_action", "pr.both_no_object", "pr.same_para", "pr.adjacent", "pr.pos_dist",
    "pr.bullet_both", "pr.len_ratio",
]
WEIGHT_SCALE = 4096
FEATURE_SCALE = 1000
HEADER_STRUCT = struct.Struct("<8sHHHHii")


def _sha256(path):
    with open(path, "rb") as fh:
        return hashlib.sha256(fh.read()).hexdigest()


def load_weights(path, zero_mode):
    with open(path, "rb") as fh:
        blob = fh.read()
    if len(blob) < HEADER_STRUCT.size:
        raise ValueError("weights blob too short")
    magic, version, n_features, wscale, fscale, cth, pth = HEADER_STRUCT.unpack_from(blob, 0)
    if magic != b"SPLMOD01" or version != 1:
        raise ValueError("unsupported weights header")
    if n_features != len(FEATURE_NAMES):
        raise ValueError("feature count mismatch")
    if wscale != WEIGHT_SCALE or fscale != FEATURE_SCALE:
        raise ValueError("scale mismatch")
    if len(blob) != HEADER_STRUCT.size + 4 * n_features:
        raise ValueError("weights blob length mismatch")
    weights = list(struct.unpack_from("<%di" % n_features, blob, HEADER_STRUCT.size))
    if zero_mode == "zero-all":
        weights = [0] * len(weights)
    elif zero_mode == "zero-clause-head":
        weights = [0 if FEATURE_NAMES[i].startswith("cl.") else weights[i]
                   for i in range(len(weights))]
    elif zero_mode == "zero-pair-head":
        weights = [0 if FEATURE_NAMES[i].startswith("pr.") else weights[i]
                   for i in range(len(weights))]
    elif zero_mode != "none":
        raise ValueError("unknown zero mode %r" % zero_mode)
    return weights, cth, pth, len(blob)


def encode_utf8(cp):
    return chr(cp).encode("utf-8")


def build_nfkc_tables():
    single = []
    multi = []
    pool = []
    ccc = []
    spaces = []
    hangul_lo, hangul_hi = 0xAC00, 0xD7A3
    for cp in range(0x110000):
        if 0xD800 <= cp <= 0xDFFF:
            continue
        ch = chr(cp)
        if ch.isspace():
            spaces.append(cp)
        cc = unicodedata.combining(ch)
        if cc:
            ccc.append((cp, cc))
        if hangul_lo <= cp <= hangul_hi:
            # Hangul syllable NFKD decomposition is algorithmic in the module.
            continue
        dec = unicodedata.normalize("NFKD", ch)
        if dec == ch:
            continue
        cps = [ord(c) for c in dec]
        if len(cps) == 1:
            single.append((cp, cps[0]))
        else:
            off = len(pool)
            pool.extend(cps)
            multi.append((cp, off, len(cps)))
    comp = []
    for cp in range(0x110000):
        if 0xD800 <= cp <= 0xDFFF:
            continue
        d = unicodedata.decomposition(chr(cp))
        if not d or d.startswith("<"):
            continue
        parts = d.split()
        if len(parts) != 2:
            continue
        a, b = int(parts[0], 16), int(parts[1], 16)
        if unicodedata.normalize("NFC", chr(a) + chr(b)) == chr(cp):
            comp.append((a, b, cp))
    comp.sort(key=lambda t: (t[0], t[1]))
    single.sort()
    multi.sort()
    ccc.sort()
    spaces.sort()
    return single, multi, pool, ccc, comp, spaces


def load_lexicon_buckets(path):
    with open(path, "r", encoding="utf-8") as fh:
        data = json.load(fh)
    if data.get("version") != 1:
        raise ValueError("unsupported lexicon version")
    out = {}
    for kind in ("actions", "objects"):
        table = {}
        canon_order = []
        for canon, surfaces in data[kind].items():
            canon_order.append(canon)
            for surface in surfaces:
                table[surface] = canon
        canon_ids = {name: i for i, name in enumerate(sorted(canon_order))}
        # Rebuild using the sorted canonical ids so indices are deterministic.
        canon_ids = {name: i for i, name in enumerate(canon_order)}
        surfaces_sorted = sorted(table.keys(), key=lambda s: (-len(s), s))
        buckets = [[] for _ in range(256)]
        for surface in surfaces_sorted:
            b = surface.encode("utf-8")[0]
            buckets[b].append({
                "text": surface,
                "bytes": surface.encode("utf-8"),
                "cp_len": len(surface),
                "canon": canon_ids[table[surface]],
            })
        entries = []
        bucket_start = []
        bucket_count = []
        for b in range(256):
            bucket_start.append(len(entries))
            bucket_count.append(len(buckets[b]))
            entries.extend(buckets[b])
        pool = bytearray()
        encoded = []
        for ent in entries:
            off = len(pool)
            pool.extend(ent["bytes"])
            encoded.append((off, len(ent["bytes"]), ent["cp_len"], ent["canon"]))
        out[kind] = {
            "entries": encoded,
            "pool": bytes(pool),
            "bucket_start": bucket_start,
            "bucket_count": bucket_count,
            "canon_count": len(canon_ids),
            "surface_count": len(entries),
        }
    return out


def emit_u32_array(fh, name, values):
    fh.write("static const uint32_t %s[] = {\n" % name)
    if not values:
        fh.write("    0\n")
    else:
        for i in range(0, len(values), 16):
            chunk = values[i:i + 16]
            fh.write("    " + ", ".join(str(v) for v in chunk) + ",\n")
    fh.write("};\n\n")


def emit_u8_array(fh, name, values):
    fh.write("static const uint8_t %s[] = {\n" % name)
    if not values:
        fh.write("    0\n")
    else:
        for i in range(0, len(values), 24):
            chunk = values[i:i + 24]
            fh.write("    " + ", ".join(str(v) for v in chunk) + ",\n")
    fh.write("};\n\n")


def emit_lexicon(fh, prefix, data):
    fh.write("static const uint32_t %s_OFF[] = {\n" % prefix)
    for i in range(0, len(data["entries"]), 16):
        chunk = data["entries"][i:i + 16]
        fh.write("    " + ", ".join(str(e[0]) for e in chunk) + ",\n")
    fh.write("};\n")
    fh.write("static const uint32_t %s_BLEN[] = {\n" % prefix)
    for i in range(0, len(data["entries"]), 16):
        chunk = data["entries"][i:i + 16]
        fh.write("    " + ", ".join(str(e[1]) for e in chunk) + ",\n")
    fh.write("};\n")
    fh.write("static const uint32_t %s_CLEN[] = {\n" % prefix)
    for i in range(0, len(data["entries"]), 16):
        chunk = data["entries"][i:i + 16]
        fh.write("    " + ", ".join(str(e[2]) for e in chunk) + ",\n")
    fh.write("};\n")
    fh.write("static const uint32_t %s_CANON[] = {\n" % prefix)
    for i in range(0, len(data["entries"]), 16):
        chunk = data["entries"][i:i + 16]
        fh.write("    " + ", ".join(str(e[3]) for e in chunk) + ",\n")
    fh.write("};\n")
    emit_u8_array(fh, "%s_POOL" % prefix, list(data["pool"]))
    emit_u32_array(fh, "%s_BUCKET_START" % prefix, data["bucket_start"])
    emit_u32_array(fh, "%s_BUCKET_COUNT" % prefix, data["bucket_count"])
    fh.write("#define %s_SURFACE_COUNT %d\n" % (prefix, data["surface_count"]))
    fh.write("#define %s_CANON_COUNT %d\n\n" % (prefix, data["canon_count"]))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--lexicons", required=True)
    parser.add_argument("--weights", required=True)
    parser.add_argument("--out", required=True)
    parser.add_argument("--zero-mode", default="none",
                        choices=("none", "zero-all", "zero-clause-head", "zero-pair-head"))
    parser.add_argument("--source-label", default="")
    args = parser.parse_args()

    weights, cth, pth, blob_len = load_weights(args.weights, args.zero_mode)
    single, multi, pool, ccc, comp, spaces = build_nfkc_tables()
    lex = load_lexicon_buckets(args.lexicons)

    weights_sha = _sha256(args.weights)
    lex_sha = _sha256(args.lexicons)
    unicode_version = unicodedata.unidata_version

    with open(args.out, "w", encoding="utf-8", newline="\n") as fh:
        fh.write("/* Generated by gen_wasm_data.py; do not edit by hand. */\n")
        fh.write("/* source_weights_sha256: %s (%d bytes) */\n" % (weights_sha, blob_len))
        fh.write("/* source_lexicons_sha256: %s */\n" % lex_sha)
        fh.write("/* unicode_version: %s; python: %s */\n"
                 % (unicode_version, sys.version.split()[0]))
        if args.source_label:
            fh.write("/* source_label: %s */\n" % args.source_label)
        fh.write("/* ablation_zero_mode: %s */\n" % args.zero_mode)
        fh.write("#ifndef SPLIT_WASM_GENERATED_DATA_H\n")
        fh.write("#define SPLIT_WASM_GENERATED_DATA_H\n\n")
        fh.write("#include <stdint.h>\n\n")

        fh.write("#define SPLIT_CLAUSE_THRESHOLD %d\n" % cth)
        fh.write("#define SPLIT_PAIR_THRESHOLD %d\n" % pth)
        fh.write("#define SPLIT_WEIGHT_SCALE %d\n" % WEIGHT_SCALE)
        fh.write("#define SPLIT_FEATURE_SCALE %d\n\n" % FEATURE_SCALE)
        fh.write("static const int32_t SPLIT_WEIGHTS[%d] = {%s};\n\n"
                 % (len(weights), ", ".join(str(w) for w in weights)))

        # NFKD decomposition tables.
        emit_u32_array(fh, "NFKD_SINGLE_CP", [t[0] for t in single])
        emit_u32_array(fh, "NFKD_SINGLE_MAPPED", [t[1] for t in single])
        fh.write("#define NFKD_SINGLE_COUNT %d\n" % len(single))
        emit_u32_array(fh, "NFKD_MULTI_CP", [t[0] for t in multi])
        emit_u32_array(fh, "NFKD_MULTI_OFF", [t[1] for t in multi])
        emit_u32_array(fh, "NFKD_MULTI_LEN", [t[2] for t in multi])
        fh.write("#define NFKD_MULTI_COUNT %d\n" % len(multi))
        emit_u32_array(fh, "NFKD_POOL", pool)
        emit_u32_array(fh, "CCC_CP", [t[0] for t in ccc])
        emit_u8_array(fh, "CCC_VALUE", [t[1] for t in ccc])
        fh.write("#define CCC_COUNT %d\n" % len(ccc))
        emit_u32_array(fh, "COMP_A", [t[0] for t in comp])
        emit_u32_array(fh, "COMP_B", [t[1] for t in comp])
        emit_u32_array(fh, "COMP_CP", [t[2] for t in comp])
        fh.write("#define COMP_COUNT %d\n" % len(comp))
        emit_u32_array(fh, "SPACE_CPS", spaces)
        fh.write("#define SPACE_CP_COUNT %d\n\n" % len(spaces))

        emit_lexicon(fh, "LEX_ACTION", lex["actions"])
        emit_lexicon(fh, "LEX_OBJECT", lex["objects"])

        fh.write("#endif\n")

    print(json.dumps({
        "out": args.out,
        "weights_sha256": weights_sha,
        "lexicons_sha256": lex_sha,
        "zero_mode": args.zero_mode,
        "unicode_version": unicode_version,
        "nfkd_single": len(single),
        "nfkd_multi": len(multi),
        "ccc": len(ccc),
        "compositions": len(comp),
        "spaces": len(spaces),
        "actions": lex["actions"]["surface_count"],
        "objects": lex["objects"]["surface_count"],
    }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
