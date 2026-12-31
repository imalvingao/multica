# Split model reference implementation (`tools/split-model`)

Reference implementation of the restricted candidate generator for the
split contract (`split.v1`): a small extractive Chinese text splitter that
takes a `SplitLayerInput` JSON envelope and returns either a strict
`split.v1` output or a deterministic refusal (empty byte string).

This directory contains the self-authored synthetic corpus, corpus
authoring scripts, deterministic feature extraction, training, evaluation,
frozen weights and reports. It is pure Python 3 standard library code and
intentionally mirrors the integer-only decisions intended for the
restricted module port.

## Layout

| Path | Purpose |
|---|---|
| `spec/lexicons.json` | Hand-written generic Chinese action/object surface lexicons (version 1; 119 action and 205 object canonical ids). |
| `split_features.py` | NFKC normalization, clause splitting, lexicon matching, 37-entry fixed feature table, extractive title span. |
| `split_model.py` | Integer-only inference, weight blob reader/writer, clustering, quota reservation, issue merge, refusal rules. |
| `train_split_model.py` | Deterministic logistic-regression training with fixed seed/order, quantization, dev threshold tuning, artifact writer. |
| `evaluate_split_model.py` | Held-out per-example comparison, failure reporting, offline ablation and markdown report writer. |
| `evaluate_unseen.py` | Independent unseen held-out evaluation reusing the frozen evaluation rules unchanged. |
| `corpus/authoring_train.py` | Deterministic generator for the train/dev splits (fixed seed, topic-partitioned). |
| `corpus/authoring_heldout.py` | Hand-authored original held-out samples (grouping and refusal) on unseen topics; retained as regression history. |
| `corpus/authoring_unseen.py` | Independently hand-authored unseen held-out samples frozen after the model. |
| `corpus/corpus_common.py` | Corpus DSL helpers, rendering, schema validation and JSONL I/O. |
| `corpus/{train,dev,heldout,heldout_unseen}.jsonl` | Generated corpus splits (72 train, 24 dev, 33 original held-out, 33 unseen held-out). |
| `weights/` | Frozen model artifact: `weights.bin`, `weights.inc`, `weights.json`, `manifest.json`. |
| `reports/` | Frozen evaluation outputs: original `heldout-report.md`, `eval_heldout.json`, `ablation.json`; unseen `heldout-unseen-report.md`, `eval_unseen.json`, `ablation_unseen.json`. |
| `docs/` | Corpus/annotation method, unseen pre-annotation freeze, model card, license and redistribution review. |
| `tests/` | Unit tests and integration tests. |

## Reproduce

Run from the repository root with Python 3.9+ (no third-party packages):

```sh
# 1. Regenerate the synthetic corpus (optional; files are committed).
python3 tools/split-model/corpus/authoring_train.py
python3 tools/split-model/corpus/authoring_heldout.py
python3 tools/split-model/corpus/authoring_unseen.py

# 2. Train (fixed seed 20261231, fixed order, deterministic artifacts).
python3 tools/split-model/train_split_model.py \
  --corpus tools/split-model/corpus \
  --out tools/split-model/weights

# 3. Evaluate on the original held-out split (regression) and unseen split,
#    and run offline ablations for both.
python3 tools/split-model/evaluate_split_model.py \
  --corpus tools/split-model/corpus \
  --weights tools/split-model/weights \
  --out tools/split-model/reports
python3 tools/split-model/evaluate_unseen.py \
  --corpus tools/split-model/corpus \
  --weights tools/split-model/weights \
  --out tools/split-model/reports

# 4. Tests.
python3 -m unittest discover -s tools/split-model/tests -p 'test_split_model.py' -v
python3 -m unittest discover -s tools/split-model/tests -p 'test_split_model_integration.py' -v
python3 -m unittest discover -s tools/split-model/tests -v
```

The training and evaluation commands exit with code `0` on success and a
non-zero code on error. Training twice must produce identical
`weights.bin` (sha256
`2d53e5e25bfe2ad8b404964af0ae03107dff5c5134ca23be8bf0244eefe31b6f`), and
evaluation twice must produce identical original report files and unseen
report files. The integration tests assert this against the committed
artifacts.

## Model at a glance

- Two heads sharing one weight vector: clause target-likeness (`cl.*`) and
  sentence-pair same-target (`pr.*`), 37 integer features in a fixed order.
- Features: char bigram overlap, lexicon action/object overlap, sentence
  position and paragraph/bullet structure, length ratios, summary cues.
- Clause score is compared with `clause_threshold`; pair score with
  `pair_threshold`; all scores are integer `sum(weight[i] * feature[i])`
  with `weight_scale=4096` (Q12) and `feature_scale=1000`.
- One item per parent is reserved first, remaining quota is allocated by
  descending grouping confidence; the `issue` step always produces exactly
  one merged item per parent.
- Titles and descriptions are extractive spans from the parent text;
  criteria are assigned to the best-matching cluster. Refusal returns an
  empty byte string when input has no usable clauses, no target-likeness
  clause, or quota cannot cover all parents.

## Held-out results and scope

Original held-out split (retained as regression history; inspected during
earlier development diagnosis, so not an untouched blind test):

| step | grouping passed | refusal passed | meets >= 9/10 grouping |
|---|---|---|---|
| epic | 4/10 | 1/1 | no |
| story | 5/10 | 1/1 | no |
| issue | 10/10 | 1/1 | yes |

Independent unseen held-out split (pre-annotations and summary committed
in `33eade74c973f60f89c4e682460ad3f5b1e9d413` before evaluation):

| step | grouping passed | refusal passed | fabricated failures | meets >= 9/10 grouping |
|---|---|---|---|---|
| epic | 3/10 | 1/1 | 0 | no |
| story | 1/10 | 1/1 | 0 | no |
| issue | 10/10 | 1/1 | 0 | yes |

The frozen model does **not** meet the "at least 9 of 10 unseen examples
per step match the pre-label grouping with no fabrication" bar for `epic`
and `story` on the independent unseen set (and also not on the original
set). It is not production qualified. See
`reports/heldout-unseen-report.md`, `docs/unseen-heldout-preannotation.md`
and `docs/model-and-features.md` for the full disclosure, dev metrics,
threshold basis, per-example deviations, fabrication checks, ablation
results and retraining suggestions. Production qualification (compiled
restricted module, double build digest, sandbox probe and repeated
executions) is owned by a separate follow-up step.
