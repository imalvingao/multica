"""Deterministic feature extraction for the split-model reference implementation.

The extractor is intentionally pure integer/string logic: no randomness, no
locale-dependent calls and no floating point in any score path. The same
feature table and lexicons are consumed by training, evaluation and, later, by
the wasm reference port built in a follow-up step.
"""

import json
import os
import re
import unicodedata

_HERE = os.path.dirname(os.path.abspath(__file__))
LEXICON_PATH = os.path.join(_HERE, "spec", "lexicons.json")

# Fixed feature order. The quantized weights data file stores one int32 per
# entry in exactly this order. Do not reorder without bumping WEIGHTS_VERSION.
FEATURE_NAMES = [
    # Clause target-likeness head (cl.*)
    "cl.bias",
    "cl.step.epic",
    "cl.step.story",
    "cl.step.issue",
    "cl.step.sub_issue",
    "cl.has_action",
    "cl.has_object",
    "cl.action_count",
    "cl.object_count",
    "cl.action_obj",
    "cl.len_short",
    "cl.len_long",
    "cl.first",
    "cl.last",
    "cl.bullet",
    "cl.relpos",
    "cl.summary_cue",
    # Pair same-target head (pr.*)
    "pr.bias",
    "pr.step.epic",
    "pr.step.story",
    "pr.step.issue",
    "pr.step.sub_issue",
    "pr.ngram_jaccard",
    "pr.ngram_overlap",
    "pr.action_jaccard",
    "pr.object_jaccard",
    "pr.action_shared",
    "pr.object_shared",
    "pr.action_count",
    "pr.object_count",
    "pr.both_no_action",
    "pr.both_no_object",
    "pr.same_para",
    "pr.adjacent",
    "pr.pos_dist",
    "pr.bullet_both",
    "pr.len_ratio",
]

FEATURE_INDEX = {name: i for i, name in enumerate(FEATURE_NAMES)}
FEATURE_SCALE = 1000
WEIGHT_SCALE = 4096  # Q12

STEPS = ("epic", "story", "issue", "sub_issue")
STEP_INDEX = {step: i for i, step in enumerate(STEPS)}

# Background/overview and constraint cue markers. They are hand-written
# generic Chinese discourse cues used as a binary feature; the learned weight
# decides how strongly they push a clause toward "not a split target".
# Prefix cues only count at the start of a clause so that ordinary target text
# containing words such as "当前状态" or "效率" is not misread as background.
SUMMARY_PREFIX_CUES = [
    "背景",
    "目标",
    "总体目标",
    "整体目标",
    "整体规划",
    "概述",
    "为了",
    "希望",
    "当前",
    "目前",
    "现状",
    "现阶段",
    "本需求",
    "本史诗",
    "本故事",
    "本次",
    "说明",
    "备注",
    "注意",
    "规划",
    "总体",
    "主要",
    "同时",
    "系统需兼容",
    "需兼容",
]
# Unambiguous discourse markers that can appear slightly after a lead subject.
SUMMARY_SUBSTRING_CUES = [
    "旨在",
    "总体目标",
    "整体目标",
    "不涉及",
    "不在本次",
    "无需",
    "保持不变",
    "范围外",
]

_BULLET_PREFIX_RE = re.compile(
    r"^\s*(?:[-*•·]|(?:\d+|[一二三四五六七八九十]+)[.、)）]|"
    r"\((?:\d+|[一二三四五六七八九十]+)\)|（(?:\d+|[一二三四五六七八九十]+)）|"
    r"[①②③④⑤⑥⑦⑧⑨⑩])\s*"
)
_SENTENCE_SPLIT_RE = re.compile(r"[。！？；!?;]+|\.(?=\s|$)")
_CJK_ALNUM_RE = re.compile(r"[0-9a-zA-Z\u4e00-\u9fff]+")


def load_lexicons(path=LEXICON_PATH):
    with open(path, "r", encoding="utf-8") as fh:
        data = json.load(fh)
    actions = {}
    for canon, surfaces in data["actions"].items():
        for surface in surfaces:
            actions[surface] = canon
    objects = {}
    for canon, surfaces in data["objects"].items():
        for surface in surfaces:
            objects[surface] = canon
    return {
        "actions": actions,
        "objects": objects,
        "action_surfaces": sorted(actions.keys(), key=lambda s: (-len(s), s)),
        "object_surfaces": sorted(objects.keys(), key=lambda s: (-len(s), s)),
    }


_LEXICONS = None


def lexicons():
    global _LEXICONS
    if _LEXICONS is None:
        _LEXICONS = load_lexicons()
    return _LEXICONS


def normalize_text(text):
    text = unicodedata.normalize("NFKC", text or "")
    text = text.replace("\r\n", "\n").replace("\r", "\n")
    return text.strip()


def match_lexicon(text, table, surfaces):
    """Greedy longest-surface match; returns the set of canonical ids."""
    found = set()
    i = 0
    n = len(text)
    while i < n:
        matched = None
        for surface in surfaces:
            if text.startswith(surface, i):
                matched = surface
                break
        if matched is not None:
            found.add(table[matched])
            i += len(matched)
        else:
            i += 1
    return found


def analyze_text(text):
    lex = lexicons()
    actions = match_lexicon(text, lex["actions"], lex["action_surfaces"])
    objects = match_lexicon(text, lex["objects"], lex["object_surfaces"])
    return actions, objects


def char_ngrams(text, n=2):
    clean = "".join(_CJK_ALNUM_RE.findall(unicodedata.normalize("NFKC", text or "").lower()))
    if not clean:
        return set()
    if len(clean) < n:
        return set(clean)
    return {clean[i:i + n] for i in range(len(clean) - n + 1)}


def has_summary_cue(text):
    for cue in SUMMARY_PREFIX_CUES:
        if text.startswith(cue):
            return True
    for cue in SUMMARY_SUBSTRING_CUES:
        if cue in text:
            return True
    return False


def split_description_clauses(description):
    """Split one parent description into ordered clauses.

    Returns a list of dicts with keys: text, line, block, bullet.
    Boundaries: lines -> bullet prefix stripping -> sentence terminators.
    A blank line is ignored. Consecutive bullet lines share a block id; each
    paragraph line is its own block. This function is deterministic and is the
    only clause-boundary logic in the inference path.
    """
    text = normalize_text(description)
    if not text:
        return []
    clauses = []
    bullet_block = -1
    block = 0
    for line in text.split("\n"):
        stripped = line.strip()
        if not stripped:
            bullet_block = -1
            continue
        bullet = False
        m = _BULLET_PREFIX_RE.match(line)
        if m:
            bullet = True
            stripped = line[m.end():].strip()
        if bullet:
            if bullet_block < 0:
                bullet_block = block
                block += 1
            line_block = bullet_block
        else:
            bullet_block = -1
            line_block = block
            block += 1
        for piece in _SENTENCE_SPLIT_RE.split(stripped):
            piece = piece.strip().strip("，,、").strip()
            if piece:
                clauses.append({
                    "text": piece,
                    "line": line_block,
                    "block": line_block,
                    "bullet": bullet,
                })
    return clauses


def criteria_clauses(criteria):
    out = []
    for item in criteria or []:
        text = normalize_text(item)
        if text:
            out.append({
                "text": text,
                "line": -1,
                "block": -1,
                "bullet": False,
                "criteria": True,
            })
    return out


def _norm_ratio(num, den):
    if den <= 0:
        return 0
    return (num * FEATURE_SCALE) // den


def _clamp_feature(value):
    if value < -FEATURE_SCALE:
        return -FEATURE_SCALE
    if value > FEATURE_SCALE:
        return FEATURE_SCALE
    return value


def clause_features(clause, step, index, total):
    """Return the dense int feature vector (len FEATURE_NAMES), cl.* block."""
    text = clause["text"]
    actions, objects = analyze_text(text)
    vec = [0] * len(FEATURE_NAMES)
    vec[FEATURE_INDEX["cl.bias"]] = FEATURE_SCALE
    step_key = "cl.step.%s" % step
    if step_key in FEATURE_INDEX:
        vec[FEATURE_INDEX[step_key]] = FEATURE_SCALE
    if actions:
        vec[FEATURE_INDEX["cl.has_action"]] = FEATURE_SCALE
    if objects:
        vec[FEATURE_INDEX["cl.has_object"]] = FEATURE_SCALE
    vec[FEATURE_INDEX["cl.action_count"]] = min(len(actions), 3) * (FEATURE_SCALE // 3)
    vec[FEATURE_INDEX["cl.object_count"]] = min(len(objects), 3) * (FEATURE_SCALE // 3)
    if actions and objects:
        vec[FEATURE_INDEX["cl.action_obj"]] = FEATURE_SCALE
    length = len(text)
    if length < 8:
        vec[FEATURE_INDEX["cl.len_short"]] = FEATURE_SCALE
    if length > 40:
        vec[FEATURE_INDEX["cl.len_long"]] = FEATURE_SCALE
    is_criteria = bool(clause.get("criteria"))
    if not is_criteria and index == 0:
        vec[FEATURE_INDEX["cl.first"]] = FEATURE_SCALE
    if not is_criteria and total > 0 and index == total - 1:
        vec[FEATURE_INDEX["cl.last"]] = FEATURE_SCALE
    if clause.get("bullet"):
        vec[FEATURE_INDEX["cl.bullet"]] = FEATURE_SCALE
    if not is_criteria and index >= 0 and total > 1:
        vec[FEATURE_INDEX["cl.relpos"]] = _norm_ratio(index, total - 1)
    if has_summary_cue(text):
        vec[FEATURE_INDEX["cl.summary_cue"]] = FEATURE_SCALE
    return vec


def pair_features(a, b, step, ia=-1, ib=-1, total=0):
    """Return the dense int feature vector (len FEATURE_NAMES), pr.* block."""
    ta, tb = a["text"], b["text"]
    aa, oa = analyze_text(ta)
    ab, ob = analyze_text(tb)
    ga, gb = char_ngrams(ta), char_ngrams(tb)
    vec = [0] * len(FEATURE_NAMES)
    vec[FEATURE_INDEX["pr.bias"]] = FEATURE_SCALE
    step_key = "pr.step.%s" % step
    if step_key in FEATURE_INDEX:
        vec[FEATURE_INDEX[step_key]] = FEATURE_SCALE
    inter = ga & gb
    union = ga | gb
    vec[FEATURE_INDEX["pr.ngram_jaccard"]] = _norm_ratio(len(inter), len(union))
    vec[FEATURE_INDEX["pr.ngram_overlap"]] = _norm_ratio(len(inter), min(len(ga), len(gb)) if ga and gb else 0)
    vec[FEATURE_INDEX["pr.action_jaccard"]] = _norm_ratio(len(aa & ab), len(aa | ab))
    vec[FEATURE_INDEX["pr.object_jaccard"]] = _norm_ratio(len(oa & ob), len(oa | ob))
    vec[FEATURE_INDEX["pr.action_shared"]] = FEATURE_SCALE if (aa & ab) else 0
    vec[FEATURE_INDEX["pr.object_shared"]] = FEATURE_SCALE if (oa & ob) else 0
    vec[FEATURE_INDEX["pr.action_count"]] = min(len(aa & ab), 2) * (FEATURE_SCALE // 2)
    vec[FEATURE_INDEX["pr.object_count"]] = min(len(oa & ob), 2) * (FEATURE_SCALE // 2)
    if not aa and not ab:
        vec[FEATURE_INDEX["pr.both_no_action"]] = FEATURE_SCALE
    if not oa and not ob:
        vec[FEATURE_INDEX["pr.both_no_object"]] = FEATURE_SCALE
    if not a.get("criteria") and not b.get("criteria"):
        if a.get("line", -1) == b.get("line", -2) and not a.get("bullet") and not b.get("bullet"):
            vec[FEATURE_INDEX["pr.same_para"]] = FEATURE_SCALE
        if a.get("bullet") and b.get("bullet") and a.get("block", -1) == b.get("block", -2) and ia >= 0 and abs(ia - ib) == 1:
            vec[FEATURE_INDEX["pr.adjacent"]] = FEATURE_SCALE
        if ia >= 0 and ib >= 0 and abs(ia - ib) == 1:
            vec[FEATURE_INDEX["pr.adjacent"]] = FEATURE_SCALE
        if ia >= 0 and ib >= 0 and total > 1:
            vec[FEATURE_INDEX["pr.pos_dist"]] = _norm_ratio(abs(ia - ib), total - 1)
    if a.get("bullet") and b.get("bullet"):
        vec[FEATURE_INDEX["pr.bullet_both"]] = FEATURE_SCALE
    la, lb = len(ta), len(tb)
    smaller, larger = (la, lb) if la <= lb else (lb, la)
    vec[FEATURE_INDEX["pr.len_ratio"]] = _norm_ratio(smaller, larger)
    return vec


def dot_clause(vec, weights):
    return sum(weights[i] * vec[i] for i in range(len(FEATURE_NAMES)))


def extract_title_span(clause_text, max_runes=30):
    """Extractive title span: strip lead-ins and cut at the first sub-clause.

    The result is always a contiguous substring of the source clause (after
    removing a leading list marker), so a title cannot introduce new facts.
    """
    text = normalize_text(clause_text)
    text = _BULLET_PREFIX_RE.sub("", text).strip()
    lead_ins = [
        "系统应该", "系统应", "系统需要", "系统需", "系统可", "系统支持", "系统",
        "支持", "实现", "提供", "具备", "允许", "可以", "能够", "需要", "应", "可",
        "用户可", "用户能够", "用户", "管理员可", "管理员", "对",
    ]
    changed = True
    while changed:
        changed = False
        for lead in lead_ins:
            if text.startswith(lead) and len(text) > len(lead) + 2:
                text = text[len(lead):].lstrip("，,、 ")
                changed = True
                break
    for sep in ("，", ",", "；", ";", "：", ":"):
        idx = text.find(sep)
        if idx > 0:
            text = text[:idx]
            break
    text = text.strip("。！？!? ")
    runes = list(text)
    if len(runes) > max_runes:
        text = "".join(runes[:max_runes])
    return text


def normalize_title(title):
    clean = "".join(_CJK_ALNUM_RE.findall((title or "").lower()))
    return clean
