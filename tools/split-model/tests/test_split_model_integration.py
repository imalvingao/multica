"""Integration tests for the split-model training, evaluation and corpus pipeline.

These tests execute the real command-line entry points and the real frozen
weights/corpus files, and verify cross-module contracts (corpus -> training ->
binary artifact -> evaluation -> report, plus generator output rules).

Run from the repository root:
  python3 -m unittest discover -s tools/split-model/tests -p 'test_split_model_integration.py' -v
"""

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import unittest

TOOLS_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
REPO_ROOT = os.path.dirname(os.path.dirname(TOOLS_DIR))
if TOOLS_DIR not in sys.path:
    sys.path.insert(0, TOOLS_DIR)

import split_features as F
import split_model as M
from corpus import corpus_common as C

TRAIN_CMD = ["tools/split-model/train_split_model.py",
             "--corpus", "tools/split-model/corpus",
             "--out", "{out}"]
EVAL_CMD = ["tools/split-model/evaluate_split_model.py",
            "--corpus", "tools/split-model/corpus",
            "--weights", "tools/split-model/weights",
            "--out", "{out}"]
UNSEEN_EVAL_CMD = ["tools/split-model/evaluate_unseen.py",
                   "--corpus", "tools/split-model/corpus",
                   "--weights", "tools/split-model/weights",
                   "--out", "{out}"]
STEPS = ("epic", "story", "issue")
PREANNOTATION_COMMIT = "33eade74c973f60f89c4e682460ad3f5b1e9d413"
UNSEEN_CORPUS_SHA256 = "750f1b0b9aa646bcbe46646272195cfa964968ec04747336cc99f5c02dfaf74b"
ORIGINAL_REPORT_HASHES = {
    "heldout-report.md": "dd41476e74565ae73d1be0be8081a9d2daf8fc33749490c2aa58d443a10cdd9a",
    "eval_heldout.json": "48a3ea8d6df42fbd4176faeb7533ef2212e6d496e7b90be66ac578b5d9f385f6",
    "ablation.json": "c64d3cb443c725baecf23462fa0cd79d4b0a925852b707386cb30b8c059cd886",
}


def run(cmd):
    proc = subprocess.run(
        [sys.executable] + cmd,
        cwd=REPO_ROOT,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    return proc.returncode, proc.stdout.decode("utf-8"), proc.stderr.decode("utf-8")


def sha256_file(path):
    with open(path, "rb") as fh:
        return hashlib.sha256(fh.read()).hexdigest()


def read_json(path):
    with open(path, "r", encoding="utf-8") as fh:
        return json.load(fh)


def read_text(path):
    with open(path, "r", encoding="utf-8") as fh:
        return fh.read()


def load_jsonl(path):
    records = []
    with open(path, "r", encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if line:
                records.append(json.loads(line))
    return records


class CorpusContractTests(unittest.TestCase):
    def test_corpus_records_validate_and_are_unique(self):
        seen_ids = set()
        for name, expected in (("train.jsonl", 72), ("dev.jsonl", 24), ("heldout.jsonl", 33)):
            records = load_jsonl(os.path.join(TOOLS_DIR, "corpus", name))
            self.assertEqual(len(records), expected)
            for record in records:
                C.validate_record(record)
                self.assertNotIn(record["id"], seen_ids)
                seen_ids.add(record["id"])
                self.assertIn(record["step"], STEPS)
                self.assertEqual(len(record["parents"]), len(record["annotations"]))
                for parent, annotation in zip(record["parents"], record["annotations"]):
                    self.assertEqual(
                        [c["text"] for c in F.split_description_clauses(parent["description"])],
                        [c["text"] for c in annotation["description_clauses"]],
                    )

    def test_topics_are_disjoint_between_splits(self):
        def topics(name):
            return {r["topic"] for r in load_jsonl(os.path.join(TOOLS_DIR, "corpus", name))}
        train_topics = topics("train.jsonl")
        dev_topics = topics("dev.jsonl")
        heldout_topics = topics("heldout.jsonl")
        self.assertTrue(train_topics)
        self.assertTrue(dev_topics)
        self.assertTrue(heldout_topics)
        self.assertFalse(train_topics & dev_topics)
        self.assertFalse(train_topics & heldout_topics)
        self.assertFalse(dev_topics & heldout_topics)

    def test_heldout_has_ten_grouping_examples_and_one_refusal_per_step(self):
        records = load_jsonl(os.path.join(TOOLS_DIR, "corpus", "heldout.jsonl"))
        for step in STEPS:
            rows = [r for r in records if r["step"] == step]
            grouping = [r for r in rows if not r.get("expect_refusal")]
            refusal = [r for r in rows if r.get("expect_refusal")]
            self.assertEqual(len(grouping), 10, step)
            self.assertEqual(len(refusal), 1, step)
            categories = {r["category"] for r in grouping}
            self.assertTrue(any("paraphrase" in c for c in categories), step)
            self.assertTrue(any("multi" in c for c in categories), step)
            self.assertTrue(any("distractor" in c for c in categories), step)

    def test_corpus_hash_matches_manifest(self):
        manifest = read_json(os.path.join(TOOLS_DIR, "weights", "manifest.json"))
        for name, digest in manifest["corpus_files"].items():
            self.assertEqual(
                sha256_file(os.path.join(TOOLS_DIR, "corpus", name)), digest, name)

    def test_unseen_corpus_contracts_and_topic_disjointness(self):
        unseen = load_jsonl(os.path.join(TOOLS_DIR, "corpus", "heldout_unseen.jsonl"))
        self.assertEqual(len(unseen), 33)
        self.assertEqual(
            sha256_file(os.path.join(TOOLS_DIR, "corpus", "heldout_unseen.jsonl")),
            UNSEEN_CORPUS_SHA256)
        for record in unseen:
            C.validate_record(record)
            self.assertEqual(len(record["parents"]), len(record["annotations"]))
            for parent, annotation in zip(record["parents"], record["annotations"]):
                self.assertEqual(
                    [c["text"] for c in F.split_description_clauses(parent["description"])],
                    [c["text"] for c in annotation["description_clauses"]],
                )
        for step in STEPS:
            rows = [r for r in unseen if r["step"] == step]
            grouping = [r for r in rows if not r.get("expect_refusal")]
            refusal = [r for r in rows if r.get("expect_refusal")]
            self.assertEqual(len(grouping), 10, step)
            self.assertEqual(len(refusal), 1, step)
            categories = {r["category"] for r in grouping}
            self.assertTrue(any("paraphrase" in c for c in categories), step)
            self.assertTrue(any("multi" in c for c in categories), step)
            self.assertTrue(any("distractor" in c for c in categories), step)
        older = []
        older_topics = set()
        for name in ("train.jsonl", "dev.jsonl", "heldout.jsonl"):
            old = load_jsonl(os.path.join(TOOLS_DIR, "corpus", name))
            older_topics |= {r["topic"] for r in old}
            older.extend(old)
        self.assertFalse({r["topic"] for r in unseen} & older_topics)
        unseen_texts = set()
        older_texts = set()
        for record in unseen:
            for a in record["annotations"]:
                unseen_texts |= {c["text"] for c in a["description_clauses"]}
        for record in older:
            for a in record["annotations"]:
                older_texts |= {c["text"] for c in a["description_clauses"]}
        self.assertFalse(unseen_texts & older_texts)
        ids = [r["id"] for r in unseen]
        self.assertEqual(len(ids), len(set(ids)))

    def test_unseen_preannotation_summary_matches_frozen_artifact(self):
        summary = read_text(os.path.join(TOOLS_DIR, "docs", "unseen-heldout-preannotation.md"))
        self.assertIn(UNSEEN_CORPUS_SHA256, summary)
        self.assertIn("2d53e5e25bfe2ad8b404964af0ae03107dff5c5134ca23be8bf0244eefe31b6f", summary)
        self.assertIn("education", summary)
        self.assertIn("agriculture", summary)
        self.assertIn("energy", summary)
        self.assertIn("public_services", summary)
        self.assertIn("before", summary)
        self.assertIn("not been run", summary)

    def test_original_reports_remain_frozen_history(self):
        for name, expected in ORIGINAL_REPORT_HASHES.items():
            self.assertEqual(
                sha256_file(os.path.join(TOOLS_DIR, "reports", name)), expected, name)


class TrainEvalCliTests(unittest.TestCase):
    def test_training_is_deterministic_and_matches_committed_weights(self):
        outputs = []
        with tempfile.TemporaryDirectory() as tmp:
            for run_index in range(2):
                out_dir = os.path.join(tmp, "run%d" % run_index)
                code, stdout, stderr = run([c.format(out=out_dir) for c in TRAIN_CMD])
                self.assertEqual(code, 0, stderr)
                summary = json.loads(stdout)
                self.assertEqual(summary["weights_bin_sha256"],
                                 sha256_file(os.path.join(out_dir, "weights.bin")))
                outputs.append((out_dir, summary))
            first, second = outputs[0][0], outputs[1][0]
            for name in ("weights.bin", "weights.inc", "weights.json"):
                with open(os.path.join(first, name), "rb") as a, \
                        open(os.path.join(second, name), "rb") as b:
                    self.assertEqual(a.read(), b.read(), name)
            manifest_a = read_json(os.path.join(first, "manifest.json"))
            manifest_b = read_json(os.path.join(second, "manifest.json"))
            self.assertEqual(manifest_a, manifest_b)
            self.assertEqual(manifest_a["seed"], 20261231)
            self.assertEqual(manifest_a["deterministic_order"],
                             "corpus sorted by id; clauses in document order; full-batch gradient descent; no shuffle")
            self.assertTrue(manifest_a["train_command"].startswith("python3 tools/split-model/"))
            self.assertTrue(manifest_a["eval_command"].startswith("python3 tools/split-model/"))
            committed_manifest = read_json(os.path.join(TOOLS_DIR, "weights", "manifest.json"))
            self.assertEqual(manifest_a, committed_manifest)
            self.assertEqual(sha256_file(os.path.join(first, "weights.bin")),
                             sha256_file(os.path.join(TOOLS_DIR, "weights", "weights.bin")))

    def test_evaluation_is_reproducible_and_matches_committed_reports(self):
        with tempfile.TemporaryDirectory() as tmp:
            run_dirs = []
            for run_index in range(2):
                out_dir = os.path.join(tmp, "eval%d" % run_index)
                code, stdout, stderr = run([c.format(out=out_dir) for c in EVAL_CMD])
                self.assertEqual(code, 0, stderr)
                run_dirs.append(out_dir)

            for name in ("eval_heldout.json", "ablation.json", "heldout-report.md"):
                committed = os.path.join(TOOLS_DIR, "reports", name)
                self.assertEqual(
                    sha256_file(os.path.join(run_dirs[0], name)), sha256_file(committed), name)
                self.assertEqual(
                    sha256_file(os.path.join(run_dirs[1], name)), sha256_file(committed), name)

            with open(os.path.join(run_dirs[0], "eval_heldout.json"), encoding="utf-8") as fh:
                data = json.load(fh)
            self.assertEqual(data["meta"]["weights_sha256"],
                             sha256_file(os.path.join(TOOLS_DIR, "weights", "weights.bin")))
            self.assertEqual(len(data["results"]), 33)
            summary = data["meta"]["summary"]
            self.assertEqual(summary["total"], 33)
            self.assertEqual(summary["passed"], 22)
            for step in STEPS:
                self.assertEqual(summary[step]["grouping_total"], 10)
                self.assertEqual(summary[step]["refusal_total"], 1)
            self.assertEqual(summary["issue"]["grouping_passed"], 10)
            self.assertLess(summary["epic"]["grouping_passed"], 10)
            self.assertLess(summary["story"]["grouping_passed"], 10)

            with open(os.path.join(run_dirs[0], "ablation.json"), encoding="utf-8") as fh:
                ablation = json.load(fh)
            self.assertEqual(set(ablation.keys()),
                             {"none", "zero-all", "zero-clause-head", "zero-pair-head"})
            passed = {mode: ablation[mode]["summary"]["passed"] for mode in ablation}
            self.assertEqual(passed["none"], 22)
            self.assertEqual(passed["zero-all"], 3)
            self.assertLess(passed["zero-all"], passed["none"])
            self.assertLess(passed["zero-clause-head"], passed["none"])
            self.assertLess(passed["zero-pair-head"], passed["none"])

            report = read_text(os.path.join(run_dirs[0], "heldout-report.md"))
            self.assertIn("epic", report)
            self.assertIn("story", report)
            self.assertIn("issue", report)
            self.assertIn("9/10", report)
            self.assertIn("Ablation", report)

    def test_unseen_evaluation_is_reproducible_and_matches_committed_reports(self):
        with tempfile.TemporaryDirectory() as tmp:
            run_dirs = []
            for run_index in range(2):
                out_dir = os.path.join(tmp, "unseen%d" % run_index)
                code, stdout, stderr = run([c.format(out=out_dir) for c in UNSEEN_EVAL_CMD])
                self.assertEqual(code, 0, stderr)
                run_dirs.append(out_dir)

            for name in ("eval_unseen.json", "ablation_unseen.json", "heldout-unseen-report.md"):
                committed = os.path.join(TOOLS_DIR, "reports", name)
                self.assertEqual(
                    sha256_file(os.path.join(run_dirs[0], name)), sha256_file(committed), name)
                self.assertEqual(
                    sha256_file(os.path.join(run_dirs[1], name)), sha256_file(committed), name)

            with open(os.path.join(run_dirs[0], "eval_unseen.json"), encoding="utf-8") as fh:
                data = json.load(fh)
            self.assertEqual(data["meta"]["weights_sha256"],
                             sha256_file(os.path.join(TOOLS_DIR, "weights", "weights.bin")))
            self.assertEqual(data["meta"]["corpus_hashes"]["heldout_unseen.jsonl"],
                             UNSEEN_CORPUS_SHA256)
            self.assertEqual(data["meta"]["preannotation_commit"], PREANNOTATION_COMMIT)
            self.assertEqual(len(data["results"]), 33)
            summary = data["meta"]["summary"]
            self.assertEqual(summary["total"], 33)
            self.assertEqual(summary["passed"], 17)
            self.assertEqual(summary["epic"]["grouping_passed"], 3)
            self.assertEqual(summary["story"]["grouping_passed"], 1)
            self.assertEqual(summary["issue"]["grouping_passed"], 10)
            for step in STEPS:
                self.assertEqual(summary[step]["grouping_total"], 10)
                self.assertEqual(summary[step]["refusal_total"], 1)
                self.assertEqual(summary[step]["refusal_passed"], 1)
            fabricated = [f for r in data["results"] for f in r.get("failures", [])
                          if f.startswith("fabricated:")]
            self.assertEqual(fabricated, [])

            with open(os.path.join(run_dirs[0], "ablation_unseen.json"), encoding="utf-8") as fh:
                ablation = json.load(fh)
            self.assertEqual(set(ablation.keys()),
                             {"none", "zero-all", "zero-clause-head", "zero-pair-head"})
            passed = {mode: ablation[mode]["summary"]["passed"] for mode in ablation}
            self.assertEqual(passed["none"], 17)
            self.assertEqual(passed["zero-all"], 3)
            self.assertEqual(passed["zero-clause-head"], 3)
            self.assertEqual(passed["zero-pair-head"], 13)

            report = read_text(os.path.join(run_dirs[0], "heldout-unseen-report.md"))
            for needle in ("epic", "story", "issue", "9/10", "Ablation",
                           "fabrication", PREANNOTATION_COMMIT,
                           "does NOT meet", "never used for tuning"):
                self.assertIn(needle, report)

    def test_generator_contract_holds_on_unseen_inputs(self):
        with open(os.path.join(TOOLS_DIR, "weights", "weights.bin"), "rb") as fh:
            model = M.Model.from_bytes(fh.read())
        records = load_jsonl(os.path.join(TOOLS_DIR, "corpus", "heldout_unseen.jsonl"))
        refused = 0
        for record in records:
            layer_input = C.to_layer_input(record)
            raw = M.generate_bytes(layer_input, model)
            if raw == b"":
                refused += 1
                self.assertTrue(record.get("expect_refusal"), record["id"])
                continue
            self.assertFalse(record.get("expect_refusal"), record["id"])
            self.assertLessEqual(len(raw), 1024 * 1024)
            out = json.loads(raw.decode("utf-8"))
            self.assertEqual(out["schema"], "split.v1")
            self.assertEqual(out["step"], record["step"])
            self.assertLessEqual(len(out["items"]), record["remaining_quota"])
            parent_keys = [p["key"] for p in record["parents"]]
            seen = {}
            for item in out["items"]:
                self.assertIn(item["parent"], parent_keys)
                fields = item["fields"]
                self.assertTrue(fields.get("title"))
                self.assertTrue(item["reason"])
                seen.setdefault(item["parent"], []).append(fields)
            for key in parent_keys:
                self.assertIn(key, seen, "%s missing parent %s" % (record["id"], key))
                if record["step"] == "issue":
                    self.assertEqual(len(seen[key]), 1)
        self.assertEqual(refused, 3)

    def test_generator_contract_holds_on_all_heldout_inputs(self):
        with open(os.path.join(TOOLS_DIR, "weights", "weights.bin"), "rb") as fh:
            model = M.Model.from_bytes(fh.read())
        records = load_jsonl(os.path.join(TOOLS_DIR, "corpus", "heldout.jsonl"))
        refused = 0
        for record in records:
            layer_input = C.to_layer_input(record)
            raw = M.generate_bytes(layer_input, model)
            if raw == b"":
                refused += 1
                self.assertTrue(record.get("expect_refusal"), record["id"])
                continue
            self.assertFalse(record.get("expect_refusal"), record["id"])
            self.assertLessEqual(len(raw), 1024 * 1024)
            out = json.loads(raw.decode("utf-8"))
            self.assertEqual(out["schema"], "split.v1")
            self.assertEqual(out["step"], record["step"])
            self.assertLessEqual(len(out["items"]), record["remaining_quota"])
            parent_keys = [p["key"] for p in record["parents"]]
            seen = {}
            for item in out["items"]:
                self.assertEqual(set(item.keys()), {"parent", "fields", "reason"})
                self.assertIn(item["parent"], parent_keys)
                fields = item["fields"]
                self.assertLessEqual(set(fields.keys()), {"title", "description", "criteria"})
                self.assertTrue(fields.get("title"))
                self.assertTrue(item["reason"])
                seen.setdefault(item["parent"], []).append(fields)
                if "description" in fields:
                    self.assertLessEqual(len(fields["description"].encode("utf-8")), 20000)
                self.assertLessEqual(len(item["reason"].encode("utf-8")), 4000)
                if "criteria" in fields:
                    self.assertTrue(all(c.strip() for c in fields["criteria"]))
            for key in parent_keys:
                self.assertIn(key, seen, "%s missing parent %s" % (record["id"], key))
                titles = [F.normalize_title(f["title"]) for f in seen[key]]
                self.assertEqual(len(titles), len(set(titles)))
                if record["step"] == "issue":
                    self.assertEqual(len(seen[key]), 1)
        self.assertEqual(refused, 3)

    def test_ablated_evaluator_models_differ(self):
        import evaluate_split_model as E
        base, _ = E.load_model(os.path.join(TOOLS_DIR, "weights"))
        self.assertNotEqual(E.ablated_model(base, "zero-all").weights, base.weights)
        self.assertEqual(E.ablated_model(base, "zero-all").weights, [0] * len(base.weights))
        zc = E.ablated_model(base, "zero-clause-head").weights
        self.assertTrue(all(w == 0 for i, w in enumerate(zc) if F.FEATURE_NAMES[i].startswith("cl.")))
        self.assertTrue(any(w != 0 for i, w in enumerate(zc) if F.FEATURE_NAMES[i].startswith("pr.")))
        zp = E.ablated_model(base, "zero-pair-head").weights
        self.assertTrue(all(w == 0 for i, w in enumerate(zp) if F.FEATURE_NAMES[i].startswith("pr.")))


if __name__ == "__main__":
    unittest.main()
