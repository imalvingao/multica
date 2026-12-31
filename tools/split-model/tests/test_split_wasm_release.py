"""Unit and integration checks for the restricted wasm32 release evidence.

Run from the repository root:
  python3 -m unittest discover -s tools/split-model/tests -p 'test_split_wasm_release.py' -v
"""

import hashlib
import json
import os
import re
import sys
import unittest

TOOLS_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
REPO_ROOT = os.path.dirname(os.path.dirname(TOOLS_DIR))
if TOOLS_DIR not in sys.path:
    sys.path.insert(0, TOOLS_DIR)

import evaluate_wasm as W

WASM_DIR = os.path.join(TOOLS_DIR, "wasm")
RELEASE_DIR = os.path.join(WASM_DIR, "release")
REPORT_JSON = os.path.join(TOOLS_DIR, "reports", "wasm", "wasm-eval.json")
REPORT_MD = os.path.join(TOOLS_DIR, "reports", "wasm", "wasm-eval.md")
RELEASE_MANIFEST = os.path.join(RELEASE_DIR, "release-manifest.json")
SBOM_PATH = os.path.join(RELEASE_DIR, "sbom.cyclonedx.json")
CHECKLIST_PATH = os.path.join(RELEASE_DIR, "review-checklist.md")
LICENSE_REVIEW_PATH = os.path.join(TOOLS_DIR, "docs", "license-redistribution-review.md")


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def read_json(path):
    with open(path, "r", encoding="utf-8") as fh:
        return json.load(fh)


def read_bytes(path):
    with open(path, "rb") as fh:
        return fh.read()


def read_text(path):
    with open(path, "r", encoding="utf-8") as fh:
        return fh.read()


def read_uleb(data, off):
    value = 0
    shift = 0
    while True:
        byte = data[off]
        off += 1
        value |= (byte & 0x7F) << shift
        if not (byte & 0x80):
            return value, off
        shift += 7


def parse_wasm_sections(data):
    assert data[:4] == b"\x00asm"
    assert data[4:8] == b"\x01\x00\x00\x00"
    sections = {}
    off = 8
    while off < len(data):
        section_id = data[off]
        off += 1
        size, off = read_uleb(data, off)
        sections.setdefault(section_id, []).append(data[off:off + size])
        off += size
    return sections


def parse_types(blob):
    off = 0
    count, off = read_uleb(blob, off)
    types = []
    for _ in range(count):
        assert blob[off] == 0x60
        off += 1
        n_params, off = read_uleb(blob, off)
        params = list(blob[off:off + n_params])
        off += n_params
        n_results, off = read_uleb(blob, off)
        results = list(blob[off:off + n_results])
        off += n_results
        types.append((params, results))
    assert off == len(blob)
    return types


def parse_function_types(blob):
    off = 0
    count, off = read_uleb(blob, off)
    indices = []
    for _ in range(count):
        type_index, off = read_uleb(blob, off)
        indices.append(type_index)
    assert off == len(blob)
    return indices


def parse_exports(blob):
    off = 0
    count, off = read_uleb(blob, off)
    exports = {}
    for _ in range(count):
        name_len, off = read_uleb(blob, off)
        name = blob[off:off + name_len].decode("utf-8")
        off += name_len
        kind = blob[off]
        off += 1
        index, off = read_uleb(blob, off)
        exports[name] = (kind, index)
    assert off == len(blob)
    return exports


class WasmArtifactTests(unittest.TestCase):
    def setUp(self):
        self.release = read_json(RELEASE_MANIFEST)
        self.artifact_path = os.path.join(REPO_ROOT, self.release["artifact"]["path"])

    def test_artifact_digest_size_and_content_address(self):
        artifact = self.release["artifact"]
        self.assertTrue(os.path.isfile(self.artifact_path))
        digest = sha256_file(self.artifact_path)
        self.assertEqual(digest, artifact["sha256"])
        self.assertEqual(os.path.getsize(self.artifact_path), artifact["bytes"])
        self.assertIn("wasm/dist/sha256/%s/model.wasm" % digest, artifact["path"])

    def test_freestanding_abi_exports_and_no_imports_or_start(self):
        data = read_bytes(self.artifact_path)
        sections = parse_wasm_sections(data)
        self.assertNotIn(2, sections, "wasm import section must be absent")
        self.assertNotIn(8, sections, "wasm start section must be absent")
        types = parse_types(sections[1][0])
        func_types = parse_function_types(sections[3][0])
        exports = parse_exports(sections[7][0])
        self.assertEqual(set(exports), {"memory", "alloc", "generate"})
        self.assertEqual(exports["memory"][0], 2)
        alloc_type = types[func_types[exports["alloc"][1]]]
        generate_type = types[func_types[exports["generate"][1]]]
        self.assertEqual(alloc_type, ([0x7F], [0x7F]))
        self.assertEqual(generate_type, ([0x7F, 0x7F], [0x7E]))


class ReleaseManifestTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.release = read_json(RELEASE_MANIFEST)
        cls.build1 = read_json(os.path.join(RELEASE_DIR, "build-1.json"))
        cls.build2 = read_json(os.path.join(RELEASE_DIR, "build-2.json"))

    def test_dual_build_receipts_are_identical_and_pinned(self):
        self.assertEqual(self.build1, self.build2)
        rel = self.release
        self.assertEqual(self.build1["schema"], "split-wasm-build.v1")
        self.assertEqual(self.build1["source_commit"], rel["source"]["source_commit"])
        self.assertRegex(self.build1["source_commit"], r"^[0-9a-f]{40}$")
        self.assertEqual(self.build1["build_image"]["digest"], rel["build"]["image_digest"])
        self.assertEqual(self.build1["compile"]["command"], rel["build"]["compile_command"])
        self.assertEqual(self.build1["output"]["wasm_sha256"], rel["artifact"]["sha256"])
        self.assertEqual(self.build1["output"]["wasm_bytes"], rel["artifact"]["bytes"])
        self.assertEqual(self.build1["build_image"]["clang_version"], "Debian clang version 14.0.6")
        self.assertEqual(self.build1["build_image"]["lld_version"],
                         "Debian LLD 14.0.6 (compatible with GNU linkers)")
        self.assertEqual(self.build1["build_image"]["python_version"], "3.11.2")
        self.assertEqual(self.build1["build_image"]["unicode_version"], "14.0.0")
        self.assertTrue(self.build1["inputs"]["regenerated_matches_committed"])
        self.assertTrue(self.build1["inputs"]["generated_data_header_matches_committed"])
        packages = set(self.build1["build_image"]["packages"])
        for expected in ("clang=1:14.0-55.7~deb12u1", "clang-14=1:14.0.6-12",
                         "lld=1:14.0-55.7~deb12u1", "lld-14=1:14.0.6-12",
                         "python3=3.11.2-1+b1", "libc6-dev=2.36-9+deb12u14"):
            self.assertIn(expected, packages)
        dual = rel["build"]["dual_build"]
        self.assertTrue(dual["identical_wasm"])
        self.assertTrue(dual["identical_manifest"])
        self.assertEqual(len(dual["runs"]), 2)
        for run in dual["runs"]:
            self.assertEqual(run["wasm_sha256"], rel["artifact"]["sha256"])
            self.assertEqual(run["manifest_sha256"],
                             sha256_file(os.path.join(REPO_ROOT, run["manifest"])))

    def test_release_input_hashes_match_repository_files(self):
        inputs = self.build1["inputs"]
        for name, digest in inputs["corpus_sha256"].items():
            path = os.path.join(TOOLS_DIR, "corpus", name)
            self.assertEqual(sha256_file(path), digest, name)
        for name, digest in inputs["weights_sha256"].items():
            path = os.path.join(TOOLS_DIR, "weights", name)
            self.assertEqual(sha256_file(path), digest, name)
        self.assertEqual(
            sha256_file(os.path.join(TOOLS_DIR, "spec", "lexicons.json")),
            inputs["lexicons_sha256"])
        self.assertEqual(
            sha256_file(os.path.join(WASM_DIR, "generated_data.h")),
            inputs["generated_data_header_sha256"])
        for relpath, digest in inputs["source_files_sha256"].items():
            self.assertEqual(sha256_file(os.path.join(REPO_ROOT, relpath)), digest, relpath)

    def test_abi_assertions_match_build_manifest_and_probe(self):
        report = read_json(REPORT_JSON)
        self.assertEqual(self.release["artifact"]["imports"], 0)
        self.assertFalse(self.release["artifact"]["has_start"])
        self.assertEqual(self.release["artifact"]["exports"], ["memory", "alloc", "generate"])
        probe = report["production"]["probe"]
        self.assertTrue(probe["probe_ok"])
        self.assertEqual(probe["imports"], 0)
        self.assertFalse(probe["has_start"])
        self.assertEqual(probe["module_digest"], self.release["artifact"]["sha256"])
        self.assertEqual(probe["module_bytes"], self.release["artifact"]["bytes"])
        self.assertEqual(probe["module_path"], self.release["artifact"]["path"])
        self.assertEqual(probe["timeout_ms"], 2000)
        self.assertEqual(probe["memory_limit_bytes"], 16 << 20)

    def test_ablations_are_pinned_and_match_evaluation(self):
        report = read_json(REPORT_JSON)
        for mode in ("zero-all", "zero-clause-head", "zero-pair-head"):
            entry = self.release["ablations"][mode]
            manifest_path = os.path.join(REPO_ROOT, entry["build_manifest"])
            manifest = read_json(manifest_path)
            self.assertEqual(manifest["ablation_zero_mode"], mode)
            self.assertEqual(manifest["output"]["wasm_sha256"], entry["wasm_sha256"])
            self.assertEqual(manifest["source_commit"], self.release["source"]["source_commit"])
            self.assertEqual(sha256_file(manifest_path), entry["build_manifest_sha256"])
            evaluation = report["ablations"][mode]
            self.assertEqual(evaluation["wasm"]["sha256"], entry["wasm_sha256"])
            self.assertEqual(evaluation["grouping_passed"], entry["grouping_passed"])
            self.assertEqual(evaluation["grouping_only_passed"], entry["grouping_only_passed"])
            self.assertEqual(evaluation["refusal_passed"], entry["refusal_passed"])
            self.assertEqual(evaluation["fabricated_failures_total"], 0)

    def test_sbom_license_checklist_and_pinning_metadata(self):
        rel = self.release
        self.assertEqual(sha256_file(SBOM_PATH), rel["sbom_sha256"])
        sbom = read_json(SBOM_PATH)
        self.assertEqual(sbom["bomFormat"], "CycloneDX")
        self.assertEqual(sbom["specVersion"], "1.5")
        artifact_sha = rel["artifact"]["sha256"]
        component = sbom["metadata"]["component"]
        self.assertEqual(component["hashes"][0]["content"], artifact_sha)
        props = {p["name"]: p["value"] for p in component["properties"]}
        self.assertEqual(props["third-party-runtime-libraries"], "none")
        self.assertEqual(props["artifact-path"], rel["artifact"]["path"])
        self.assertIn("not production qualified", props["acceptance"].lower())
        names = {c["name"] for c in sbom["components"]}
        self.assertIn(rel["artifact"]["path"], names)
        self.assertIn("tools/split-model/wasm/model.c", names)
        self.assertIn("clang", names)
        self.assertIn("Unicode Character Database (NFKC/ccc/composition tables)", names)
        self.assertIn("read-only", rel["artifact"]["distribution"].lower())
        self.assertIn("sha256", rel["artifact"]["pinning"].lower())
        checklist = read_text(CHECKLIST_PATH)
        self.assertIn("C1 per-step >=9/10 grouping: **FAIL**", checklist)
        self.assertIn("not an approval",
                      re.sub(r"\s+", " ", checklist))
        license_review = read_text(LICENSE_REVIEW_PATH)
        self.assertIn("wasm/dist/sha256/%s/model.wasm" % artifact_sha, license_review)
        self.assertIn("zero wasm imports", license_review)
        self.assertIn("Multica License", rel["license"]["artifact_license"])

    def test_release_manifest_has_no_absolute_host_paths(self):
        for path in (RELEASE_MANIFEST, SBOM_PATH, REPORT_JSON, REPORT_MD,
                     os.path.join(RELEASE_DIR, "build-1.json")):
            text = read_text(path)
            self.assertNotIn("/Users/", text, path)
            self.assertNotIn("/private/", text, path)
            self.assertNotIn("file://", text, path)


class EvaluationReportTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.report = read_json(REPORT_JSON)
        cls.release = read_json(RELEASE_MANIFEST)
        cls.prod = cls.report["production"]

    def test_report_digest_is_pinned(self):
        self.assertEqual(sha256_file(REPORT_JSON),
                         self.release["evaluation"]["report_json_sha256"])
        self.assertTrue(os.path.isfile(REPORT_MD))

    def test_measured_cases_structure_and_no_fabrication(self):
        prod = self.prod
        self.assertEqual(prod["execution"]["case_count"], 33)
        self.assertEqual(prod["execution"]["grouping_case_count"], 30)
        self.assertEqual(prod["execution"]["refusal_case_count"], 3)
        self.assertTrue(prod["execution"]["all_ok"])
        self.assertTrue(prod["execution"]["all_input_unchanged"])
        self.assertLess(prod["execution"]["max_elapsed_ns"], 2000 * 1000 * 1000)
        self.assertLess(prod["execution"]["max_peak_memory_bytes"], 16 << 20)
        self.assertTrue(prod["structure"]["structure_ok_all_nonempty"])
        self.assertTrue(prod["structure"]["all_nonempty_outputs_production_match"])
        self.assertTrue(prod["structure"]["all_nonempty_outputs_validate"])
        self.assertTrue(prod["structure"]["parent_coverage_all"])
        self.assertTrue(prod["structure"]["all_inputs_unchanged"])
        self.assertEqual(prod["fabricated_failures_total"], 0)
        self.assertEqual(len(prod["per_example"]), 33)
        for row in prod["per_example"]:
            self.assertTrue(row["wasm"]["ok"], row["id"])
            self.assertTrue(row["wasm"]["input_unchanged"], row["id"])
            self.assertNotIn("fabricated:", ";".join(row.get("failures", [])))

    def test_c1_failure_is_reported_honestly(self):
        self.assertFalse(self.release["acceptance"]["met"])
        self.assertIn("C1", self.release["acceptance"]["criterion"])
        summary = self.prod["summary"]
        self.assertFalse(summary["epic"]["meets_9_of_10_grouping"])
        self.assertFalse(summary["story"]["meets_9_of_10_grouping"])
        self.assertTrue(summary["issue"]["meets_9_of_10_grouping"])
        self.assertEqual(self.prod["grouping_total"], 30)
        self.assertEqual(self.prod["refusal_total"], 3)
        self.assertEqual(self.prod["refusal_passed"], 3)
        self.assertEqual(self.release["evaluation"]["grouping_passed"],
                         self.prod["grouping_passed"])
        self.assertEqual(self.release["evaluation"]["grouping_only_passed"],
                         self.prod["grouping_only_passed"])
        for step in ("epic", "story", "issue"):
            self.assertEqual(self.release["evaluation"]["per_step"][step],
                             summary[step])
        md = read_text(REPORT_MD)
        self.assertIn("C1 quality acceptance is", md)
        self.assertIn("NOT met", md)
        self.assertIn("not an accuracy guarantee", md)
        self.assertIn("synthetic", md)

    def test_refusal_contract_mismatch_is_recorded(self):
        behavior = self.prod["structure"]["refusal_production_behavior"]
        self.assertEqual(len(behavior), 3)
        for row in behavior:
            self.assertEqual(row["output_bytes"], 0)
            self.assertTrue(row["refused"])
            self.assertTrue(row["production_rejected"])
            self.assertIn("violates split.v1", row["validate_error"])
        md = read_text(REPORT_MD)
        self.assertIn("validateRestrictedOutput", md)
        self.assertIn("restricted_exec.go", md)

    def test_target_change_and_ablation_contribution(self):
        target = self.report["target_change"]
        self.assertEqual([t["step"] for t in target], ["epic", "story", "issue"])
        for row in target:
            self.assertTrue(row["output_changed"], row["step"])
            self.assertEqual(row["validate_error"], "")
        analysis = self.report["ablation_analysis"]
        self.assertTrue(analysis["model_contributes_to_grouping"])
        self.assertEqual(set(analysis["modes_below_production"]),
                         {"zero-all", "zero-clause-head", "zero-pair-head"})
        self.assertLess(self.report["ablations"]["zero-all"]["grouping_passed"],
                        self.prod["grouping_passed"])
        self.assertLess(self.report["ablations"]["zero-clause-head"]["grouping_passed"],
                        self.prod["grouping_passed"])
        self.assertLess(self.report["ablations"]["zero-pair-head"]["grouping_passed"],
                        self.prod["grouping_passed"])


class EvaluateScriptHelperTests(unittest.TestCase):
    def test_unexpected_refusal_is_not_grouping_ok(self):
        structural, ok = W.classify_failures({
            "refused": True, "expect_refusal": False, "failures": [], "parents": []})
        self.assertFalse(ok)
        self.assertEqual(structural, [])

    def test_expected_refusal_is_ok_without_structural_failures(self):
        structural, ok = W.classify_failures({
            "refused": True, "expect_refusal": True, "failures": [],
            "parents": [], "passed": True})
        self.assertTrue(ok)
        self.assertEqual(structural, [])

    def test_structural_failure_and_grouping_mismatch(self):
        structural, ok = W.classify_failures({
            "refused": False, "expect_refusal": False,
            "failures": ["fabricated:title", "grouping-mismatch:ep1:expected=[]:got=[]"],
            "parents": [{"grouping_ok": True}]})
        self.assertFalse(ok)
        self.assertEqual(structural, ["fabricated:title"])

    def test_target_change_cases_do_not_mutate_base_input(self):
        records = W.load_unseen(os.path.join(TOOLS_DIR, "corpus"))
        base_cases = W.prepare_base_cases(records)
        snapshot = json.dumps(base_cases, sort_keys=True)
        variants, meta = W.prepare_target_change_cases(records, base_cases)
        self.assertEqual(json.dumps(base_cases, sort_keys=True), snapshot)
        self.assertEqual([m["step"] for m in meta], ["epic", "story", "issue"])
        self.assertEqual(len(variants), 3)
        for variant, info in zip(variants, meta):
            self.assertNotEqual(info["base_title"], info["alt_title"])
            self.assertEqual(variant["input"]["parents"][0]["title"],
                             info["alt_title"])
            self.assertTrue(variant["input"]["batch_id"].endswith("-target-change"))


if __name__ == "__main__":
    unittest.main()
