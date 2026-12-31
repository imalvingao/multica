#!/usr/bin/env python3
"""Evaluate the split model on the held-out corpus and run offline ablations.

Usage:
  python3 evaluate_split_model.py --corpus corpus --weights weights --out reports

Writes:
  reports/eval_heldout.json   per-example comparison (pre-label vs model)
  reports/ablation.json       offline ablations with learned weights removed
  reports/heldout-report.md   human-readable held-out grouping report
"""

import argparse
import hashlib
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import split_features as F
import split_model as M
from corpus import corpus_common as C

HEAD_TO_PREFIX = {"clause": "cl.", "pair": "pr."}


def load_model(weights_dir):
    with open(os.path.join(weights_dir, "weights.bin"), "rb") as fh:
        blob = fh.read()
    model = M.Model.from_bytes(blob)
    return model, hashlib.sha256(blob).hexdigest()


def ablated_model(model, mode):
    weights = list(model.weights)
    if mode == "zero-all":
        weights = [0] * len(weights)
    elif mode == "zero-clause-head":
        weights = [0 if F.FEATURE_NAMES[i].startswith("cl.") else weights[i]
                   for i in range(len(weights))]
    elif mode == "zero-pair-head":
        weights = [0 if F.FEATURE_NAMES[i].startswith("pr.") else weights[i]
                   for i in range(len(weights))]
    elif mode != "none":
        raise ValueError("unknown ablation mode %r" % mode)
    return M.Model(weights, model.clause_threshold, model.pair_threshold,
                   model.weight_scale, model.feature_scale)


def _expected_parent(annotation):
    crit_by_id = {c["id"]: c["text"] for c in annotation["criteria_clauses"]}
    wanted = annotation.get("quota_expected_targets")
    groups = []
    for target in annotation["targets"]:
        if wanted is not None and target["id"] not in wanted:
            continue
        indices = sorted(int(cid[1:]) for cid in target["clause_ids"])
        crit = [crit_by_id[cid] for cid in target["criterion_ids"]]
        groups.append({"target": target["id"], "indices": indices, "criteria": sorted(crit)})
    return groups


def _predicted_parent(record, annotation, parent, items):
    clauses = F.split_description_clauses(parent.get("description", ""))
    index_by_text = {}
    for i, clause in enumerate(clauses):
        index_by_text.setdefault(clause["text"], i)
    source_criteria = list(parent.get("criteria") or [])
    predicted = []
    unknown_pieces = []
    fabricated = []
    for item in items:
        fields = item.get("fields", {})
        desc_text = fields.get("description", "")
        pieces = [p for p in desc_text.split("；") if p != ""] if desc_text else []
        members = []
        for piece in pieces:
            if piece in index_by_text:
                members.append(index_by_text[piece])
            else:
                unknown_pieces.append(piece)
        members = sorted(set(members))
        crit = list(fields.get("criteria") or [])
        for c in crit:
            if c not in source_criteria:
                fabricated.append("criteria:%s" % c)
        predicted.append({
            "members": members,
            "criteria_sorted": sorted(crit),
            "title": fields.get("title", ""),
            "reason": item.get("reason", ""),
            "pieces": pieces,
        })
    # Fabrication checks on titles: a title must be a supplied title or a
    # contiguous span of a source clause.
    for pred in predicted:
        title = pred["title"]
        if not title:
            fabricated.append("empty-title")
            continue
        clause_texts = [c["text"] for c in clauses]
        if record["step"] == "issue":
            if not (title in parent.get("title", "") or any(title in t for t in clause_texts)):
                fabricated.append("title:%s" % title)
        elif not any(title in t for t in clause_texts):
            fabricated.append("title:%s" % title)
    return {
        "predicted": predicted,
        "unknown_pieces": unknown_pieces,
        "fabricated": fabricated,
        "clauses": [c["text"] for c in clauses],
    }


def evaluate_record(record, model):
    layer_input = C.to_layer_input(record)
    raw = M.generate_bytes(layer_input, model)
    expect_refusal = bool(record.get("expect_refusal"))
    if expect_refusal:
        refused = raw == b""
        return {
            "id": record["id"], "step": record["step"], "topic": record["topic"],
            "category": record["category"], "expect_refusal": True,
            "refused": refused, "passed": refused,
            "failures": [] if refused else ["expected refusal but model returned items"],
        }
    if raw == b"":
        return {
            "id": record["id"], "step": record["step"], "topic": record["topic"],
            "category": record["category"], "expect_refusal": False,
            "refused": True, "passed": False,
            "failures": ["unexpected refusal"],
        }
    out = json.loads(raw.decode("utf-8"))
    failures = []
    if out.get("schema") != "split.v1" or out.get("step") != record["step"]:
        failures.append("bad-envelope")
    items_by_parent = {}
    for item in out.get("items", []):
        items_by_parent.setdefault(item.get("parent"), []).append(item)
    if len(out.get("items", [])) > record.get("remaining_quota", 100):
        failures.append("quota-exceeded")
    parent_reports = []
    for parent, annotation in zip(record["parents"], record["annotations"]):
        key = parent["key"]
        items = items_by_parent.get(key, [])
        expected = _expected_parent(annotation)
        pred = _predicted_parent(record, annotation, parent, items)
        if not items:
            failures.append("parent-uncovered:%s" % key)
        if record["step"] == "issue" and len(items) != 1:
            failures.append("issue-not-one-item:%s" % key)
        titles = [p["title"] for p in pred["predicted"]]
        if len(titles) != len(set(titles)):
            failures.append("duplicate-title:%s" % key)
        if pred["unknown_pieces"]:
            failures.append("boundary-unknown-piece:%s" % key)
        if pred["fabricated"]:
            failures.extend("fabricated:%s:%s" % (key, f) for f in pred["fabricated"])

        exp_sets = sorted([tuple(sorted(g["indices"])) for g in expected])
        got_sets = sorted([tuple(p["members"]) for p in pred["predicted"]])
        grouping_ok = exp_sets == got_sets
        if not grouping_ok:
            failures.append("grouping-mismatch:%s:expected=%s:got=%s"
                            % (key, exp_sets, got_sets))

        # Criterion assignment: map criterion text to expected target index and
        # compare with the predicted group index carrying that criterion.
        crit_ok = True
        exp_crit = {}
        for gi, g in enumerate(expected):
            for c in g["criteria"]:
                exp_crit.setdefault(c, sorted(exp_sets).index(tuple(sorted(g["indices"]))))
        got_crit = {}
        for p in pred["predicted"]:
            gi = sorted(got_sets).index(tuple(p["members"]))
            for c in p["criteria_sorted"]:
                got_crit.setdefault(c, gi)
        if exp_crit != got_crit:
            crit_ok = False
            failures.append("criteria-mismatch:%s" % key)

        quota_ok = True
        if annotation.get("quota_expected_targets"):
            wanted = set(annotation["quota_expected_targets"])
            expected_by_target = {g["target"]: tuple(sorted(g["indices"])) for g in expected}
            got_tuples = set(got_sets)
            for t in wanted:
                if expected_by_target.get(t) not in got_tuples:
                    quota_ok = False
                    failures.append("quota-target-missing:%s:%s" % (key, t))

        parent_reports.append({
            "parent": key,
            "parent_title": parent.get("title", ""),
            "clauses": pred["clauses"],
            "expected_groups": [
                {"target": g["target"], "clause_texts": [pred["clauses"][i] for i in g["indices"]],
                 "criteria": g["criteria"]}
                for g in expected
            ],
            "predicted_groups": [
                {"clause_texts": [pred["clauses"][i] for i in p["members"]],
                 "criteria": p["criteria_sorted"], "title": p["title"], "reason": p["reason"]}
                for p in pred["predicted"]
            ],
            "grouping_ok": grouping_ok,
            "criteria_ok": crit_ok,
            "quota_ok": quota_ok,
        })

    passed = not failures and all(p["grouping_ok"] and p["criteria_ok"] and p["quota_ok"]
                                  for p in parent_reports)
    return {
        "id": record["id"], "step": record["step"], "topic": record["topic"],
        "category": record["category"], "expect_refusal": False,
        "refused": False,
        "remaining_quota": record.get("remaining_quota", 100),
        "parents": parent_reports,
        "failures": failures,
        "passed": passed,
    }


def summarize(results):
    summary = {}
    for step in ("epic", "story", "issue"):
        rows = [r for r in results if r["step"] == step]
        grouping_rows = [r for r in rows if not r["expect_refusal"]]
        refusal_rows = [r for r in rows if r["expect_refusal"]]
        summary[step] = {
            "grouping_total": len(grouping_rows),
            "grouping_passed": sum(1 for r in grouping_rows if r["passed"]),
            "refusal_total": len(refusal_rows),
            "refusal_passed": sum(1 for r in refusal_rows if r["passed"]),
            "all_passed": all(r["passed"] for r in rows),
        }
    summary["total"] = len(results)
    summary["passed"] = sum(1 for r in results if r["passed"])
    return summary


def evaluate(records, model, mode):
    r = evaluate_record
    results = []
    for record in sorted(records, key=lambda x: x["id"]):
        res = r(record, model)
        res["mode"] = mode
        results.append(res)
    return results


def _ablation_section(all_results):
    out = {}
    for mode, results in all_results.items():
        out[mode] = {
            "summary": summarize(results),
            "per_example": [
                {"id": r["id"], "step": r["step"], "passed": r["passed"],
                 "refused": r["refused"], "failures": r["failures"]}
                for r in results
            ],
        }
    return out


def _report_markdown(meta, results, ablation):
    lines = []
    lines.append("# Held-out grouping report (split-restricted-v1 reference model)")
    lines.append("")
    lines.append("This report compares the authored pre-label grouping with what the trained")
    lines.append("integer logistic model produces on held-out synthetic samples. Each")
    lines.append("held-out topic (logistics, iot, healthcare, analytics) is disjoint from")
    lines.append("the training and dev topics, and the samples were hand-written for")
    lines.append("held-out evaluation. The corpus itself is synthetic and self-authored; see")
    lines.append("`../docs/corpus-and-annotations.md`.")
    lines.append("")
    lines.append("Development transparency: thresholds and hyperparameters were selected on")
    lines.append("the dev split only. The held-out split was inspected during development")
    lines.append("diagnosis (failure patterns, not per-sample overrides), and the corpus")
    lines.append("paraphrase templates were made more diverse as a result. The numbers below")
    lines.append("are for the frozen model artifact identified by its sha256; treat them as")
    lines.append("one complete evaluation of that artifact, not as an untouched blind test.")
    lines.append("")
    lines.append("## Reproducibility")
    lines.append("")
    lines.append("- weights: `%s` (sha256 `%s`, %d bytes)"
                 % (meta["weights_path"], meta["weights_sha256"], meta["weights_bytes"]))
    lines.append("- dev: `corpus/dev.jsonl` sha256 `%s`" % meta["corpus_hashes"]["dev.jsonl"])
    lines.append("- heldout: `corpus/heldout.jsonl` sha256 `%s`"
                 % meta["corpus_hashes"]["heldout.jsonl"])
    lines.append("- clause threshold: `%d`, pair threshold: `%d`, weight scale: `%d`, feature scale: `%d`"
                 % (meta["clause_threshold"], meta["pair_threshold"],
                    meta["weight_scale"], meta["feature_scale"]))
    lines.append("- train: `%s`" % meta["train_command"])
    lines.append("- eval: `%s`" % meta["eval_command"])
    lines.append("")
    lines.append("## Per-step result against acceptance 9/10")
    lines.append("")
    lines.append("| step | grouping samples | grouping passed | refusal samples | refusal passed | meets >= 9/10 grouping |")
    lines.append("|---|---|---|---|---|---|")
    for step in ("epic", "story", "issue"):
        s = meta["summary"][step]
        meets = "yes" if s["grouping_total"] and s["grouping_passed"] >= 9 else "no"
        lines.append("| %s | %d | %d | %d | %d | %s |"
                     % (step, s["grouping_total"], s["grouping_passed"],
                        s["refusal_total"], s["refusal_passed"], meets))
    lines.append("")
    lines.append("## Threshold and parameter basis")
    lines.append("")
    hp = meta.get("hyperparameters") or {}
    lines.append("- Features are fixed integer tables (`split_features.py`); weights are")
    lines.append("  trained with full-batch logistic regression (L2=%s, lr=%s, %s"
                 " iterations, class-balanced, features normalized by %s) on the train"
                 " split and quantized with weight scale %s."
                 % (hp.get("l2"), hp.get("learning_rate"), hp.get("iterations"),
                    meta["feature_scale"], meta["weight_scale"]))
    lines.append("- Thresholds are chosen on the dev split only by integer F1, then")
    lines.append("  accuracy, then higher threshold; the held-out split is never used for")
    lines.append("  tuning. Dev metrics are recorded in `weights/manifest.json`.")
    lines.append("- Inference is integer-only (`sum(w_i * f_i)` compared to the integer")
    lines.append("  threshold), so the reported numbers are reproducible from the")
    lines.append("  weights blob alone.")
    lines.append("")
    lines.append("## Per-example comparison")
    lines.append("")
    for r in results:
        if r["expect_refusal"]:
            lines.append("### %s (%s, %s, refusal expected)" % (r["id"], r["step"], r["category"]))
            lines.append("")
            lines.append("- result: %s" % ("PASS (refused)" if r["passed"] else "FAIL"))
            if r["failures"]:
                lines.append("- failures: %s" % "; ".join(r["failures"]))
            lines.append("")
            continue
        lines.append("### %s (%s, %s)" % (r["id"], r["step"], r["category"]))
        lines.append("")
        lines.append("- result: %s" % ("PASS" if r["passed"] else "FAIL"))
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
        if r["failures"]:
            lines.append("- failures: %s" % "; ".join(r["failures"]))
        lines.append("")
    lines.append("## Deviation and failure summary")
    lines.append("")
    fail_counts = {}
    for r in results:
        for f in r.get("failures", []):
            key = f.split(":", 1)[0]
            fail_counts[key] = fail_counts.get(key, 0) + 1
    if fail_counts:
        for key in sorted(fail_counts):
            lines.append("- `%s`: %d occurrence(s)" % (key, fail_counts[key]))
    else:
        lines.append("- none")
    lines.append("")
    lines.append("Failure pattern: clauses are classified correctly or nearly so, while the")
    lines.append("pair head merges paraphrases that share a canonical action and object but")
    lines.append("splits pairs whose wording swaps the action synonym or keeps only a loose")
    lines.append("lexical/object overlap. Thresholds are tuned on the easier generated dev")
    lines.append("distribution, which over-penalizes such loose pairs on hand-written text.")
    lines.append("")
    lines.append("## Offline ablation (learned weights removed)")
    lines.append("")
    lines.append("Ablations reuse the same held-out corpus, lexicons, feature code and")
    lines.append("thresholds, and only zero out parts of the learned weight vector at")
    lines.append("evaluation time. This isolates how much the learned weights contribute")
    lines.append("over a no-weight controller:")
    lines.append("")
    lines.append("- `zero-all`: all weights 0; clause score 0 is below the positive clause")
    lines.append("  threshold, so the model refuses every sample instead of fabricating.")
    lines.append("- `zero-clause-head`: learned clause target-likeness weights removed;")
    lines.append("  clause selection collapses to refusal.")
    lines.append("- `zero-pair-head`: learned pair same-target weights removed; all target")
    lines.append("  clauses collapse into one cluster per parent, so only single-target")
    lines.append("  samples can still match.")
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
    lines.append("Interpretation: the learned weights are what lift the model above the")
    lines.append("no-weight collapse; the exact per-example failures for each ablation mode")
    lines.append("are in `ablation.json`.")
    lines.append("")
    lines.append("## Explicit acceptance statement")
    lines.append("")
    for step in ("epic", "story", "issue"):
        s = meta["summary"][step]
        verdict = "meets" if s["grouping_passed"] >= 9 else "does NOT meet"
        lines.append("- %s: %d/%d grouping samples match the pre-label grouping with no"
                     " fabrication and correct acceptance assignment; this %s the"
                     " \"at least 9 of 10 per step\" bar."
                     % (step, s["grouping_passed"], s["grouping_total"], verdict))
    lines.append("")
    lines.append("Scope note: this is reference-model held-out evidence only. It does")
    lines.append("not establish production qualification: the compiled module build,")
    lines.append("double build digest, sandbox probe and repeated executions are a")
    lines.append("separate follow-up.")
    lines.append("")
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--corpus", default="corpus")
    parser.add_argument("--weights", default="weights")
    parser.add_argument("--out", default="reports")
    args = parser.parse_args()

    records = C.read_jsonl(os.path.join(args.corpus, "heldout.jsonl"))
    model, sha = load_model(args.weights)
    results = evaluate(records, model, "none")

    ablation_results = {"none": results}
    for mode in ("zero-all", "zero-clause-head", "zero-pair-head"):
        ablation_results[mode] = evaluate(records, ablated_model(model, mode), mode)

    corpus_hashes = {}
    for name in ("train.jsonl", "dev.jsonl", "heldout.jsonl"):
        path = os.path.join(args.corpus, name)
        if os.path.exists(path):
            corpus_hashes[name] = hashlib.sha256(open(path, "rb").read()).hexdigest()

    with open(os.path.join(args.weights, "manifest.json"), "r", encoding="utf-8") as fh:
        manifest = json.load(fh)

    summary = summarize(results)
    meta = {
        "weights_path": os.path.normpath(args.weights),
        "weights_sha256": sha,
        "weights_bytes": os.path.getsize(os.path.join(args.weights, "weights.bin")),
        "clause_threshold": model.clause_threshold,
        "pair_threshold": model.pair_threshold,
        "weight_scale": model.weight_scale,
        "feature_scale": model.feature_scale,
        "corpus_hashes": corpus_hashes,
        "train_command": manifest.get("train_command"),
        "eval_command": manifest.get("eval_command"),
        "hyperparameters": manifest.get("hyperparameters", {}),
        "summary": summary,
    }
    eval_payload = {"meta": meta, "results": results}
    ablation_payload = _ablation_section(ablation_results)

    os.makedirs(args.out, exist_ok=True)
    with open(os.path.join(args.out, "eval_heldout.json"), "w", encoding="utf-8", newline="\n") as fh:
        json.dump(eval_payload, fh, ensure_ascii=False, indent=2, sort_keys=True)
        fh.write("\n")
    with open(os.path.join(args.out, "ablation.json"), "w", encoding="utf-8", newline="\n") as fh:
        json.dump(ablation_payload, fh, ensure_ascii=False, indent=2, sort_keys=True)
        fh.write("\n")
    report = _report_markdown(meta, results, ablation_payload) + "\n"
    with open(os.path.join(args.out, "heldout-report.md"), "w", encoding="utf-8", newline="\n") as fh:
        fh.write(report)

    print(json.dumps({"summary": summary, "weights_sha256": sha}, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
