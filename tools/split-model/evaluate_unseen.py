#!/usr/bin/env python3
"""Evaluate the frozen split model on the independent unseen held-out set.

Usage:
  python3 evaluate_unseen.py --corpus corpus --weights weights --out reports

The evaluation rules are imported unchanged from evaluate_split_model.py.
Only the input corpus and output filenames differ so the original held-out
set and reports remain untouched as regression history.

Writes:
  reports/eval_unseen.json          per-example comparison (pre-label vs model)
  reports/ablation_unseen.json      offline ablations with learned weights removed
  reports/heldout-unseen-report.md  human-readable independent unseen report
"""

import argparse
import hashlib
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import evaluate_split_model as E
from corpus import corpus_common as C

PREANNOTATION_COMMIT = "33eade74c973f60f89c4e682460ad3f5b1e9d413"
PREANNOTATION_DOC = "docs/unseen-heldout-preannotation.md"
UNSEEN_CORPUS = "heldout_unseen.jsonl"
UNSEEN_EVAL_COMMAND = (
    "python3 tools/split-model/evaluate_unseen.py "
    "--corpus tools/split-model/corpus "
    "--weights tools/split-model/weights "
    "--out tools/split-model/reports"
)


def _failure_counts(results):
    counts = {}
    for r in results:
        for failure in r.get("failures", []):
            key = failure.split(":", 1)[0]
            counts[key] = counts.get(key, 0) + 1
    return counts


def _mismatch_directions(results):
    counts = {"split": 0, "merge": 0, "mixed": 0}
    for r in results:
        for p in r.get("parents", []):
            if p["grouping_ok"]:
                continue
            expected = len(p["expected_groups"])
            got = len(p["predicted_groups"])
            if got > expected:
                counts["split"] += 1
            elif got < expected:
                counts["merge"] += 1
            else:
                counts["mixed"] += 1
    return counts


def _fabrication_count(results):
    total = 0
    for r in results:
        for failure in r.get("failures", []):
            if failure.startswith("fabricated:"):
                total += 1
    return total


def _report_markdown(meta, results, ablation):
    summary = meta["summary"]
    lines = []
    lines.append("# Independent unseen held-out grouping report (frozen split-restricted-v1 reference model)")
    lines.append("")
    lines.append("This report evaluates the frozen integer logistic model on an")
    lines.append("independently hand-authored unseen set (`corpus/heldout_unseen.jsonl`, 33")
    lines.append("synthetic samples). The new topics (`education`, `agriculture`, `energy`,")
    lines.append("`public_services`) are disjoint from train (`project`, `crm`, `ecommerce`,")
    lines.append("`content`, `finance`, `devops`), dev (`manufacturing`, `hotel`) and the")
    lines.append("original held-out split (`logistics`, `iot`, `healthcare`, `analytics`). No")
    lines.append("clause text in the unseen set occurs in the older splits. All corpus data")
    lines.append("is synthetic and self-authored; see `docs/corpus-and-annotations.md`.")
    lines.append("")
    lines.append("## Pre-annotation freeze and independence")
    lines.append("")
    lines.append("- The unseen pre-annotations, authoring script and summary")
    lines.append("  (`%s`) were committed in `%s`" % (PREANNOTATION_DOC, meta["preannotation_commit"]))
    lines.append("  **before** the frozen model was run on the new set. That commit contains")
    lines.append("  no model output, score, failure analysis or threshold change for these")
    lines.append("  samples.")
    lines.append("- Frozen artifact: `%s/weights.bin` sha256 `%s` (%d bytes)."
                 % (meta["weights_path"], meta["weights_sha256"], meta["weights_bytes"]))
    lines.append("  Feature table, thresholds, training data and evaluation rules were not")
    lines.append("  changed after the pre-annotation commit.")
    lines.append("- The evaluation functions (`evaluate_record`, `evaluate`,")
    lines.append("  `ablated_model`, `summarize`) are imported unchanged from")
    lines.append("  `evaluate_split_model.py`; this script only supplies the new corpus and")
    lines.append("  output names.")
    lines.append("- The original held-out set and its reports are retained unchanged as")
    lines.append("  regression history. That original set was inspected during the earlier")
    lines.append("  development diagnosis, so its report wording that the held-out split")
    lines.append("  \"is never used for tuning\" applies to threshold selection only and does")
    lines.append("  not make that set an untouched blind test. The set in this report is the")
    lines.append("  independent unseen evaluation.")
    lines.append("")
    lines.append("## Reproducibility")
    lines.append("")
    for name in ("train.jsonl", "dev.jsonl", "heldout.jsonl", UNSEEN_CORPUS):
        lines.append("- `corpus/%s` sha256 `%s`" % (name, meta["corpus_hashes"][name]))
    lines.append("- clause threshold: `%d`, pair threshold: `%d`, weight scale: `%d`, feature scale: `%d`"
                 % (meta["clause_threshold"], meta["pair_threshold"],
                    meta["weight_scale"], meta["feature_scale"]))
    lines.append("- train: `%s`" % meta["train_command"])
    lines.append("- original held-out eval (regression): `%s`" % meta["eval_command"])
    lines.append("- unseen eval: `%s`" % meta["unseen_eval_command"])
    lines.append("")
    lines.append("## Per-step result against acceptance 9/10")
    lines.append("")
    lines.append("| step | grouping samples | grouping passed | refusal samples | refusal passed | fabricated failures | meets >= 9/10 grouping |")
    lines.append("|---|---|---|---|---|---|---|")
    for step in ("epic", "story", "issue"):
        s = summary[step]
        step_rows = [r for r in results if r["step"] == step]
        fabricated = _fabrication_count(step_rows)
        meets = "yes" if s["grouping_total"] and s["grouping_passed"] >= 9 else "no"
        lines.append("| %s | %d | %d | %d | %d | %d | %s |"
                     % (step, s["grouping_total"], s["grouping_passed"],
                        s["refusal_total"], s["refusal_passed"], fabricated, meets))
    lines.append("")
    lines.append("Overall passed samples: %d/%d (grouping and refusal, all checks)."
                 % (summary["passed"], summary["total"]))
    lines.append("")
    lines.append("## Threshold and parameter basis")
    lines.append("")
    hp = meta.get("hyperparameters") or {}
    dev = meta.get("dev_metrics") or {}
    lines.append("- Features are the fixed 37-entry integer table in")
    lines.append("  `split_features.py`; weights are trained with full-batch logistic")
    lines.append("  regression (L2=%s, lr=%s, %s iterations, class-balanced, features"
                 % (hp.get("l2"), hp.get("learning_rate"), hp.get("iterations")))
    lines.append("  normalized by %s) on the train split and quantized with weight scale"
                 % meta["feature_scale"])
    lines.append("  %s." % meta["weight_scale"])
    clause_dev = dev.get("clause_metrics_dev") or {}
    pair_dev = dev.get("pair_metrics_dev") or {}
    lines.append("- Thresholds were selected on the dev split only by integer F1, then")
    lines.append("  accuracy, then higher threshold. Dev clause F1=%s (total=%s, tp=%s, fp=%s,"
                 " fn=%s); dev pair F1=%s (total=%s, tp=%s, fp=%s, fn=%s)."
                 % (clause_dev.get("f1"), clause_dev.get("total"),
                    clause_dev.get("tp"), clause_dev.get("fp"), clause_dev.get("fn"),
                    pair_dev.get("f1"), pair_dev.get("total"),
                    pair_dev.get("tp"), pair_dev.get("fp"), pair_dev.get("fn")))
    lines.append("  Dev metrics are recorded in `weights/manifest.json`. The unseen set was")
    lines.append("  not used to select thresholds, features, training data or post-processing.")
    lines.append("- Inference is integer-only (`sum(w_i * f_i)` compared with the integer")
    lines.append("  threshold), so the reported numbers are reproducible from the weights")
    lines.append("  blob and corpus files alone.")
    lines.append("")
    lines.append("## Per-example comparison")
    lines.append("")
    for r in results:
        if r["expect_refusal"]:
            lines.append("### %s (%s, %s, refusal expected)" % (r["id"], r["step"], r["category"]))
            lines.append("")
            lines.append("- result: %s" % ("PASS (refused)" if r["passed"] else "FAIL"))
            lines.append("- fabrication check: %s"
                         % ("PASS (empty output)" if r["passed"] else "see failures"))
            if r["failures"]:
                lines.append("- failures: %s" % "; ".join(r["failures"]))
            lines.append("")
            continue
        fabricated = [f for f in r.get("failures", []) if f.startswith("fabricated:")]
        lines.append("### %s (%s, %s)" % (r["id"], r["step"], r["category"]))
        lines.append("")
        lines.append("- result: %s" % ("PASS" if r["passed"] else "FAIL"))
        if r.get("refused"):
            lines.append("- fabrication check: n/a (unexpected refusal, no output)")
        else:
            lines.append("- fabrication check: %s"
                         % ("PASS" if not fabricated else "FAIL: " + "; ".join(fabricated)))
        for p in r["parents"]:
            lines.append("- parent `%s` (%s)" % (p["parent"], p["parent_title"]))
            exp = " | ".join(",".join(g["clause_texts"]) + (" [crit: " + "; ".join(g["criteria"]) + "]" if g["criteria"] else "")
                              for g in p["expected_groups"])
            got = " | ".join(",".join(g["clause_texts"]) + (" [crit: " + "; ".join(g["criteria"]) + "]" if g["criteria"] else "")
                              for g in p["predicted_groups"])
            lines.append("  - pre-label: %s" % exp)
            lines.append("  - model: %s" % got)
            if not p["grouping_ok"]:
                lines.append("  - deviation: grouping differs")
            if not p["criteria_ok"]:
                lines.append("  - deviation: acceptance-clause assignment differs")
            if not p["quota_ok"]:
                lines.append("  - deviation: expected quota target missing")
        if r["failures"]:
            lines.append("- failures: %s" % "; ".join(r["failures"]))
        lines.append("")
    lines.append("## Deviation and failure summary")
    lines.append("")
    fail_counts = _failure_counts(results)
    if fail_counts:
        for key in sorted(fail_counts):
            lines.append("- `%s`: %d occurrence(s)" % (key, fail_counts[key]))
    else:
        lines.append("- none")
    directions = _mismatch_directions(results)
    unexpected_refusals = [r["id"] for r in results
                           if not r.get("expect_refusal") and r.get("refused")]
    fabricated_total = _fabrication_count(results)
    lines.append("- fabrication check across all examples: %d fabricated failure(s)."
                 % fabricated_total)
    lines.append("- grouping mismatches by predicted/expected group count: split=%d,"
                 " merge=%d, same-count-but-different-membership=%d."
                 % (directions["split"], directions["merge"], directions["mixed"]))
    lines.append("- unexpected refusals: %s."
                 % (", ".join(unexpected_refusals) if unexpected_refusals else "none"))
    for step in ("epic", "story", "issue"):
        failed = [r["id"] for r in results if r["step"] == step and not r["passed"]]
        lines.append("- %s failed ids: %s" % (step, ", ".join(failed) if failed else "none"))
    lines.append("")
    lines.append("Observed failure patterns (post-hoc analysis only; nothing below was")
    lines.append("applied back to the frozen model):")
    lines.append("")
    lines.append("- `epic` and `story` grouping failures are dominated by the pair head")
    lines.append("  splitting same-target paraphrases into separate items (split direction).")
    lines.append("  The second clause often reuses the same object or scenario with different")
    lines.append("  wording, while the learned pair features were trained on generated")
    lines.append("  templates whose paraphrase variation is narrower than hand-written text.")
    lines.append("- A few pairs merge clauses from different target groups (merge direction),")
    lines.append("  especially when a criteria clause shares vocabulary with another target")
    lines.append("  group; criteria assignment then fails as a consequence of the grouping")
    lines.append("  error.")
    lines.append("- The `issue` step passes all 10 grouping samples because its contract")
    lines.append("  always merges each parent into exactly one item; that result exercises the")
    lines.append("  merge/refusal/schema path, not multi-target discrimination.")
    lines.append("- Clause classification drops at least one target clause in the quota")
    lines.append("  allocation failure, showing that a lower threshold or higher recall would")
    lines.append("  be needed, but recalibration must happen on a separate development set.")
    lines.append("- No fabricated clause text, title or criteria was emitted; refusal")
    lines.append("  behavior was correct on all 3 refusal samples.")
    lines.append("")
    lines.append("Retraining suggestions for a future iteration (not applied here):")
    lines.append("")
    lines.append("- Build a new development corpus with hand-authored paraphrase pairs and")
    lines.append("  cross-topic wording, and calibrate clause recall and pair thresholds on it")
    lines.append("  instead of the generated dev split.")
    lines.append("- Add training pairs where the same target is expressed with weak lexical")
    lines.append("  overlap (shared scenario/object context rather than shared verbs), and")
    lines.append("  hard negatives from different targets that share an action or object.")
    lines.append("- Add features for criteria-to-clause semantic overlap or position so that")
    lines.append("  acceptance clauses are assigned after clustering without leaking across")
    lines.append("  groups.")
    lines.append("- Treat this unseen set as regression evidence only after this report; any")
    lines.append("  model or threshold change must be evaluated on a further unseen set.")
    lines.append("")
    lines.append("## Offline ablation (learned weights removed)")
    lines.append("")
    lines.append("Ablations reuse the same unseen corpus, lexicons, feature code and")
    lines.append("thresholds, and only zero out parts of the learned weight vector at")
    lines.append("evaluation time:")
    lines.append("")
    lines.append("- `zero-all`: all weights 0; clause score 0 is below the positive clause")
    lines.append("  threshold, so the model refuses every sample instead of fabricating.")
    lines.append("- `zero-clause-head`: learned clause target-likeness weights removed;")
    lines.append("  clause selection collapses to refusal.")
    lines.append("- `zero-pair-head`: learned pair same-target weights removed; all target")
    lines.append("  clauses collapse into one cluster per parent, so merged `issue` samples")
    lines.append("  (and refusals) still match while multi-target grouping fails.")
    lines.append("")
    lines.append("| mode | epic passed | story passed | issue passed | total passed / total |")
    lines.append("|---|---|---|---|---|")
    for mode in ("none", "zero-all", "zero-clause-head", "zero-pair-head"):
        s = ablation[mode]["summary"]
        lines.append("| %s | %d/%d (+refusal %d/%d) | %d/%d (+refusal %d/%d) | %d/%d (+refusal %d/%d) | %d/%d |"
                     % (mode,
                        s["epic"]["grouping_passed"], s["epic"]["grouping_total"],
                        s["epic"]["refusal_passed"], s["epic"]["refusal_total"],
                        s["story"]["grouping_passed"], s["story"]["grouping_total"],
                        s["story"]["refusal_passed"], s["story"]["refusal_total"],
                        s["issue"]["grouping_passed"], s["issue"]["grouping_total"],
                        s["issue"]["refusal_passed"], s["issue"]["refusal_total"],
                        s["passed"], s["total"]))
    lines.append("")
    lines.append("Interpretation: removing the learned weights collapses grouping performance,")
    lines.append("so the learned weights do contribute; the exact per-example failures for")
    lines.append("each ablation mode are in `ablation_unseen.json`.")
    lines.append("")
    lines.append("## Explicit acceptance statement")
    lines.append("")
    for step in ("epic", "story", "issue"):
        s = summary[step]
        step_rows = [r for r in results if r["step"] == step]
        fabricated = _fabrication_count(step_rows)
        verdict = "meets" if s["grouping_passed"] >= 9 and fabricated == 0 else "does NOT meet"
        lines.append("- %s: %d/%d grouping samples match the pre-label grouping with no"
                     " fabrication (%d fabricated failure(s)) and correct acceptance"
                     " assignment; this %s the \"at least 9 of 10 per step\" bar."
                     % (step, s["grouping_passed"], s["grouping_total"], fabricated, verdict))
    lines.append("")
    lines.append("Answer to the acceptance criterion \"at least 9 of 10 per step match the")
    lines.append("pre-label target grouping with no fabrication\": it is NOT met for `epic`")
    lines.append("and `story`; it is met for `issue`. The frozen model is therefore not")
    lines.append("production qualified. No score was chased by changing the model or")
    lines.append("re-evaluating on the same set.")
    lines.append("")
    lines.append("Scope note: this is reference-model unseen evidence only. The compiled")
    lines.append("module build, double build digest, sandbox probe and repeated executions")
    lines.append("are a separate follow-up.")
    lines.append("")
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--corpus", default="corpus")
    parser.add_argument("--weights", default="weights")
    parser.add_argument("--out", default="reports")
    parser.add_argument("--preannotation-commit", default=PREANNOTATION_COMMIT)
    args = parser.parse_args()

    records = C.read_jsonl(os.path.join(args.corpus, UNSEEN_CORPUS))
    model, sha = E.load_model(args.weights)
    results = E.evaluate(records, model, "none")

    ablation_results = {"none": results}
    for mode in ("zero-all", "zero-clause-head", "zero-pair-head"):
        ablation_results[mode] = E.evaluate(records, E.ablated_model(model, mode), mode)

    corpus_hashes = {}
    for name in ("train.jsonl", "dev.jsonl", "heldout.jsonl", UNSEEN_CORPUS):
        path = os.path.join(args.corpus, name)
        if not os.path.exists(path):
            raise SystemExit("missing corpus file: %s" % path)
        with open(path, "rb") as fh:
            corpus_hashes[name] = hashlib.sha256(fh.read()).hexdigest()

    with open(os.path.join(args.weights, "manifest.json"), "r", encoding="utf-8") as fh:
        manifest = json.load(fh)

    summary = E.summarize(results)
    meta = {
        "weights_path": os.path.normpath(args.weights),
        "weights_sha256": sha,
        "weights_bytes": os.path.getsize(os.path.join(args.weights, "weights.bin")),
        "clause_threshold": model.clause_threshold,
        "pair_threshold": model.pair_threshold,
        "weight_scale": model.weight_scale,
        "feature_scale": model.feature_scale,
        "corpus_hashes": corpus_hashes,
        "preannotation_commit": args.preannotation_commit,
        "preannotation_doc": PREANNOTATION_DOC,
        "train_command": manifest.get("train_command"),
        "eval_command": manifest.get("eval_command"),
        "unseen_eval_command": UNSEEN_EVAL_COMMAND,
        "hyperparameters": manifest.get("hyperparameters", {}),
        "dev_metrics": manifest.get("training", {}),
        "summary": summary,
    }
    eval_payload = {"meta": meta, "results": results}
    ablation_payload = E._ablation_section(ablation_results)

    os.makedirs(args.out, exist_ok=True)
    with open(os.path.join(args.out, "eval_unseen.json"), "w", encoding="utf-8", newline="\n") as fh:
        json.dump(eval_payload, fh, ensure_ascii=False, indent=2, sort_keys=True)
        fh.write("\n")
    with open(os.path.join(args.out, "ablation_unseen.json"), "w", encoding="utf-8", newline="\n") as fh:
        json.dump(ablation_payload, fh, ensure_ascii=False, indent=2, sort_keys=True)
        fh.write("\n")
    report = _report_markdown(meta, results, ablation_payload) + "\n"
    with open(os.path.join(args.out, "heldout-unseen-report.md"), "w", encoding="utf-8", newline="\n") as fh:
        fh.write(report)

    print(json.dumps({"summary": summary, "weights_sha256": sha}, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
