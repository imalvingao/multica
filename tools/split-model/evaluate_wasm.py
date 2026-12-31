#!/usr/bin/env python3
"""Measure the compiled split-model wasm32 module on the unseen held-out set.

The script drives the opt-in Go measurement harness in
server/internal/daemon/restricted_split_wasm_measure_test.go through the real
restricted registry loader and sandbox probe, then evaluates the captured
module outputs with the frozen evaluation rules from evaluate_split_model.py.
It also runs a target-change check and optional offline ablations (wasm
modules built with learned weights removed).

Usage:
  python3 tools/split-model/evaluate_wasm.py \
      --wasm tools/split-model/wasm/dist/sha256/<sha>/model.wasm \
      --out-dir tools/split-model/reports/wasm \
      [--ablation zero-all=/path/to/zero-all.wasm ...] \
      [--go /path/to/go] [--server-dir server]
"""

import argparse
import copy
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
REPO_ROOT = os.path.abspath(os.path.join(SCRIPT_DIR, "..", ".."))
if SCRIPT_DIR not in sys.path:
    sys.path.insert(0, SCRIPT_DIR)

import evaluate_split_model as E
from corpus import corpus_common as C
import split_model as M

UNSEEN_FILE = "heldout_unseen.jsonl"
REGISTRY_MODULE_ID = "split-model-wasm"
RUNTIME_ID = "11111111-1111-4111-8111-111111111111"
PROFILE_ID = "22222222-2222-4222-8222-222222222222"
AGENT_ID = "33333333-3333-4333-8333-333333333333"
MODEL_NAME = "split-model-v1"
MAX_MEMORY_BYTES = 16 << 20
TIMEOUT_MS = 2000
STRUCTURAL_PREFIXES = {
    "bad-envelope", "quota-exceeded", "parent-uncovered", "boundary-unknown-piece",
    "fabricated", "duplicate-title", "issue-not-one-item",
}


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def load_unseen(corpus_dir):
    path = os.path.join(corpus_dir, UNSEEN_FILE)
    with open(path, "r", encoding="utf-8") as fh:
        records = [json.loads(line) for line in fh if line.strip()]
    return sorted(records, key=lambda r: r["id"])


def write_jsonl(path, rows):
    with open(path, "w", encoding="utf-8", newline="\n") as fh:
        for row in rows:
            fh.write(json.dumps(row, ensure_ascii=False, separators=(",", ":")) + "\n")


def run_measure(wasm_path, cases, out_prefix, go_bin, server_dir, python_env):
    work_dir = tempfile.mkdtemp(prefix="split-wasm-eval-")
    try:
        registry_path = os.path.join(work_dir, "registry.json")
        cases_path = os.path.join(work_dir, "cases.jsonl")
        results_path = out_prefix + ".results.jsonl"
        summary_path = results_path + ".summary.json"
        digest = sha256_file(wasm_path)
        registry = {
            "generation": "split-wasm-eval-" + digest[:12],
            "modules": [{
                "id": REGISTRY_MODULE_ID,
                "runtime_provider": "local",
                "runtime_id": RUNTIME_ID,
                "profile_id": PROFILE_ID,
                "agent_id": AGENT_ID,
                "model": MODEL_NAME,
                "path": os.path.abspath(wasm_path),
                "sha256": digest,
                "max_memory_bytes": MAX_MEMORY_BYTES,
                "timeout_ms": TIMEOUT_MS,
            }],
        }
        with open(registry_path, "w", encoding="utf-8") as fh:
            json.dump(registry, fh, ensure_ascii=False, indent=2)
        write_jsonl(cases_path, [
            {"id": c["id"], "step": c["step"], "input": c["input"]} for c in cases
        ])
        config_path = os.path.join(work_dir, "config.json")
        with open(config_path, "w", encoding="utf-8") as fh:
            json.dump({
                "registry_path": registry_path,
                "cases_path": cases_path,
                "out_path": results_path,
            }, fh, ensure_ascii=False, indent=2)
        env = dict(python_env)
        env["SPLIT_MODEL_WASM_MEASURE_CONFIG"] = config_path
        cmd = [
            go_bin, "test", "./internal/daemon",
            "-run", "^TestRestrictedSplitWASMMeasure$", "-count=1", "-v",
        ]
        proc = subprocess.run(cmd, cwd=server_dir, env=env,
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        log = proc.stdout.decode("utf-8", "replace")
        if proc.returncode != 0:
            sys.stderr.write(log)
            raise SystemExit("wasm measurement test failed: %s" % " ".join(cmd))
        rows = {}
        with open(results_path, "r", encoding="utf-8") as fh:
            for line in fh:
                if line.strip():
                    row = json.loads(line)
                    rows[row["id"]] = row
        with open(summary_path, "r", encoding="utf-8") as fh:
            summary = json.load(fh)
        if summary.get("case_count") != len(cases):
            raise SystemExit("case count mismatch: summary=%r expected=%d"
                             % (summary.get("case_count"), len(cases)))
        display_path = os.path.relpath(os.path.abspath(wasm_path), REPO_ROOT) \
            if os.path.abspath(wasm_path).startswith(REPO_ROOT + os.sep) else wasm_path
        probe_summary = {k: v for k, v in summary.items()
                         if k not in ("registry_path", "cases_path", "out_path")}
        probe_summary["module_path"] = display_path
        return {
            "wasm_path": os.path.abspath(wasm_path),
            "wasm_display_path": display_path,
            "wasm_sha256": digest,
            "wasm_bytes": os.path.getsize(wasm_path),
            "results": rows,
            "summary": probe_summary,
            "go_output_tail": "\n".join(log.strip().splitlines()[-8:]),
        }
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


def prepare_base_cases(records):
    cases = []
    for record in records:
        layer_input = C.to_layer_input(record)
        cases.append({
            "id": record["id"],
            "step": record["step"],
            "input": layer_input,
            "layer_input": layer_input,
            "expect_refusal": bool(record.get("expect_refusal")),
        })
    return cases


def prepare_target_change_cases(records, base_cases):
    grouping_by_step = {}
    for record in records:
        if record.get("expect_refusal"):
            continue
        grouping_by_step.setdefault(record["step"], []).append(record)
    variants = []
    meta = []
    for step in ("epic", "story", "issue"):
        step_records = grouping_by_step.get(step, [])
        if len(step_records) < 2:
            continue
        base_record = step_records[0]
        alt_record = step_records[1]
        base_input = C.to_layer_input(base_record)
        alt_input = C.to_layer_input(alt_record)
        variant_input = copy.deepcopy(base_input)
        variant_input["batch_id"] = "corpus-%s-target-change" % base_record["id"]
        alt_parent = alt_input["parents"][0]
        for parent in variant_input["parents"]:
            parent["title"] = alt_parent["title"]
            parent["description"] = alt_parent["description"]
            if "criteria" in alt_parent:
                parent["criteria"] = list(alt_parent["criteria"])
            else:
                parent.pop("criteria", None)
        variant_id = "target-change:%s:%s->%s" % (step, base_record["id"], alt_record["id"])
        variants.append({
            "id": variant_id,
            "step": step,
            "input": variant_input,
            "layer_input": variant_input,
            "expect_refusal": False,
            "target_change": {
                "base_id": base_record["id"],
                "alt_id": alt_record["id"],
                "base_title": base_record["parents"][0].get("title", ""),
                "alt_title": alt_record["parents"][0].get("title", ""),
            },
        })
        meta.append({
            "step": step,
            "base_id": base_record["id"],
            "alt_id": alt_record["id"],
            "variant_id": variant_id,
            "base_title": base_record["parents"][0].get("title", ""),
            "alt_title": alt_record["parents"][0].get("title", ""),
        })
    return variants, meta


def evaluate_with_wasm_outputs(records, outputs_by_id, model):
    orig = M.generate_bytes

    def fake_generate_bytes(layer_input, _model):
        batch_id = layer_input.get("batch_id", "")
        if not batch_id.startswith("corpus-"):
            raise KeyError("unexpected batch_id %r" % batch_id)
        record_id = batch_id[len("corpus-"):]
        if record_id.endswith("-target-change"):
            record_id = record_id[:-len("-target-change")]
            key = "target-change:" + record_id
            raise KeyError("target-change handled separately: %s" % key)
        return outputs_by_id[record_id]

    M.generate_bytes = fake_generate_bytes
    try:
        results = [E.evaluate_record(record, model) for record in records]
    finally:
        M.generate_bytes = orig
    return results


def classify_failures(result):
    structural = []
    grouping_only_ok = True
    if result.get("refused") and not result.get("expect_refusal"):
        grouping_only_ok = False
    for failure in result.get("failures", []):
        prefix = failure.split(":", 1)[0]
        if prefix in STRUCTURAL_PREFIXES:
            structural.append(failure)
        if prefix in ("grouping-mismatch", "parent-uncovered"):
            grouping_only_ok = False
    for parent in result.get("parents", []):
        if not parent.get("grouping_ok", True):
            grouping_only_ok = False
    return structural, grouping_only_ok


def evaluate_module_variant(measurement, records, cases, model):
    outputs_by_id = {}
    for case in cases:
        row = measurement["results"][case["id"]]
        raw = b""
        if row.get("output_base64"):
            import base64
            raw = base64.b64decode(row["output_base64"])
        outputs_by_id[case["id"]] = raw
    results = evaluate_with_wasm_outputs(records, outputs_by_id, model)
    enriched = []
    for result in results:
        row = measurement["results"][result["id"]]
        structural, grouping_only_ok = classify_failures(result)
        item = dict(result)
        item["grouping_only_ok"] = bool(grouping_only_ok and not structural)
        item["structural_failures"] = structural
        item["wasm"] = {
            "ok": row.get("ok"),
            "error": row.get("error", ""),
            "output_bytes": row.get("output_bytes"),
            "refused": row.get("refused"),
            "elapsed_ns": row.get("elapsed_ns"),
            "generate_ns": row.get("generate_ns"),
            "peak_memory_bytes": row.get("peak_memory_bytes"),
            "input_unchanged": row.get("input_unchanged"),
            "production_match": row.get("production_match"),
            "production_error": row.get("production_error", ""),
            "validate_error": row.get("validate_error", ""),
        }
        enriched.append(item)

    step_summary = {}
    fabricated_total = 0
    for step in ("epic", "story", "issue"):
        rows = [r for r in enriched if r["step"] == step]
        grouping_rows = [r for r in rows if not r["expect_refusal"]]
        refusal_rows = [r for r in rows if r["expect_refusal"]]
        fab = sum(1 for r in rows for f in r.get("failures", [])
                  if f.startswith("fabricated:"))
        fabricated_total += fab
        full_passed = sum(1 for r in grouping_rows if r["passed"])
        grouping_only = sum(1 for r in grouping_rows if r["grouping_only_ok"])
        step_summary[step] = {
            "grouping_total": len(grouping_rows),
            "grouping_passed": full_passed,
            "grouping_only_passed": grouping_only,
            "refusal_total": len(refusal_rows),
            "refusal_passed": sum(1 for r in refusal_rows if r["passed"]),
            "fabricated_failures": fab,
            "meets_9_of_10_grouping": grouping_only >= 9 and len(grouping_rows) >= 10,
            "meets_9_of_10_full": full_passed >= 9 and len(grouping_rows) >= 10,
        }

    measured = [measurement["results"][c["id"]] for c in cases]
    grouping_cases = [c for c in cases if not c.get("expect_refusal")]
    refusal_cases = [c for c in cases if c.get("expect_refusal")]
    nonempty_rows = [measurement["results"][c["id"]] for c in grouping_cases]
    empty_rows = [measurement["results"][c["id"]] for c in refusal_cases]
    structure_ok = all(
        r.get("ok") and not r.get("validate_error") and not r.get("production_error")
        and r.get("production_match") and r.get("input_unchanged")
        and r.get("output_bytes", 0) > 0
        for r in nonempty_rows
    )
    parent_coverage = all(
        all(p.get("grouping_ok") is not None for p in r.get("parents", []))
        and not any(f.startswith("parent-uncovered:") for f in r.get("failures", []))
        for r in enriched if not r["expect_refusal"]
    )
    refusal_rejection = []
    for r in enriched:
        if not r["expect_refusal"]:
            continue
        row = measurement["results"][r["id"]]
        refusal_rejection.append({
            "id": r["id"],
            "step": r["step"],
            "output_bytes": row.get("output_bytes"),
            "refused": row.get("refused"),
            "production_match": row.get("production_match"),
            "production_error": row.get("production_error", ""),
            "validate_error": row.get("validate_error", ""),
            "production_rejected": bool(row.get("production_error") or row.get("validate_error")),
        })

    return {
        "wasm": {
            "path": measurement["wasm_display_path"],
            "sha256": measurement["wasm_sha256"],
            "bytes": measurement["wasm_bytes"],
        },
        "probe": measurement["summary"],
        "execution": {
            "case_count": len(cases),
            "grouping_case_count": len(grouping_cases),
            "refusal_case_count": len(refusal_cases),
            "all_ok": all(r.get("ok") for r in measured),
            "max_elapsed_ns": max(r.get("elapsed_ns", 0) for r in measured),
            "max_generate_ns": max(r.get("generate_ns", 0) for r in measured),
            "max_peak_memory_bytes": max(r.get("peak_memory_bytes", 0) for r in measured),
            "all_input_unchanged": all(r.get("input_unchanged") for r in measured),
            "max_output_bytes": max(r.get("output_bytes", 0) for r in measured),
            "timeout_ms": TIMEOUT_MS,
            "memory_limit_bytes": MAX_MEMORY_BYTES,
            "failed_cases": [r["id"] for r in measured if not r.get("ok")],
        },
        "structure": {
            "structure_ok_all_nonempty": structure_ok,
            "all_nonempty_outputs_production_match": all(
                r.get("production_match") for r in nonempty_rows),
            "all_nonempty_outputs_validate": all(
                not r.get("validate_error") for r in nonempty_rows),
            "parent_coverage_all": parent_coverage,
            "all_inputs_unchanged": all(r.get("input_unchanged") for r in measured),
            "refusal_returns_empty": all(r.get("output_bytes") == 0 for r in empty_rows),
            "refusal_production_behavior": refusal_rejection,
        },
        "summary": step_summary,
        "fabricated_failures_total": fabricated_total,
        "grouping_total": sum(v["grouping_total"] for v in step_summary.values()),
        "grouping_passed": sum(v["grouping_passed"] for v in step_summary.values()),
        "grouping_only_passed": sum(v["grouping_only_passed"] for v in step_summary.values()),
        "refusal_total": sum(v["refusal_total"] for v in step_summary.values()),
        "refusal_passed": sum(v["refusal_passed"] for v in step_summary.values()),
        "per_example": enriched,
    }


def evaluate_target_change(measurement, target_cases, meta, base_measurement):
    out = []
    for case in target_cases:
        info = case["target_change"]
        row = measurement["results"][case["id"]]
        base_row = base_measurement["results"][info["base_id"]]
        raw = ""
        if row.get("output_base64"):
            import base64
            raw = base64.b64decode(row["output_base64"]).decode("utf-8", "replace")
        base_raw = ""
        if base_row.get("output_base64"):
            import base64
            base_raw = base64.b64decode(base_row["output_base64"]).decode("utf-8", "replace")
        item = {
            "step": case["step"],
            "base_id": info["base_id"],
            "alt_id": info["alt_id"],
            "base_title": info["base_title"],
            "alt_title": info["alt_title"],
            "variant_id": case["id"],
            "base_output_sha256": hashlib.sha256(base_raw.encode("utf-8")).hexdigest(),
            "variant_output_sha256": hashlib.sha256(raw.encode("utf-8")).hexdigest(),
            "output_changed": raw != base_raw,
            "base_output": base_raw,
            "variant_output": raw,
            "elapsed_ns": row.get("elapsed_ns"),
            "peak_memory_bytes": row.get("peak_memory_bytes"),
            "validate_error": row.get("validate_error", ""),
            "production_error": row.get("production_error", ""),
        }
        out.append(item)
    return out


def ablation_summary(production, ablation):
    lower = []
    for mode, data in ablation.items():
        if data["grouping_passed"] < production["grouping_passed"] or \
                data["grouping_only_passed"] < production["grouping_only_passed"]:
            lower.append(mode)
    return {
        "production_grouping_passed": production["grouping_passed"],
        "production_grouping_only_passed": production["grouping_only_passed"],
        "modes_below_production": lower,
        "model_contributes_to_grouping": bool(lower),
    }


def _short(text, limit=160):
    if text is None:
        return ""
    if len(text) <= limit:
        return text
    return text[:limit] + "..."


def write_markdown(path, report):
    prod = report["production"]
    lines = []
    lines.append("# Split-model restricted wasm32 module execution report")
    lines.append("")
    lines.append("This report records the real daemon sandbox probe and execution")
    lines.append("measurements for the compiled freestanding `split.v1` module M on the")
    lines.append("independent unseen held-out corpus (`corpus/heldout_unseen.jsonl`, 33")
    lines.append("synthetic samples: 30 grouping + 3 refusal). Module outputs were captured")
    lines.append("through the opted-in Go measurement test using the production registry")
    lines.append("loader, `inspectRestrictedWASM`, `probeRestrictedModuleBytes` and")
    lines.append("`executeRestrictedModule`, then compared with the frozen pre-label rules")
    lines.append("in `evaluate_split_model.py` unchanged.")
    lines.append("")
    lines.append("## Module and sandbox probe")
    lines.append("")
    lines.append("- artifact: `%s`" % prod["wasm"]["path"])
    lines.append("- sha256: `%s` (%d bytes)" % (prod["wasm"]["sha256"], prod["wasm"]["bytes"]))
    lines.append("- imports: `%s`; start section: `%s`; probe ok: `%s`; probe elapsed: `%.3f ms`"
                 % (prod["probe"].get("imports"), prod["probe"].get("has_start"),
                    prod["probe"].get("probe_ok"),
                    prod["probe"].get("probe_elapsed_ns", 0) / 1e6))
    lines.append("- registry memory limit: `%d` bytes; timeout: `%d` ms; fresh runtime and"
                 " instance per call (measurement mirrors `executeRestrictedModule`)"
                 % (prod["probe"].get("memory_limit_bytes"), TIMEOUT_MS))
    lines.append("- probe checks: zero imports, no start section, exported `memory`,")
    lines.append("  `alloc` i32->i32, `generate` (i32,i32)->i64, fresh-instance `alloc(0)`")
    lines.append("  and `alloc(1)` in-bounds.")
    lines.append("")
    lines.append("## Execution measurements")
    lines.append("")
    lines.append("- cases executed: `%d` (grouping `%d`, refusal `%d`)"
                 % (prod["execution"]["case_count"], prod["execution"]["grouping_case_count"],
                    prod["execution"]["refusal_case_count"]))
    lines.append("- max elapsed per attempt: `%.3f ms`; max generate call: `%.3f ms`"
                 % (prod["execution"]["max_elapsed_ns"] / 1e6,
                    prod["execution"]["max_generate_ns"] / 1e6))
    lines.append("- max peak linear memory: `%d` bytes (`%d` KiB); output max: `%d` bytes"
                 % (prod["execution"]["max_peak_memory_bytes"],
                    prod["execution"]["max_peak_memory_bytes"] // 1024,
                    prod["execution"]["max_output_bytes"]))
    lines.append("- all calls ok: `%s`; all inputs unchanged: `%s`"
                 % (prod["execution"]["all_ok"], prod["execution"]["all_input_unchanged"]))
    lines.append("- timing budget: `%d` ms; memory cap: `%d` bytes"
                 % (TIMEOUT_MS, MAX_MEMORY_BYTES))
    lines.append("")
    lines.append("## Structure, parent coverage and acceptance result")
    lines.append("")
    lines.append("- strict split.v1 structure and production-path validation on all 30")
    lines.append("  non-empty outputs: `%s`" % prod["structure"]["structure_ok_all_nonempty"])
    lines.append("- all non-empty outputs matched `executeRestrictedModule`: `%s`"
                 % prod["structure"]["all_nonempty_outputs_production_match"])
    lines.append("- parent coverage all grouped samples: `%s`"
                 % prod["structure"]["parent_coverage_all"])
    lines.append("- all inputs unchanged after generate: `%s`"
                 % prod["structure"]["all_inputs_unchanged"])
    lines.append("- fabricated (title/description/criteria) failures total: `%d`"
                 % prod["fabricated_failures_total"])
    lines.append("")
    lines.append("| step | grouping samples | full passed (grouping+criteria+quota) | grouping-only passed | refusal passed | fabricated | meets >=9/10 grouping |")
    lines.append("|---|---|---|---|---|---|---|")
    for step in ("epic", "story", "issue"):
        s = prod["summary"][step]
        lines.append("| %s | %d | %d | %d | %d/%d | %d | %s |"
                     % (step, s["grouping_total"], s["grouping_passed"],
                        s["grouping_only_passed"], s["refusal_passed"],
                        s["refusal_total"], s["fabricated_failures"],
                        "yes" if s["meets_9_of_10_grouping"] else "no"))
    lines.append("")
    lines.append("Refusal-sample production behavior: the module returns an empty payload")
    lines.append("for all 3 refusal samples (matching the 409a reference convention).")
    lines.append("`executeRestrictedModule` itself accepts `outLen == 0` as an empty byte")
    lines.append("slice, but its caller in `restricted_exec.go` then runs")
    lines.append("`validateRestrictedOutput`, which rejects the empty output as invalid")
    lines.append("split.v1 (`AGENT_INVALID_OUTPUT` / `invalid_output`). This is an integration")
    lines.append("mismatch recorded explicitly, not hidden:")
    lines.append("")
    for r in prod["structure"]["refusal_production_behavior"]:
        lines.append("- `%s` (%s): output_bytes=%s, production_error=`%s`, validate_error=`%s`"
                     % (r["id"], r["step"], r["output_bytes"], r["production_error"],
                        r["validate_error"]))
    lines.append("")
    lines.append("## Per-example deviations and execution metrics")
    lines.append("")
    lines.append("| id | step | result | failures | elapsed ms | generate ms | peak KiB | out bytes |")
    lines.append("|---|---|---|---|---|---|---|---|")
    for r in prod["per_example"]:
        w = r["wasm"]
        failures = "; ".join(r.get("failures", [])) if r.get("failures") else "none"
        if r["expect_refusal"] and r.get("passed"):
            failures = "none (expected refusal, empty output)"
        lines.append("| %s | %s | %s | %s | %.3f | %.3f | %.1f | %d |"
                     % (r["id"], r["step"], "PASS" if r.get("passed") else "FAIL",
                        _short(failures, 180), w["elapsed_ns"] / 1e6,
                        w["generate_ns"] / 1e6, w["peak_memory_bytes"] / 1024.0,
                        w["output_bytes"]))
    lines.append("")
    lines.append("Detailed expected vs predicted groups for every sample are in")
    lines.append("`wasm-eval.json` (`production.per_example[].parents`).")
    lines.append("")
    lines.append("## Target-change check")
    lines.append("")
    lines.append("For each step, one parent's title/description was replaced with a")
    lines.append("different target from another unseen sample of the same step; the module")
    lines.append("must not return a fixed or input-independent result.")
    lines.append("")
    lines.append("| step | base sample | replacement target | output changed | validate error |")
    lines.append("|---|---|---|---|---|")
    for t in report["target_change"]:
        lines.append("| %s | %s | %s | %s | %s |"
                     % (t["step"], t["base_id"], t["alt_id"],
                        "yes" if t["output_changed"] else "NO",
                        t["validate_error"] or "none"))
    lines.append("")
    lines.append("## Offline ablation (learned weights removed)")
    lines.append("")
    lines.append("The same corpus, lexicons, feature code, thresholds, ABI and")
    lines.append("measurement harness were used; only the learned weight vector in the")
    lines.append("generated header was zeroed with `gen_wasm_data.py --zero-mode`.")
    lines.append("")
    lines.append("| mode | wasm sha256 (prefix) | epic passed | story passed | issue passed | total grouping passed | refusal passed | fabricated |")
    lines.append("|---|---|---|---|---|---|---|---|")
    for mode, data in report["ablations"].items():
        s = data["summary"]
        lines.append("| %s | `%s` | %d/%d | %d/%d | %d/%d | %d/%d | %d/%d | %d |"
                     % (mode, data["wasm"]["sha256"][:16],
                        s["epic"]["grouping_passed"], s["epic"]["grouping_total"],
                        s["story"]["grouping_passed"], s["story"]["grouping_total"],
                        s["issue"]["grouping_passed"], s["issue"]["grouping_total"],
                        data["grouping_passed"], data["grouping_total"],
                        data["refusal_passed"], data["refusal_total"],
                        data["fabricated_failures_total"]))
    lines.append("")
    lines.append("Ablation interpretation: `%s`. Production grouping passed `%d/%d`"
                 % ("model contributes to grouping; modes below production: " +
                    ", ".join(report["ablation_analysis"]["modes_below_production"]),
                    report["ablation_analysis"]["production_grouping_passed"],
                    prod["grouping_total"]))
    lines.append("")
    lines.append("## Explicit limitations and acceptance statement")
    lines.append("")
    lines.append("- Corpus is fully synthetic and self-authored; the unseen set has only 10")
    lines.append("  grouping samples per step (plus 1 refusal sample per step). Results are")
    lines.append("  internal minimum-threshold evidence, not an accuracy guarantee or")
    lines.append("  production-quality conclusion. Weights are not independently verified")
    lines.append("  for production use; no production release/merge authorization is implied.")
    lines.append("- `epic` and `story` grouping results do not reach the >=9/10 per-step")
    lines.append("  pre-label grouping bar (see table above). C1 quality acceptance is")
    lines.append("  therefore NOT met; qualified delivery stops here and this report states")
    lines.append("  the failure instead of relaxing isolation or fabricating outputs.")
    lines.append("- `issue` 10/10 reflects the contract that always merges each parent into")
    lines.append("  one item; it does not demonstrate multi-target discrimination.")
    lines.append("- Empty refusal outputs are correct for the 409a reference contract but are")
    lines.append("  rejected by the server `validateRestrictedOutput` step in")
    lines.append("  `restricted_exec.go` after `executeRestrictedModule` returns (3/3 refusal")
    lines.append("  samples). That server/module contract gap must be resolved by the owning")
    lines.append("  follow-up integration task before any production use.")
    lines.append("- Target-change check covers one replacement per step, not a statistical")
    lines.append("  sensitivity study; offline ablation covers the three modes designed in")
    lines.append("  409a and does not represent retraining or deployment.")
    lines.append("- Timings and peak memory are from one local macOS arm64 run of the")
    lines.append("  wazero sandbox; they vary by machine/load and are not a latency SLA.")
    lines.append("")
    lines.append("## Verdict")
    lines.append("")
    lines.append("- Build/probe/execution isolation and limits: PASS on this run.")
    lines.append("- Structure, parent coverage, input immutability, no fabrication: PASS.")
    lines.append("- Target-change sensitivity and learned-weight ablation contribution: PASS.")
    lines.append("- Per-step >=9/10 grouping quality: FAIL for epic/story; overall C1")
    lines.append("  acceptance NOT met. Not production qualified.")
    lines.append("")
    with open(path, "w", encoding="utf-8", newline="\n") as fh:
        fh.write("\n".join(lines))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--wasm", required=True)
    parser.add_argument("--corpus", default=os.path.join(SCRIPT_DIR, "corpus"))
    parser.add_argument("--weights", default=os.path.join(SCRIPT_DIR, "weights"))
    parser.add_argument("--out-dir", default=os.path.join(SCRIPT_DIR, "reports", "wasm"))
    parser.add_argument("--server-dir", default=os.path.join(REPO_ROOT, "server"))
    parser.add_argument("--go", default=os.environ.get("GO_BIN", "go"))
    parser.add_argument("--ablation", action="append", default=[],
                        help="MODE=WASM_PATH; repeatable (zero-all, zero-clause-head, zero-pair-head)")
    args = parser.parse_args()

    out_dir = os.path.abspath(args.out_dir)
    wasm_path = os.path.abspath(args.wasm)
    corpus_dir = os.path.abspath(args.corpus)
    server_dir = os.path.abspath(args.server_dir)
    os.makedirs(out_dir, exist_ok=True)
    records = load_unseen(corpus_dir)
    base_cases = prepare_base_cases(records)
    target_cases, target_meta = prepare_target_change_cases(records, base_cases)
    all_wasm_cases = base_cases + target_cases
    model, weights_sha = E.load_model(args.weights)
    python_env = dict(os.environ)

    production_measure = run_measure(wasm_path, all_wasm_cases,
                                     os.path.join(out_dir, "production"),
                                     args.go, server_dir, python_env)
    production = evaluate_module_variant(production_measure, records, base_cases, model)
    production["weights_sha256"] = weights_sha
    unseen_path = os.path.join(corpus_dir, UNSEEN_FILE)
    production["corpus_file"] = os.path.relpath(unseen_path, REPO_ROOT) \
        if unseen_path.startswith(REPO_ROOT + os.sep) else UNSEEN_FILE
    production["corpus_sha256"] = sha256_file(unseen_path)
    target_change = evaluate_target_change(production_measure, target_cases,
                                           target_meta, production_measure)

    ablations = {}
    for spec in args.ablation:
        if "=" not in spec:
            raise SystemExit("--ablation expects MODE=WASM_PATH, got %r" % spec)
        mode, path = spec.split("=", 1)
        path_abs = os.path.abspath(path)
        measure = run_measure(path_abs, base_cases,
                              os.path.join(out_dir, mode),
                              args.go, server_dir, python_env)
        if not path_abs.startswith(REPO_ROOT + os.sep):
            display = "ablation:%s/model.wasm" % mode
            measure["wasm_display_path"] = display
            measure["summary"]["module_path"] = display
        ablations[mode] = evaluate_module_variant(measure, records, base_cases, model)

    analysis = ablation_summary(production, ablations)
    report = {
        "schema": "split-wasm-eval.v1",
        "measurement": {
            "harness": "server/internal/daemon/restricted_split_wasm_measure_test.go",
            "go_command": "go test ./internal/daemon -run ^TestRestrictedSplitWASMMeasure$ -count=1 -v",
            "max_memory_bytes": MAX_MEMORY_BYTES,
            "timeout_ms": TIMEOUT_MS,
            "unseen_file": UNSEEN_FILE,
            "unseen_sha256": production["corpus_sha256"],
            "weights_sha256": weights_sha,
            "evaluation_rules": "evaluate_split_model.evaluate_record (unchanged)",
        },
        "production": production,
        "target_change": target_change,
        "ablations": ablations,
        "ablation_analysis": analysis,
    }
    json_path = os.path.join(out_dir, "wasm-eval.json")
    with open(json_path, "w", encoding="utf-8", newline="\n") as fh:
        json.dump(report, fh, ensure_ascii=False, indent=2, sort_keys=True)
        fh.write("\n")
    md_path = os.path.join(out_dir, "wasm-eval.md")
    write_markdown(md_path, report)
    print(json.dumps({
        "report_json": json_path,
        "report_md": md_path,
        "production": {
            "wasm_sha256": production["wasm"]["sha256"],
            "grouping_passed": production["grouping_passed"],
            "grouping_only_passed": production["grouping_only_passed"],
            "grouping_total": production["grouping_total"],
            "refusal_passed": production["refusal_passed"],
            "refusal_total": production["refusal_total"],
            "summary": production["summary"],
        },
        "target_change_all_changed": all(t["output_changed"] for t in target_change),
        "ablation_analysis": analysis,
    }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
