"""Reference implementation of the split-restricted-v1 candidate generator.

The generator consumes one SplitLayerInput object (the same JSON the server
passes to the restricted module) and produces either a strict split.v1
candidate output or a deterministic refusal. All decisions are integer-only:

    logit_int = sum(weight_int[i] * feature_int[i])
    same_target  <=> pair_logit_int  >= pair_threshold
    is_target    <=> clause_logit_int >= clause_threshold

This mirrors the intended wasm32 ABI: generate(ptr, len) -> (addr << 32) | len
with a zero-length return meaning "refused; hand over to manual editing".
"""

import json
import struct

import split_features as F

MAGIC = b"SPLMOD01"
WEIGHTS_VERSION = 1
HEADER = struct.Struct("<8sHHHHii")


class Model(object):
    def __init__(self, weights, clause_threshold, pair_threshold,
                 weight_scale=F.WEIGHT_SCALE, feature_scale=F.FEATURE_SCALE,
                 feature_names=None):
        self.weights = list(weights)
        self.clause_threshold = int(clause_threshold)
        self.pair_threshold = int(pair_threshold)
        self.weight_scale = int(weight_scale)
        self.feature_scale = int(feature_scale)
        self.feature_names = list(feature_names or F.FEATURE_NAMES)
        if len(self.weights) != len(F.FEATURE_NAMES):
            raise ValueError("weight vector length does not match feature table")

    @classmethod
    def from_json(cls, data):
        if data["feature_names"] != F.FEATURE_NAMES:
            raise ValueError("weight artifact feature table does not match code")
        if data["weight_scale"] != F.WEIGHT_SCALE or data["feature_scale"] != F.FEATURE_SCALE:
            raise ValueError("weight artifact scales do not match code")
        return cls(data["weights"], data["clause_threshold"], data["pair_threshold"],
                   data["weight_scale"], data["feature_scale"], data["feature_names"])

    def to_json(self):
        return {
            "magic": MAGIC.decode("ascii"),
            "version": WEIGHTS_VERSION,
            "feature_names": list(self.feature_names),
            "weight_scale": self.weight_scale,
            "feature_scale": self.feature_scale,
            "clause_threshold": self.clause_threshold,
            "pair_threshold": self.pair_threshold,
            "weights": list(self.weights),
        }

    def to_bytes(self):
        if len(self.weights) > 65535:
            raise ValueError("too many features")
        out = bytearray(HEADER.pack(
            MAGIC, WEIGHTS_VERSION, len(self.weights),
            self.weight_scale, self.feature_scale,
            self.clause_threshold, self.pair_threshold,
        ))
        for w in self.weights:
            out += struct.pack("<i", int(w))
        return bytes(out)

    @classmethod
    def from_bytes(cls, blob):
        if len(blob) < HEADER.size:
            raise ValueError("weights blob too short")
        magic, version, n_features, wscale, fscale, cth, pth = HEADER.unpack_from(blob, 0)
        if magic != MAGIC or version != WEIGHTS_VERSION:
            raise ValueError("unsupported weights header")
        if n_features != len(F.FEATURE_NAMES):
            raise ValueError("feature count mismatch")
        if wscale != F.WEIGHT_SCALE or fscale != F.FEATURE_SCALE:
            raise ValueError("scale mismatch")
        expect = HEADER.size + 4 * n_features
        if len(blob) != expect:
            raise ValueError("weights blob length mismatch")
        weights = list(struct.unpack_from("<%di" % n_features, blob, HEADER.size))
        return cls(weights, cth, pth, wscale, fscale)


class Refusal(Exception):
    def __init__(self, reason):
        Exception.__init__(self, reason)
        self.reason = reason


def _clause_score(model, vec):
    return sum(model.weights[i] * vec[i] for i in range(len(F.FEATURE_NAMES)))


def _pair_score(model, vec):
    return sum(model.weights[i] * vec[i] for i in range(len(F.FEATURE_NAMES)))


def _generate_parent(step, parent, model):
    """Cluster one parent's description clauses into target groups."""
    desc = F.split_description_clauses(parent.get("description", ""))
    crit = F.criteria_clauses(parent.get("criteria"))
    total = len(desc)
    if total == 0:
        raise Refusal("parent %s has no description clauses" % parent.get("key", ""))

    clause_vecs = []
    clause_scores = []
    for i, clause in enumerate(desc):
        vec = F.clause_features(clause, step, i, total)
        clause_vecs.append(vec)
        clause_scores.append(_clause_score(model, vec))

    clusters = []
    for i, clause in enumerate(desc):
        if clause_scores[i] < model.clause_threshold:
            continue
        best_cluster = None
        best_score = None
        for cluster in clusters:
            pair_best = None
            for j in cluster["members"]:
                pvec = F.pair_features(clause, desc[j], step, i, j, total)
                sc = _pair_score(model, pvec)
                if pair_best is None or sc > pair_best:
                    pair_best = sc
            if pair_best is not None and (best_score is None or pair_best > best_score):
                best_score = pair_best
                best_cluster = cluster
        if best_cluster is not None and best_score >= model.pair_threshold:
            best_cluster["members"].append(i)
            best_cluster["member_scores"].append(clause_scores[i])
            if clause_scores[i] > best_cluster["representative"][1]:
                best_cluster["representative"] = (i, clause_scores[i])
        else:
            clusters.append({
                "members": [i],
                "member_scores": [clause_scores[i]],
                "representative": (i, clause_scores[i]),
                "criteria": [],
            })

    if not clusters:
        raise Refusal("parent %s has no target-likeness clause above clause threshold"
                      % parent.get("key", ""))

    # Stable ordering and duplicate-title collapse.
    clusters.sort(key=lambda c: c["members"][0])
    for cluster in clusters:
        rep_idx = cluster["representative"][0]
        title = F.extract_title_span(desc[rep_idx]["text"])
        if not title:
            title = desc[rep_idx]["text"][:30]
        cluster["title"] = title
        cluster["confidence"] = max(cluster["member_scores"])

    deduped = []
    seen_titles = {}
    for cluster in clusters:
        norm = F.normalize_title(cluster["title"])
        if norm and norm in seen_titles:
            existing = seen_titles[norm]
            existing["members"].extend(cluster["members"])
            existing["members"] = sorted(set(existing["members"]))
            existing["member_scores"].extend(cluster["member_scores"])
            existing["confidence"] = max(existing["confidence"], cluster["confidence"])
            existing["criteria"].extend(cluster["criteria"])
            continue
        if norm:
            seen_titles[norm] = cluster
        deduped.append(cluster)
    clusters = deduped

    # Acceptance clause assignment by highest pair score to any cluster member.
    for criterion in crit:
        best_cluster = None
        best_score = None
        for cluster in clusters:
            for j in cluster["members"]:
                pvec = F.pair_features(criterion, desc[j], step, -1, j, total)
                sc = _pair_score(model, pvec)
                if best_score is None or sc > best_score:
                    best_score = sc
                    best_cluster = cluster
        if criterion["text"] not in best_cluster["criteria"]:
            best_cluster["criteria"].append(criterion["text"])

    return {
        "key": parent.get("key", ""),
        "title": F.normalize_text(parent.get("title", "")),
        "description": F.normalize_text(parent.get("description", "")),
        "clauses": desc,
        "clusters": clusters,
    }


def _cluster_reason(step, clause_indices, sentence_count, score):
    labels = "、".join("第%d句" % (i + 1) for i in sorted(clause_indices))
    if sentence_count == 1:
        return "由父文本%s提取目标（分组置信分 %d）" % (labels, score)
    return "由父文本%s同目标归并（动作/对象与字符重合度聚类，分组置信分 %d）" % (labels, score)


def generate(layer_input, model):
    """Return candidate output dict, or raise Refusal.

    The returned dict is strict split.v1 output with only title/description/
    criteria fields and a grouping reason. Type and priority are intentionally
    omitted: they are not inferred from text and fall back to template defaults.
    """
    step = layer_input.get("step")
    if step not in F.STEPS:
        raise Refusal("unsupported step %r" % (step,))
    parents = layer_input.get("parents") or []
    if not parents:
        raise Refusal("no parents in layer input")
    quota = int(layer_input.get("remaining_quota", 100))
    if quota < len(parents):
        raise Refusal("remaining quota %d cannot cover %d parents" % (quota, len(parents)))

    generated = []
    for parent in parents:
        generated.append(_generate_parent(step, parent, model))

    items = []
    if step == "issue":
        for gen in generated:
            members = []
            for cluster in gen["clusters"]:
                members.extend(cluster["members"])
            members = sorted(set(members))
            criteria = []
            for cluster in sorted(gen["clusters"], key=lambda c: c["members"][0]):
                for c in cluster["criteria"]:
                    if c not in criteria:
                        criteria.append(c)
            best_member = None
            best_score = None
            for idx in members:
                # Recompute clause score through cluster member scores stored on parent clusters.
                sc = 0
                for cluster in gen["clusters"]:
                    if idx in cluster["members"]:
                        pos = cluster["members"].index(idx)
                        sc = cluster["member_scores"][pos]
                        break
                if best_score is None or sc > best_score:
                    best_score = sc
                    best_member = idx
            title = gen["title"] or F.extract_title_span(gen["clauses"][best_member]["text"])
            if not title:
                title = gen["clauses"][best_member]["text"][:30]
            description = _join_clauses([gen["clauses"][m]["text"] for m in members])
            item = {
                "parent": gen["key"],
                "fields": {"title": title},
                "reason": _cluster_reason(step, members, len(members), best_score or 0),
            }
            if description:
                item["fields"]["description"] = description
            if criteria:
                item["fields"]["criteria"] = criteria
            items.append(item)
    else:
        # Reserve one item per parent first, then allocate the remaining quota
        # by descending grouping confidence (stable tie-break).
        reserved = []
        extras = []
        for p_index, gen in enumerate(generated):
            ranked = sorted(gen["clusters"], key=lambda c: (-c["confidence"], c["members"][0]))
            reserved.append((p_index, ranked[0]))
            for cluster in ranked[1:]:
                extras.append((p_index, cluster))
        extras.sort(key=lambda pc: (-pc[1]["confidence"], pc[0], pc[1]["members"][0]))
        budget = quota - len(parents)
        chosen = {p: [c] for p, c in reserved}
        for p_index, cluster in extras:
            if budget <= 0:
                break
            chosen[p_index].append(cluster)
            budget -= 1
        for p_index, gen in enumerate(generated):
            picks = sorted(chosen[p_index], key=lambda c: c["members"][0])
            for cluster in picks:
                description = _join_clauses([gen["clauses"][m]["text"] for m in cluster["members"]])
                item = {
                    "parent": gen["key"],
                    "fields": {"title": cluster["title"]},
                    "reason": _cluster_reason(step, cluster["members"], len(cluster["members"]),
                                              cluster["confidence"]),
                }
                if description:
                    item["fields"]["description"] = description
                if cluster["criteria"]:
                    item["fields"]["criteria"] = list(cluster["criteria"])
                items.append(item)

    return {"schema": "split.v1", "step": step, "items": items}


def _join_clauses(texts):
    cleaned = []
    for text in texts:
        t = text.strip()
        if t and (not cleaned or cleaned[-1] != t):
            cleaned.append(t)
    if not cleaned:
        return ""
    return "；".join(cleaned)


def generate_bytes(layer_input, model):
    """Envelope-level entry point: strict UTF-8 JSON or b"" for refusal."""
    try:
        out = generate(layer_input, model)
    except Refusal:
        return b""
    return json.dumps(out, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
