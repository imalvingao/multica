#!/usr/bin/env python3
"""Clean offline build of the split-model freestanding wasm32 module.

Run this script inside the pinned build image (see Dockerfile.build) with no
network access. It copies the split-model sources to a temporary directory,
regenerates the corpus and weights from source, checks that the regenerated
artifacts match the committed files byte-for-byte, regenerates the C data
header, compiles the freestanding module, and writes a deterministic manifest.

Usage:
  python3 tools/split-model/wasm/build_wasm.py \
      --out-dir /out \
      --source-commit <git-sha> \
      --image-digest sha256:<image-id> \
      [--zero-mode none|zero-all|zero-clause-head|zero-pair-head]

Outputs in --out-dir: model.wasm, generated_data.h, build_manifest.json.
"""

import argparse
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unicodedata

COMPILE_FLAGS = [
    "--target=wasm32-unknown-unknown",
    "-nostdlib",
    "-ffreestanding",
    "-O2",
    "-fno-builtin",
    "-fno-stack-protector",
    "-std=c11",
    "-Itools/split-model/wasm",
    "-Wl,--no-entry",
    "-Wl,--export=alloc",
    "-Wl,--export=generate",
    "-Wl,--strip-all",
    "-Wl,-z,stack-size=65536",
]
SOURCE_FILES = [
    "tools/split-model/split_features.py",
    "tools/split-model/split_model.py",
    "tools/split-model/train_split_model.py",
    "tools/split-model/spec/lexicons.json",
    "tools/split-model/corpus/corpus_common.py",
    "tools/split-model/corpus/authoring_train.py",
    "tools/split-model/corpus/authoring_heldout.py",
    "tools/split-model/corpus/authoring_unseen.py",
    "tools/split-model/wasm/Dockerfile.build",
    "tools/split-model/wasm/gen_wasm_data.py",
    "tools/split-model/wasm/wasm_core.h",
    "tools/split-model/wasm/wasm_features.h",
    "tools/split-model/wasm/model.c",
    "tools/split-model/wasm/build_wasm.py",
]
CORPUS_FILES = ["train.jsonl", "dev.jsonl", "heldout.jsonl", "heldout_unseen.jsonl"]
WEIGHT_FILES = ["weights.bin", "weights.inc", "weights.json", "manifest.json"]


def sha256_bytes(data):
    return hashlib.sha256(data).hexdigest()


def sha256_path(path):
    with open(path, "rb") as fh:
        return sha256_bytes(fh.read())


def run(cmd, cwd):
    proc = subprocess.run(cmd, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if proc.returncode != 0:
        sys.stderr.write(proc.stdout.decode("utf-8", "replace"))
        raise SystemExit("command failed (%d): %s" % (proc.returncode, " ".join(cmd)))
    return proc.stdout.decode("utf-8", "replace")


def command_output(cmd):
    proc = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if proc.returncode != 0:
        return "unavailable"
    return proc.stdout.decode("utf-8", "replace").strip()


def package_inventory():
    out = command_output(["dpkg-query", "-W", "-f=${Package}=${Version}\n"])
    return sorted(line for line in out.splitlines() if line)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--out-dir", required=True)
    parser.add_argument("--source-commit", default="")
    parser.add_argument("--image-digest", default="")
    parser.add_argument("--zero-mode", default="none",
                        choices=("none", "zero-all", "zero-clause-head", "zero-pair-head"))
    parser.add_argument("--repo-root", default="")
    args = parser.parse_args()

    script_dir = os.path.dirname(os.path.abspath(__file__))
    repo_root = os.path.abspath(args.repo_root) if args.repo_root else os.path.abspath(
        os.path.join(script_dir, "..", "..", ".."))
    out_dir = os.path.abspath(args.out_dir)
    os.makedirs(out_dir, exist_ok=True)

    committed = {}
    for name in CORPUS_FILES:
        path = os.path.join(repo_root, "tools", "split-model", "corpus", name)
        if os.path.exists(path):
            committed["corpus/" + name] = sha256_path(path)
    for name in WEIGHT_FILES:
        path = os.path.join(repo_root, "tools", "split-model", "weights", name)
        if os.path.exists(path):
            committed["weights/" + name] = sha256_path(path)
    header_path = os.path.join(repo_root, "tools", "split-model", "wasm", "generated_data.h")
    committed_header = sha256_path(header_path) if os.path.exists(header_path) else ""

    work_root = tempfile.mkdtemp(prefix="split-wasm-build-")
    try:
        model_dir = os.path.join(work_root, "tools", "split-model")
        shutil.copytree(os.path.join(repo_root, "tools", "split-model"), model_dir)
        for name in CORPUS_FILES:
            path = os.path.join(model_dir, "corpus", name)
            if os.path.exists(path):
                os.remove(path)
        for name in WEIGHT_FILES:
            path = os.path.join(model_dir, "weights", name)
            if os.path.exists(path):
                os.remove(path)
        for path in (os.path.join(model_dir, "wasm", "model.wasm"),
                     os.path.join(model_dir, "wasm", "generated_data.h")):
            if os.path.exists(path):
                os.remove(path)

        run([sys.executable, "corpus/authoring_train.py"], model_dir)
        run([sys.executable, "corpus/authoring_heldout.py"], model_dir)
        run([sys.executable, "corpus/authoring_unseen.py"], model_dir)
        run([sys.executable, "train_split_model.py", "--corpus", "corpus", "--out", "weights"],
            model_dir)

        regenerated = {}
        for name in CORPUS_FILES:
            regenerated["corpus/" + name] = sha256_path(os.path.join(model_dir, "corpus", name))
        for name in WEIGHT_FILES:
            regenerated["weights/" + name] = sha256_path(os.path.join(model_dir, "weights", name))
        mismatches = sorted(k for k in committed
                            if committed.get(k) != regenerated.get(k))
        if mismatches:
            raise SystemExit("regenerated artifacts differ from committed files: %s"
                             % ", ".join(mismatches))

        gen_cmd = [sys.executable, "wasm/gen_wasm_data.py",
                   "--lexicons", "spec/lexicons.json",
                   "--weights", "weights/weights.bin",
                   "--out", "wasm/generated_data.h",
                   "--zero-mode", args.zero_mode]
        if args.zero_mode != "none":
            gen_cmd.extend(["--source-label", "ablation:" + args.zero_mode])
        run(gen_cmd, model_dir)
        header_sha = sha256_path(os.path.join(model_dir, "wasm", "generated_data.h"))

        compile_cmd = ["clang"] + COMPILE_FLAGS + ["tools/split-model/wasm/model.c",
                                                   "-o", os.path.join(out_dir, "model.wasm")]
        run(compile_cmd, work_root)
        shutil.copy2(os.path.join(model_dir, "wasm", "generated_data.h"),
                     os.path.join(out_dir, "generated_data.h"))

        wasm_path = os.path.join(out_dir, "model.wasm")
        wasm_sha = sha256_path(wasm_path)
        wasm_bytes = os.path.getsize(wasm_path)

        manifest = {
            "schema": "split-wasm-build.v1",
            "source_commit": args.source_commit,
            "ablation_zero_mode": args.zero_mode,
            "build_image": {
                "digest": args.image_digest,
                "dockerfile": "tools/split-model/wasm/Dockerfile.build",
                "base_image": "golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34",
                "clang_version": command_output(["clang", "--version"]).splitlines()[0],
                "lld_version": command_output(["ld.lld", "--version"]).splitlines()[0],
                "python_version": sys.version.split()[0],
                "unicode_version": unicodedata.unidata_version,
                "packages": package_inventory(),
            },
            "compile": {
                "command": "clang " + " ".join(COMPILE_FLAGS) + " tools/split-model/wasm/model.c -o model.wasm",
                "flags": COMPILE_FLAGS,
            },
            "inputs": {
                "source_files_sha256": {
                    rel: sha256_path(os.path.join(repo_root, rel)) for rel in SOURCE_FILES
                },
                "regenerated_from_source": True,
                "regenerated_matches_committed": True,
                "corpus_sha256": {
                    name: sha256_path(os.path.join(model_dir, "corpus", name))
                    for name in CORPUS_FILES
                },
                "weights_sha256": {
                    name: sha256_path(os.path.join(model_dir, "weights", name))
                    for name in WEIGHT_FILES
                },
                "lexicons_sha256": sha256_path(
                    os.path.join(model_dir, "spec", "lexicons.json")),
                "generated_data_header_sha256": header_sha,
                "committed_generated_data_header_sha256": committed_header,
                "generated_data_header_matches_committed": header_sha == committed_header,
            },
            "output": {
                "wasm_sha256": wasm_sha,
                "wasm_bytes": wasm_bytes,
            },
        }
        manifest_path = os.path.join(out_dir, "build_manifest.json")
        with open(manifest_path, "w", encoding="utf-8", newline="\n") as fh:
            json.dump(manifest, fh, ensure_ascii=False, indent=2, sort_keys=True)
            fh.write("\n")
        print(json.dumps({
            "wasm_sha256": wasm_sha,
            "wasm_bytes": wasm_bytes,
            "generated_data_header_sha256": header_sha,
            "regenerated_matches_committed": True,
        }, indent=2))
    finally:
        shutil.rmtree(work_root, ignore_errors=True)


if __name__ == "__main__":
    main()
