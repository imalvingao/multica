"""Helpers to author, render and validate split-model corpus samples.

Authoring format (used by authoring_train.py and authoring_heldout.py):

    sample(
        id="epic-h01", step="epic", topic="logistics", category="...",
        parents=[parent("$source", "requirement", "标题", blocks=[
            ("p", [("bg", "背景：..."), ("t1", "支持...")]),
            ("b", [("t1", "支持..."), ("t2", "支持...")]),
        ], criteria=[("t1", "验收...")])],
        remaining_quota=100,
    )

Each clause carries its annotation label directly: "bg" marks a distractor /
background clause that is not a split target; any other label ("t1", "t2", ...)
names the pre-annotated target group the clause belongs to. Criteria labels
name the target the acceptance clause belongs to. The labels are authored here
and never derived from model output.
"""

import hashlib
import json
import os
import unicodedata

_STEP_PUNCT = "。！？；!?;"


def _clean_clause_text(text):
    text = unicodedata.normalize("NFKC", text or "")
    return text.strip().rstrip(_STEP_PUNCT).strip()


def parent(key, kind, title, blocks, criteria=None, quota_expected_targets=None):
    return {
        "key": key,
        "kind": kind,
        "title": title,
        "blocks": blocks,
        "criteria": list(criteria or []),
        "quota_expected_targets": list(quota_expected_targets)
        if quota_expected_targets is not None
        else None,
    }


def sample(sample_id, step, topic, category, parents, remaining_quota=100,
           source=None, expect_refusal=False, notes=""):
    return {
        "id": sample_id,
        "step": step,
        "topic": topic,
        "category": category,
        "remaining_quota": remaining_quota,
        "expect_refusal": expect_refusal,
        "notes": notes,
        "parents": parents,
        "source": source,
    }


def _render_parent(spec):
    desc_lines = []
    clauses = []
    targets = {}
    target_order = []
    criteria_clauses = []
    criteria_texts = []
    acceptance = {}

    block_index = 0
    d_idx = 0
    for style, items in spec["blocks"]:
        if style not in ("p", "b"):
            raise ValueError("unknown block style %r" % style)
        if style == "p":
            line_pieces = []
            for label, raw in items:
                text = _clean_clause_text(raw)
                line_pieces.append(text + "。")
                clause = {
                    "id": "d%d" % d_idx,
                    "kind": "description",
                    "block": block_index,
                    "line": block_index,
                    "bullet": False,
                    "text": text,
                    "target": label if label != "bg" else None,
                }
                clauses.append(clause)
                if label != "bg":
                    if label not in targets:
                        targets[label] = {"id": label, "clause_ids": [], "criterion_ids": []}
                        target_order.append(label)
                    targets[label]["clause_ids"].append(clause["id"])
                d_idx += 1
            desc_lines.append("".join(line_pieces))
            block_index += 1
        else:
            for label, raw in items:
                text = _clean_clause_text(raw)
                desc_lines.append("- " + text + "。")
                clause = {
                    "id": "d%d" % d_idx,
                    "kind": "description",
                    "block": block_index,
                    "line": block_index,
                    "bullet": True,
                    "text": text,
                    "target": label if label != "bg" else None,
                }
                clauses.append(clause)
                if label != "bg":
                    if label not in targets:
                        targets[label] = {"id": label, "clause_ids": [], "criterion_ids": []}
                        target_order.append(label)
                    targets[label]["clause_ids"].append(clause["id"])
                d_idx += 1
            block_index += 1

    c_idx = 0
    for label, raw in spec["criteria"]:
        text = _clean_clause_text(raw)
        if label not in targets:
            raise ValueError("criterion label %r has no target clauses" % label)
        criterion = {
            "id": "c%d" % c_idx,
            "kind": "criteria",
            "text": text,
            "target": label,
        }
        criteria_clauses.append(criterion)
        criteria_texts.append(text)
        acceptance[criterion["id"]] = label
        targets[label]["criterion_ids"].append(criterion["id"])
        c_idx += 1

    description = "\n".join(desc_lines)
    annotation = {
        "clauses": clauses + criteria_clauses,
        "description_clauses": clauses,
        "criteria_clauses": criteria_clauses,
        "targets": [targets[t] for t in target_order],
        "same_target_pairs": [],
        "acceptance_assignment": acceptance,
    }
    for t in annotation["targets"]:
        ids = t["clause_ids"]
        for i in range(len(ids)):
            for j in range(i + 1, len(ids)):
                annotation["same_target_pairs"].append([ids[i], ids[j]])
    if spec["quota_expected_targets"] is not None:
        annotation["quota_expected_targets"] = list(spec["quota_expected_targets"])
    public_parent = {
        "key": spec["key"],
        "kind": spec["kind"],
        "title": spec["title"],
        "description": description,
        "criteria": criteria_texts,
    }
    return public_parent, annotation


def build_sample(spec):
    parents = []
    annotations = []
    for p in spec["parents"]:
        pub, ann = _render_parent(p)
        parents.append(pub)
        annotations.append(ann)
    if spec.get("source"):
        source = dict(spec["source"])
    else:
        first = parents[0]
        source = {
            "kind": "requirement",
            "title": first["title"],
            "description": first["description"],
            "criteria": list(first["criteria"]),
        }
    return {
        "id": spec["id"],
        "step": spec["step"],
        "topic": spec["topic"],
        "category": spec["category"],
        "remaining_quota": spec["remaining_quota"],
        "expect_refusal": bool(spec.get("expect_refusal")),
        "notes": spec.get("notes", ""),
        "source": source,
        "parents": parents,
        "annotations": annotations,
    }


def to_layer_input(sample_record):
    """Strip annotations and produce the wire SplitLayerInput payload."""
    public_parents = []
    for p in sample_record["parents"]:
        item = {
            "key": p["key"],
            "kind": p["kind"],
            "title": p["title"],
            "description": p["description"],
        }
        if p.get("criteria"):
            item["criteria"] = list(p["criteria"])
        public_parents.append(item)
    source = sample_record["source"]
    src = {"kind": source.get("kind", "requirement"), "title": source.get("title", "")}
    if source.get("description"):
        src["description"] = source["description"]
    if source.get("criteria"):
        src["criteria"] = list(source["criteria"])
    return {
        "schema": "split.v1",
        "batch_id": "corpus-%s" % sample_record["id"],
        "step": sample_record["step"],
        "source": src,
        "parents": public_parents,
        "constraints": {
            "output_schema": "split.v1",
            "max_nodes": 100,
            "max_depth": 4,
            "include_children": True,
            "template_rev": 1,
        },
        "remaining_quota": sample_record["remaining_quota"],
    }


def validate_record(record):
    """Structural checks used by corpus manifests and tests."""
    assert record["step"] in ("epic", "story", "issue", "sub_issue")
    assert record["parents"], "sample needs at least one parent"
    assert len(record["parents"]) == len(record["annotations"])
    keys = set()
    for p, ann in zip(record["parents"], record["annotations"]):
        assert p["key"] not in keys, "duplicate parent key"
        keys.add(p["key"])
        if record["step"] == "issue":
            assert len(ann["targets"]) == 1 or record["expect_refusal"], "issue step pre-label must be one target"
        desc_ids = {c["id"] for c in ann["description_clauses"]}
        for t in ann["targets"]:
            for cid in t["clause_ids"]:
                assert cid in desc_ids
        for pair in ann["same_target_pairs"]:
            assert pair[0] in desc_ids and pair[1] in desc_ids
        for cid, tid in ann["acceptance_assignment"].items():
            assert tid in {t["id"] for t in ann["targets"]}
    return True


def canonical_json(obj):
    return json.dumps(obj, ensure_ascii=False, sort_keys=True, separators=(",", ":"))


def write_jsonl(path, records):
    records = sorted(records, key=lambda r: r["id"])
    with open(path, "w", encoding="utf-8") as fh:
        for record in records:
            validate_record(record)
            fh.write(json.dumps(record, ensure_ascii=False, sort_keys=True, separators=(",", ":")))
            fh.write("\n")
    return [r["id"] for r in records]


def read_jsonl(path):
    out = []
    with open(path, "r", encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if line:
                out.append(json.loads(line))
    return out


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()
