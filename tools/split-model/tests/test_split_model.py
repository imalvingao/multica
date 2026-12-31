"""Unit tests for split_features and split_model.

Run from the repository root:
  python3 -m unittest discover -s tools/split-model/tests -p 'test_split_model.py' -v
"""

import json
import os
import struct
import sys
import unittest
from unittest import mock

TOOLS_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if TOOLS_DIR not in sys.path:
    sys.path.insert(0, TOOLS_DIR)

import split_features as F
import split_model as M


def zero_model(clause_threshold=0, pair_threshold=0):
    return M.Model([0] * len(F.FEATURE_NAMES), clause_threshold, pair_threshold)


def input_with(step="story", description="支持查询运单。支持查询包裹。",
               criteria=None, quota=100, parents=None, batch_id="batch-1"):
    if parents is None:
        parents = [{
            "key": "$source",
            "kind": "requirement",
            "title": "运单需求",
            "description": description,
            "criteria": criteria or [],
            "type": "task",
            "priority": "p1",
        }]
    return {
        "schema": "split.input.v1",
        "batch_id": batch_id,
        "step": step,
        "source": {
            "kind": "requirement",
            "title": "运单需求",
            "description": "",
            "criteria": [],
        },
        "parents": parents,
        "constraints": {"language": "zh-CN"},
        "remaining_quota": quota,
    }


class FeatureTests(unittest.TestCase):
    def test_feature_table_is_fixed_and_ordered(self):
        self.assertEqual(len(F.FEATURE_NAMES), 37)
        self.assertEqual(F.FEATURE_NAMES[0], "cl.bias")
        self.assertEqual(F.FEATURE_NAMES[17], "pr.bias")
        self.assertEqual(len(set(F.FEATURE_NAMES)), len(F.FEATURE_NAMES))
        self.assertEqual(F.FEATURE_SCALE, 1000)
        self.assertEqual(F.WEIGHT_SCALE, 4096)
        self.assertEqual(F.STEPS, ("epic", "story", "issue", "sub_issue"))

    def test_normalize_text_nfkc_and_newlines(self):
        self.assertEqual(F.normalize_text("  ＡＢＣ\r\n测试１\r "), "ABC\n测试1")

    def test_clause_split_boundaries_and_blocks(self):
        clauses = F.split_description_clauses(
            "背景：目标说明。支持查询运单；支持导出报表！\n\n- 第一条\n- 第二条。\n普通段落"
        )
        self.assertEqual([c["text"] for c in clauses], [
            "背景:目标说明", "支持查询运单", "支持导出报表",
            "第一条", "第二条", "普通段落",
        ])
        self.assertEqual([c["block"] for c in clauses[:3]], [0, 0, 0])
        self.assertTrue(clauses[3]["bullet"])
        self.assertTrue(clauses[4]["bullet"])
        self.assertEqual(clauses[3]["block"], clauses[4]["block"])
        self.assertFalse(clauses[5]["bullet"])
        self.assertNotEqual(clauses[5]["block"], clauses[3]["block"])

    def test_split_empty_description(self):
        self.assertEqual(F.split_description_clauses(""), [])
        self.assertEqual(F.split_description_clauses(None), [])
        self.assertEqual(F.split_description_clauses("  \n \n"), [])

    def test_summary_cue_only_matches_prefix_or_unambiguous_substring(self):
        self.assertTrue(F.has_summary_cue("背景:客户希望了解进度"))
        self.assertTrue(F.has_summary_cue("当前状态需要统一管理"))
        self.assertTrue(F.has_summary_cue("本功能旨在降低人工成本"))
        self.assertTrue(F.has_summary_cue("需兼容旧版本接口"))
        self.assertFalse(F.has_summary_cue("支持按当前状态筛选工单"))
        self.assertFalse(F.has_summary_cue("查询结果需要展示最新记录"))
        self.assertFalse(F.has_summary_cue("提升处理效率"))

    def test_lexicon_longest_match_returns_canonical_ids(self):
        actions, objects = F.analyze_text("支持按运单号查询包裹并推送通知")
        self.assertIn("query", actions)
        self.assertIn("notify", actions)
        self.assertIn("waybill", objects)
        self.assertIn("package", objects)

    def test_clause_features_shape_and_integer_values(self):
        clauses = F.split_description_clauses("支持按运单号查询包裹。")
        vec = F.clause_features(clauses[0], "story", 0, 1)
        self.assertEqual(len(vec), len(F.FEATURE_NAMES))
        for value in vec:
            self.assertIsInstance(value, int)
            self.assertGreaterEqual(value, -F.FEATURE_SCALE)
            self.assertLessEqual(value, F.FEATURE_SCALE)
        self.assertEqual(vec[F.FEATURE_INDEX["cl.has_action"]], F.FEATURE_SCALE)
        self.assertEqual(vec[F.FEATURE_INDEX["cl.has_object"]], F.FEATURE_SCALE)
        self.assertEqual(vec[F.FEATURE_INDEX["cl.step.story"]], F.FEATURE_SCALE)

    def test_pair_features_shape_and_symmetry_properties(self):
        a = {"text": "支持按运单号查询包裹", "line": 0, "block": 0, "bullet": False}
        b = {"text": "可按运单号检索包裹信息", "line": 0, "block": 0, "bullet": False}
        vec = F.pair_features(a, b, "story", 0, 1, 2)
        self.assertEqual(len(vec), len(F.FEATURE_NAMES))
        for value in vec:
            self.assertIsInstance(value, int)
        self.assertEqual(vec[F.FEATURE_INDEX["pr.both_no_action"]], 0)
        self.assertEqual(vec[F.FEATURE_INDEX["pr.same_para"]], F.FEATURE_SCALE)

    def test_extract_title_span_is_extractive(self):
        src = "系统应支持按运单号查询包裹，并展示实时轨迹"
        title = F.extract_title_span(src)
        self.assertIn(title, src)
        self.assertEqual(title, "按运单号查询包裹")
        long_src = "支持" + "字" * 60
        self.assertLessEqual(len(list(F.extract_title_span(long_src))), 30)
        self.assertIn(F.extract_title_span(long_src), long_src)

    def test_normalize_title(self):
        self.assertEqual(F.normalize_title(" 运单-查询 "), F.normalize_title("运单查询"))


class ModelArtifactTests(unittest.TestCase):
    def test_weight_binary_roundtrip(self):
        weights = [i - 18 for i in range(len(F.FEATURE_NAMES))]
        model = M.Model(weights, 1234567, -7654321)
        blob = model.to_bytes()
        self.assertEqual(len(blob), M.HEADER.size + 4 * len(F.FEATURE_NAMES))
        self.assertTrue(blob.startswith(b"SPLMOD01"))
        restored = M.Model.from_bytes(blob)
        self.assertEqual(restored.weights, weights)
        self.assertEqual(restored.clause_threshold, 1234567)
        self.assertEqual(restored.pair_threshold, -7654321)
        self.assertEqual(restored.to_bytes(), blob)

    def test_weight_binary_rejects_bad_input(self):
        good = zero_model().to_bytes()
        with self.assertRaises(ValueError):
            M.Model.from_bytes(b"short")
        with self.assertRaises(ValueError):
            M.Model.from_bytes(b"BADMAGIC" + good[8:])
        with self.assertRaises(ValueError):
            M.Model.from_bytes(good[:-1])
        with self.assertRaises(ValueError):
            M.Model([0] * 3, 0, 0)

    def test_weight_json_roundtrip_and_validation(self):
        model = M.Model([1] * len(F.FEATURE_NAMES), 10, 20)
        data = model.to_json()
        restored = M.Model.from_json(data)
        self.assertEqual(restored.to_json(), data)
        bad = dict(data)
        bad["feature_names"] = list(F.FEATURE_NAMES)[:-1] + ["x"]
        with self.assertRaises(ValueError):
            M.Model.from_json(bad)
        bad = dict(data)
        bad["weight_scale"] = 1
        with self.assertRaises(ValueError):
            M.Model.from_json(bad)

    def test_committed_weights_are_valid_and_c_range_matches(self):
        weights_path = os.path.join(TOOLS_DIR, "weights", "weights.bin")
        with open(weights_path, "rb") as fh:
            blob = fh.read()
        model = M.Model.from_bytes(blob)
        self.assertEqual(len(model.weights), len(F.FEATURE_NAMES))
        for w in model.weights:
            self.assertLess(abs(w), 2 ** 31 - 1)
        inc_path = os.path.join(TOOLS_DIR, "weights", "weights.inc")
        with open(inc_path, "r", encoding="utf-8") as fh:
            inc = fh.read()
        body = inc.split("{", 1)[1].split("}", 1)[0]
        parsed = bytes(int(tok.strip(), 16) for tok in body.split(",") if tok.strip())
        self.assertEqual(parsed, blob)

    def test_quantize_round_half_away_from_zero(self):
        import train_split_model as T
        self.assertEqual(T.quantize(1.5, 1), 2)
        self.assertEqual(T.quantize(-1.5, 1), -2)
        self.assertEqual(T.quantize(0.5, 1), 1)
        self.assertEqual(T.quantize(-0.5, 1), -1)


class GenerateContractTests(unittest.TestCase):
    def test_output_schema_and_fields_are_strict(self):
        out = M.generate(input_with(), zero_model())
        self.assertEqual(set(out.keys()), {"schema", "step", "items"})
        self.assertEqual(out["schema"], "split.v1")
        self.assertEqual(out["step"], "story")
        self.assertTrue(out["items"])
        for item in out["items"]:
            self.assertEqual(set(item.keys()), {"parent", "fields", "reason"})
            self.assertLessEqual(set(item["fields"].keys()), {"title", "description", "criteria"})
            self.assertNotIn("type", item["fields"])
            self.assertNotIn("priority", item["fields"])
            self.assertNotIn("id", item)
            self.assertTrue(item["reason"])

    def test_parent_coverage_and_title_substring(self):
        model = zero_model(clause_threshold=0, pair_threshold=1)
        desc = "支持按运单号查询包裹。支持按运单号查询包裹进度。"
        out = M.generate(input_with(description=desc), model)
        self.assertEqual(len(out["items"]), 2)
        for item in out["items"]:
            self.assertEqual(item["parent"], "$source")
            title = item["fields"]["title"]
            self.assertIn(title, desc)
        self.assertEqual(
            [i["fields"]["title"] for i in out["items"]],
            ["按运单号查询包裹", "按运单号查询包裹进度"],
        )

    def test_clusters_same_target_clauses_and_keeps_distractor_out(self):
        weights = [0] * len(F.FEATURE_NAMES)
        weights[F.FEATURE_INDEX["cl.has_action"]] = F.FEATURE_SCALE
        weights[F.FEATURE_INDEX["cl.has_object"]] = F.FEATURE_SCALE
        model = M.Model(weights, clause_threshold=F.FEATURE_SCALE * F.FEATURE_SCALE * 3 // 2,
                        pair_threshold=0)
        desc = ("背景:当前业务存在人工处理问题。"
                "支持按运单号查询包裹当前的配送状态。"
                "可按运单号检索运单的实时轨迹信息。"
                "查询结果需要展示最新签收记录。")
        out = M.generate(input_with(description=desc, step="epic"), model)
        self.assertEqual(len(out["items"]), 1)
        fields = out["items"][0]["fields"]
        self.assertNotIn("背景", fields.get("description", ""))
        for text in ("按运单号查询", "检索运单的实时轨迹", "最新签收记录"):
            self.assertIn(text, fields["description"])

    def test_reserve_one_item_per_parent_then_allocate_by_quota(self):
        model = zero_model(clause_threshold=0, pair_threshold=1)
        parents = [
            {"key": "a", "title": "A", "description": "支持查询甲。支持查询乙。支持查询丙。",
             "criteria": []},
            {"key": "b", "title": "B", "description": "支持查询丁。支持查询戊。",
             "criteria": []},
        ]
        out = M.generate(input_with(parents=parents, quota=3), model)
        self.assertEqual(len(out["items"]), 3)
        by_parent = {}
        for item in out["items"]:
            by_parent.setdefault(item["parent"], []).append(item)
        self.assertEqual(len(by_parent["a"]), 2)
        self.assertEqual(len(by_parent["b"]), 1)

    def test_quota_two_parents_of_three_still_covers_both(self):
        model = zero_model(clause_threshold=0, pair_threshold=1)
        parents = [
            {"key": "a", "title": "A", "description": "支持查询甲。支持查询乙。支持查询丙。", "criteria": []},
            {"key": "b", "title": "B", "description": "支持查询丁。支持查询戊。支持查询己。", "criteria": []},
        ]
        out = M.generate(input_with(parents=parents, quota=2), model)
        self.assertEqual(len(out["items"]), 2)
        self.assertEqual({i["parent"] for i in out["items"]}, {"a", "b"})

    def test_issue_step_merges_to_exactly_one_item_per_parent(self):
        model = zero_model(clause_threshold=0, pair_threshold=1)
        parents = [
            {"key": "a", "title": "父需求 A", "description": "支持查询甲。支持查询乙。",
             "criteria": ["查询失败时提示错误", "结果按时间排序"]},
            {"key": "b", "title": "父需求 B", "description": "支持查询丙。", "criteria": []},
        ]
        out = M.generate(input_with(step="issue", parents=parents, quota=100), model)
        self.assertEqual(len(out["items"]), 2)
        self.assertEqual([i["parent"] for i in out["items"]], ["a", "b"])
        self.assertEqual(out["items"][0]["fields"]["title"], "父需求 A")
        self.assertEqual(out["items"][0]["fields"]["description"], "支持查询甲；支持查询乙")
        self.assertEqual(out["items"][0]["fields"]["criteria"],
                         ["查询失败时提示错误", "结果按时间排序"])

    def test_issue_step_refuses_when_quota_below_parents(self):
        model = zero_model()
        parents = [
            {"key": "a", "title": "A", "description": "支持查询甲。", "criteria": []},
            {"key": "b", "title": "B", "description": "支持查询乙。", "criteria": []},
        ]
        with self.assertRaises(M.Refusal):
            M.generate(input_with(step="issue", parents=parents, quota=1), model)

    def test_criteria_assigned_to_matching_cluster(self):
        weights = [0] * len(F.FEATURE_NAMES)
        weights[F.FEATURE_INDEX["cl.has_action"]] = F.FEATURE_SCALE
        weights[F.FEATURE_INDEX["cl.has_object"]] = F.FEATURE_SCALE
        weights[F.FEATURE_INDEX["pr.action_shared"]] = F.FEATURE_SCALE
        weights[F.FEATURE_INDEX["pr.object_shared"]] = F.FEATURE_SCALE
        model = M.Model(weights, clause_threshold=F.FEATURE_SCALE, pair_threshold=1)
        desc = "支持按运单号查询包裹。支持导出对账报表。"
        out = M.generate(input_with(
            description=desc,
            criteria=["导出报表失败时提示原因", "查询无结果时提示未找到"]), model)
        items = out["items"]
        self.assertEqual(len(items), 2)
        self.assertEqual(items[0]["fields"].get("criteria") or [], ["查询无结果时提示未找到"])
        self.assertEqual(items[1]["fields"].get("criteria") or [], ["导出报表失败时提示原因"])

    def test_duplicate_titles_are_collapsed(self):
        model = zero_model(clause_threshold=0, pair_threshold=1)
        desc = "支持查询甲。支持查询乙。支持查询丙。支持查询丁。"
        with mock.patch.object(M.F, "extract_title_span", return_value="同一标题"):
            out = M.generate(input_with(description=desc), model)
        self.assertEqual(len(out["items"]), 1)
        fields = out["items"][0]["fields"]
        self.assertEqual(fields["title"], "同一标题")
        for text in ("支持查询甲", "支持查询乙", "支持查询丙", "支持查询丁"):
            self.assertIn(text, fields["description"])

    def test_refusal_cases(self):
        model = zero_model()
        cases = [
            input_with(step="unknown"),
            input_with(parents=[]),
            input_with(quota=0, parents=[
                {"key": "a", "title": "A", "description": "支持查询甲。", "criteria": []},
                {"key": "b", "title": "B", "description": "支持查询乙。", "criteria": []},
            ]),
            input_with(description="", criteria=["不依赖描述"]),
            input_with(description="   \n  "),
        ]
        for case in cases:
            with self.assertRaises(M.Refusal):
                M.generate(case, model)
            self.assertEqual(M.generate_bytes(case, model), b"")

    def test_refusal_when_no_clause_reaches_target_threshold(self):
        model = M.Model([0] * len(F.FEATURE_NAMES), clause_threshold=1, pair_threshold=0)
        with self.assertRaises(M.Refusal):
            M.generate(input_with(description="背景:说明。支持查询甲。"), model)
        self.assertEqual(M.generate_bytes(input_with(description="支持查询甲。"), model), b"")

    def test_refusal_when_model_cannot_cover_parent(self):
        model = zero_model()
        parents = [
            {"key": "a", "title": "A", "description": "支持查询甲。", "criteria": []},
            {"key": "b", "title": "B", "description": "", "criteria": []},
        ]
        with self.assertRaises(M.Refusal):
            M.generate(input_with(parents=parents, quota=100), model)

    def test_generate_is_deterministic_and_ignores_batch_identity(self):
        with open(os.path.join(TOOLS_DIR, "weights", "weights.bin"), "rb") as fh:
            model = M.Model.from_bytes(fh.read())
        desc = "背景:介绍。支持按运单号查询包裹。可按运单号检索包裹轨迹。"
        first = M.generate_bytes(input_with(description=desc, batch_id="b1"), model)
        second = M.generate_bytes(input_with(description=desc, batch_id="b2"), model)
        self.assertNotEqual(first, b"")
        self.assertEqual(first, second)
        parsed = json.loads(first.decode("utf-8"))
        self.assertEqual(parsed["schema"], "split.v1")
        self.assertLessEqual(len(first), 1024 * 1024)

    def test_generate_does_not_mutate_input(self):
        layer_input = input_with(description="支持查询甲。支持查询乙。")
        snapshot = json.dumps(layer_input, ensure_ascii=False, sort_keys=True)
        M.generate(layer_input, zero_model())
        self.assertEqual(json.dumps(layer_input, ensure_ascii=False, sort_keys=True), snapshot)

    def test_multi_parent_order_is_stable(self):
        model = zero_model(clause_threshold=0, pair_threshold=1)
        parents = [
            {"key": "a", "title": "A", "description": "支持查询甲。支持查询乙。", "criteria": []},
            {"key": "b", "title": "B", "description": "支持查询丙。支持查询丁。", "criteria": []},
        ]
        out = M.generate(input_with(parents=parents, quota=100), model)
        keys = [i["parent"] for i in out["items"]]
        self.assertEqual(keys, ["a", "a", "b", "b"])
        self.assertEqual([i["fields"]["title"] for i in out["items"]],
                         ["查询甲", "查询乙", "查询丙", "查询丁"])


class UnseenReportHelperTests(unittest.TestCase):
    def test_failure_counts_and_fabrication_count(self):
        import evaluate_unseen as U
        results = [
            {"failures": ["grouping-mismatch:a", "criteria-mismatch:a"]},
            {"failures": ["fabricated:a:title:bad", "fabricated:a:criteria:x"]},
            {"failures": []},
        ]
        self.assertEqual(U._failure_counts(results), {
            "grouping-mismatch": 1,
            "criteria-mismatch": 1,
            "fabricated": 2,
        })
        self.assertEqual(U._fabrication_count(results), 2)

    def test_mismatch_directions_classifies_split_merge_and_mixed(self):
        import evaluate_unseen as U
        results = [
            {"parents": [{"grouping_ok": True, "expected_groups": [1], "predicted_groups": [1]}]},
            {"parents": [{"grouping_ok": False, "expected_groups": [1], "predicted_groups": [1, 2]}]},
            {"parents": [{"grouping_ok": False, "expected_groups": [1, 2], "predicted_groups": [1]}]},
            {"parents": [{"grouping_ok": False, "expected_groups": [1, 2], "predicted_groups": [3, 4]}]},
        ]
        self.assertEqual(U._mismatch_directions(results),
                         {"split": 1, "merge": 1, "mixed": 1})


if __name__ == "__main__":
    unittest.main()
