#!/usr/bin/env python3
"""Deterministic trainer for the split-model integer logistic regression.

Usage:
  python3 train_split_model.py --corpus corpus --out weights

Training is fully deterministic: corpus order (sorted by sample id), clause
order (document order), fixed seed constant (no random sampling is used),
full-batch gradient descent in float64, then fixed Q12 quantization. Running
the command twice produces byte-identical weights.bin.
"""

import argparse
import hashlib
import json
import math
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import split_features as F
import split_model as M
from corpus import corpus_common as C

SEED = 20261231
L2 = 0.05
LEARNING_RATE = 0.5
ITERATIONS = 1200
TRAIN_COMMAND = "python3 tools/split-model/train_split_model.py --corpus tools/split-model/corpus --out tools/split-model/weights"
EVAL_COMMAND = "python3 tools/split-model/evaluate_split_model.py --corpus tools/split-model/corpus --weights tools/split-model/weights --out tools/split-model/reports"


def quantize(value, scale):
    scaled = value * scale
    if scaled >= 0:
        return int(math.floor(scaled + 0.5))
    return -int(math.floor(-scaled + 0.5))


def sigmoid(z):
    if z >= 0:
        return 1.0 / (1.0 + math.exp(-z))
    ez = math.exp(z)
    return ez / (1.0 + ez)


def build_examples(records):
    clause_examples = []
    pair_examples = []
    for record in sorted(records, key=lambda r: r["id"]):
        step = record["step"]
        for parent, annotation in zip(record["parents"], record["annotations"]):
            clauses = F.split_description_clauses(parent.get("description", ""))
            annotated = annotation["description_clauses"]
            if [c["text"] for c in clauses] != [c["text"] for c in annotated]:
                raise ValueError("corpus boundary mismatch in %s" % record["id"])
            total = len(clauses)
            labels = [c["target"] for c in annotated]
            for i, clause in enumerate(clauses):
                vec = F.clause_features(clause, step, i, total)
                clause_examples.append((vec, 1 if labels[i] is not None else 0))
            for i in range(total):
                if labels[i] is None:
                    continue
                for j in range(i + 1, total):
                    if labels[j] is None:
                        continue
                    vec = F.pair_features(clauses[i], clauses[j], step, i, j, total)
                    pair_examples.append((vec, 1 if labels[i] == labels[j] else 0))
    return clause_examples, pair_examples


def train_head(examples, prefix, weight_scale):
    n_features = len(F.FEATURE_NAMES)
    active = [i for i, name in enumerate(F.FEATURE_NAMES) if name.startswith(prefix)]
    positives = sum(y for _, y in examples)
    negatives = len(examples) - positives
    if positives == 0 or negatives == 0:
        raise ValueError("training examples for %s need both classes" % prefix)
    pos_w = float(len(examples)) / (2.0 * positives)
    neg_w = float(len(examples)) / (2.0 * negatives)
    w = [0.0] * n_features
    for _ in range(ITERATIONS):
        grad = [0.0] * n_features
        for vec, y in examples:
            z = 0.0
            for idx in active:
                z += w[idx] * vec[idx]
            z /= F.FEATURE_SCALE
            p = sigmoid(z)
            coef = (p - y) * (pos_w if y == 1 else neg_w)
            for idx in active:
                grad[idx] += coef * vec[idx] / F.FEATURE_SCALE
        n = float(len(examples))
        for idx in active:
            g = grad[idx] / n
            if not F.FEATURE_NAMES[idx].endswith(".bias"):
                g += L2 * w[idx]
            w[idx] -= LEARNING_RATE * g
    return w


def tune_threshold(examples, weights):
    """Pick an integer threshold maximizing F1, then accuracy, then score."""
    best_key = None
    best_threshold = 0
    scores = []
    for vec, y in examples:
        scores.append((sum(weights[i] * vec[i] for i in range(len(F.FEATURE_NAMES))), y))
    candidates = sorted(set(s for s, _ in scores) | set(s + 1 for s, _ in scores))
    for th in candidates:
        tp = fp = fn = tn = 0
        for s, y in scores:
            pred = 1 if s >= th else 0
            if pred == 1 and y == 1:
                tp += 1
            elif pred == 1 and y == 0:
                fp += 1
            elif pred == 0 and y == 1:
                fn += 1
            else:
                tn += 1
        precision = tp / float(tp + fp) if tp + fp else 0.0
        recall = tp / float(tp + fn) if tp + fn else 0.0
        f1 = 2 * precision * recall / (precision + recall) if precision + recall else 0.0
        acc = (tp + tn) / float(len(scores))
        key = (round(f1, 12), round(acc, 12), th)
        if best_key is None or key > best_key:
            best_key = key
            best_threshold = th
    return best_threshold


def classification_metrics(examples, weights, threshold):
    tp = fp = fn = tn = 0
    for vec, y in examples:
        s = sum(weights[i] * vec[i] for i in range(len(F.FEATURE_NAMES)))
        pred = 1 if s >= threshold else 0
        if pred == 1 and y == 1:
            tp += 1
        elif pred == 1 and y == 0:
            fp += 1
        elif pred == 0 and y == 1:
            fn += 1
        else:
            tn += 1
    precision = tp / float(tp + fp) if tp + fp else 0.0
    recall = tp / float(tp + fn) if tp + fn else 0.0
    f1 = 2 * precision * recall / (precision + recall) if precision + recall else 0.0
    acc = (tp + tn) / float(len(examples)) if examples else 0.0
    return {
        "total": len(examples), "tp": tp, "fp": fp, "fn": fn, "tn": tn,
        "precision": round(precision, 6), "recall": round(recall, 6),
        "f1": round(f1, 6), "accuracy": round(acc, 6),
    }


def emit_c_array(blob, path):
    lines = [
        "/* Generated by tools/split-model/train_split_model.py. Do not edit. */",
        "/* Little-endian weights blob; layout described in weights.json. */",
        "static const unsigned char SPLIT_MODEL_WEIGHTS[%d] = {" % len(blob),
    ]
    for i in range(0, len(blob), 12):
        chunk = ", ".join("0x%02x" % b for b in blob[i:i + 12])
        lines.append("  " + chunk + ",")
    lines.append("};")
    with open(path, "w", encoding="utf-8", newline="\n") as fh:
        fh.write("\n".join(lines) + "\n")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--corpus", default="corpus")
    parser.add_argument("--out", default="weights")
    args = parser.parse_args()

    train = C.read_jsonl(os.path.join(args.corpus, "train.jsonl"))
    dev = C.read_jsonl(os.path.join(args.corpus, "dev.jsonl"))
    clause_train, pair_train = build_examples(train)
    clause_dev, pair_dev = build_examples(dev)

    clause_w = train_head(clause_train, "cl.", F.WEIGHT_SCALE)
    pair_w = train_head(pair_train, "pr.", F.WEIGHT_SCALE)
    float_weights = [clause_w[i] if F.FEATURE_NAMES[i].startswith("cl.") else pair_w[i]
                     for i in range(len(F.FEATURE_NAMES))]
    int_weights = [quantize(w, F.WEIGHT_SCALE) for w in float_weights]

    clause_threshold = tune_threshold(clause_dev, int_weights)
    pair_threshold = tune_threshold(pair_dev, int_weights)

    model = M.Model(int_weights, clause_threshold, pair_threshold)
    os.makedirs(args.out, exist_ok=True)
    blob = model.to_bytes()
    with open(os.path.join(args.out, "weights.bin"), "wb") as fh:
        fh.write(blob)
    emit_c_array(blob, os.path.join(args.out, "weights.inc"))
    with open(os.path.join(args.out, "weights.json"), "w", encoding="utf-8", newline="\n") as fh:
        json.dump(model.to_json(), fh, ensure_ascii=False, indent=2, sort_keys=True)
        fh.write("\n")

    manifest = {
        "model": "split-model",
        "format": "SPLMOD01",
        "version": M.WEIGHTS_VERSION,
        "seed": SEED,
        "deterministic_order": "corpus sorted by id; clauses in document order; full-batch gradient descent; no shuffle",
        "hyperparameters": {"l2": L2, "learning_rate": LEARNING_RATE, "iterations": ITERATIONS,
                            "weight_scale": F.WEIGHT_SCALE, "feature_scale": F.FEATURE_SCALE},
        "weights_bin_sha256": hashlib.sha256(blob).hexdigest(),
        "weights_bin_bytes": len(blob),
        "feature_count": len(F.FEATURE_NAMES),
        "feature_names": list(F.FEATURE_NAMES),
        "clause_threshold": clause_threshold,
        "pair_threshold": pair_threshold,
        "training": {
            "train_samples": len(train),
            "dev_samples": len(dev),
            "clause_examples": len(clause_train),
            "pair_examples": len(pair_train),
            "clause_metrics_train": classification_metrics(clause_train, int_weights, clause_threshold),
            "pair_metrics_train": classification_metrics(pair_train, int_weights, pair_threshold),
            "clause_metrics_dev": classification_metrics(clause_dev, int_weights, clause_threshold),
            "pair_metrics_dev": classification_metrics(pair_dev, int_weights, pair_threshold),
        },
        "corpus_files": {
            name: hashlib.sha256(open(os.path.join(args.corpus, name), "rb").read()).hexdigest()
            for name in ("train.jsonl", "dev.jsonl", "heldout.jsonl")
            if os.path.exists(os.path.join(args.corpus, name))
        },
        "lexicon_sha256": hashlib.sha256(open(F.LEXICON_PATH, "rb").read()).hexdigest(),
        "train_command": TRAIN_COMMAND,
        "eval_command": EVAL_COMMAND,
    }
    with open(os.path.join(args.out, "manifest.json"), "w", encoding="utf-8", newline="\n") as fh:
        json.dump(manifest, fh, ensure_ascii=False, indent=2, sort_keys=True)
        fh.write("\n")
    print(json.dumps({
        "weights_bin_sha256": manifest["weights_bin_sha256"],
        "clause_threshold": clause_threshold,
        "pair_threshold": pair_threshold,
        "clause_metrics_dev": manifest["training"]["clause_metrics_dev"],
        "pair_metrics_dev": manifest["training"]["pair_metrics_dev"],
    }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
