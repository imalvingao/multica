# Model, features and held-out evaluation

## Overview

`split_model.py` is a deterministic, extractive, integer-only reference
implementation of the split-restricted-v1 candidate generator. It reads a
`SplitLayerInput` envelope (`step`, `parents[]`, `remaining_quota`, ...) and
produces a strict `split.v1` output or refuses by returning an empty byte
string. It does not branch on sample identifiers, does not call external
services and does not invent business facts: titles, descriptions and
criteria are extracted from the parent's own text.

Two binary logistic heads share one weight vector:

- `cl.*` (17 features): is this description clause a target clause or
  background/overview/constraint/distractor?
- `pr.*` (20 features): do two clauses describe the same target and
  should they be grouped into one item?

`FEATURE_NAMES` in `split_features.py` fixes the exact order of all 37
features. Feature scale is `1000`; weights are stored as Q12 integers
(`weight_scale = 4096`). All inference decisions use integer sums only:

```
clause_score = sum(weights[i] * clause_features[i])
pair_score   = sum(weights[i] * pair_features[i])
is_target    <=> clause_score >= clause_threshold
same_target  <=> pair_score   >= pair_threshold
```

## Feature table

| index | feature | meaning |
|---|---|---|
| 0 | `cl.bias` | clause head bias |
| 1–4 | `cl.step.{epic,story,issue,sub_issue}` | one-hot step indicator |
| 5 | `cl.has_action` | at least one lexicon action surface matched |
| 6 | `cl.has_object` | at least one lexicon object surface matched |
| 7–8 | `cl.action_count`, `cl.object_count` | capped canonical action/object count (0–3) |
| 9 | `cl.action_obj` | both action and object present |
| 10–11 | `cl.len_short`, `cl.len_long` | clause length < 8 or > 40 characters |
| 12–13 | `cl.first`, `cl.last` | first/last description clause position |
| 14 | `cl.bullet` | clause came from a bullet line |
| 15 | `cl.relpos` | relative position in description (0–1000) |
| 16 | `cl.summary_cue` | background/overview/constraint discourse cue (prefix or unambiguous substring) |
| 17 | `pr.bias` | pair head bias |
| 18–21 | `pr.step.{epic,story,issue,sub_issue}` | one-hot step indicator |
| 22–23 | `pr.ngram_jaccard`, `pr.ngram_overlap` | character-bigram Jaccard and overlap ratio |
| 24–25 | `pr.action_jaccard`, `pr.object_jaccard` | lexicon action/object set Jaccard |
| 26–27 | `pr.action_shared`, `pr.object_shared` | share at least one canonical action/object |
| 28–29 | `pr.action_count`, `pr.object_count` | capped shared action/object count (0–2) |
| 30–31 | `pr.both_no_action`, `pr.both_no_object` | neither clause has a lexicon action/object |
| 32–34 | `pr.same_para`, `pr.adjacent`, `pr.pos_dist` | same paragraph, adjacent position, normalized distance |
| 35–36 | `pr.bullet_both`, `pr.len_ratio` | both bullets, shorter/longer length ratio |

Lexicons (`spec/lexicons.json`, version 1) are hand-written generic Chinese
action/object surface lists: 119 action canonical ids (222 surfaces) and
205 object canonical ids (245 surfaces). Matching is greedy longest-surface
over NFKC-normalized text and is deterministic.

## Decision procedure

For each parent:

1. Split `description` into clauses with deterministic boundary rules
   (`split_features.split_description_clauses`). Empty clause list means
   refusal.
2. Score every clause with the clause head; clauses below
   `clause_threshold` are background/constraint and skipped.
3. Greedily cluster remaining target clauses: a clause joins the cluster
   with the highest pair score to any member when that score is at least
   `pair_threshold`; otherwise it starts a new cluster.
4. Collapse clusters with identical normalized titles; the representative
   clause of each cluster is its highest-scoring member.
5. Extract title spans from representative clauses (contiguous substrings,
   at most 30 runes; leading list markers and lead-in verbs stripped).
6. Assign each acceptance criterion to the cluster whose member has the
   highest pair score with that criterion.

For `issue`, all clusters of a parent merge into exactly one item: title is
the parent title (or best clause title span), description joins clause
texts with `；`, and criteria are deduplicated. For other steps, one cluster
per parent is reserved first (highest confidence), then remaining budget
`remaining_quota - len(parents)` is allocated to extra clusters by
descending confidence with stable tie-breaks `(parent index, first clause
index)`. Items are emitted in parent order, then first-clause order.
`type` and `priority` are never inferred or emitted; fields contain only
`title`, optional `description`, optional `criteria`, plus the grouping
`reason`.

Refusal returns `b""` from `generate_bytes` when: step is unsupported, no
parents are supplied, `remaining_quota < len(parents)`, a parent has no
description clause, no clause of a parent reaches `clause_threshold`, or
clusters cannot be covered. No partial or fabricated output is returned.

## Training and thresholds

- Seed: `20261231`; ordering: corpus sorted by `id`, clauses in document
  order, full-batch gradient descent, no shuffling.
- Logistic regression per head on the train split; class-balanced weighted
  cross-entropy; L2 `0.05` on non-bias weights; learning rate `0.5`; `1200`
  iterations; features divided by `feature_scale=1000` in the logit and
  gradient; weights quantized to Q12 with round-half-away-from-zero.
- Threshold selection uses the dev split only: maximize integer F1, then
  accuracy, then higher threshold. Neither the original held-out split nor
  the independent unseen split is used to select thresholds.
- Selected thresholds: `clause_threshold = 2375546`,
  `pair_threshold = 2057079`.
- Dev metrics on the frozen artifact: clause head `total 87, tp 60, fp 0,
  fn 0, tn 27, F1 1.0, accuracy 1.0`; pair head `total 58, tp 23, fp 2,
  fn 0, tn 33, precision 0.92, recall 1.0, F1 0.958333, accuracy 0.965517`.

Artifacts written by training:

- `weights/weights.bin` — `SPLMOD01` header (magic, version 1, 37
  features, scales, two int32 thresholds) followed by 37 little-endian
  int32 weights; 172 bytes; sha256
  `2d53e5e25bfe2ad8b404964af0ae03107dff5c5134ca23be8bf0244eefe31b6f`.
- `weights/weights.inc` — C byte array of the same blob for embedding.
- `weights/weights.json` — JSON form with feature names and scales.
- `weights/manifest.json` — seed, ordering, hyperparameters, thresholds,
  dev metrics, corpus/lexicon hashes and reproduction commands.

## Original held-out evaluation (regression history)

Original held-out split: 4 unseen topics, 33 hand-authored samples (per
step 10 grouping + 1 refusal). Details of authoring and development
inspection are in `docs/corpus-and-annotations.md` and
`reports/heldout-report.md`. Because this split was inspected during the
earlier development diagnosis and informed training paraphrase templates
and the summary-cue feature, its report wording that the held-out split
"is never used for tuning" applies to threshold selection only; this set
is retained unchanged as regression evidence, not as an untouched blind
test.

| step | grouping passed | refusal passed | meets >= 9/10 grouping |
|---|---|---|---|
| epic | 4/10 | 1/1 | no |
| story | 5/10 | 1/1 | no |
| issue | 10/10 | 1/1 | yes |

Overall 22/33 passed. Only `issue` meets the "at least 9 of 10 unseen
synthetic examples per step match the pre-label grouping with no
fabrication and correct acceptance assignment" bar; `epic` and `story` do
not. Observed deviations are `grouping-mismatch` (11) and
`criteria-mismatch` (6). Failure pattern: clause target classification is
correct or nearly correct, but the pair head merges paraphrases sharing a
canonical action and object while splitting pairs whose wording uses an
action synonym or only loose lexical/object overlap; thresholds calibrated
on the templated dev distribution over-penalize such pairs on hand-written
text. Per-example pre-label vs model grouping, deviations and criteria
assignments are in `reports/heldout-report.md`; machine-readable results
are in `reports/eval_heldout.json`.

## Independent unseen held-out evaluation

After the model, features, thresholds and evaluation rules were frozen, a
new independent unseen set (`corpus/heldout_unseen.jsonl`, 33 samples on
topics `education`, `agriculture`, `energy`, `public_services`) was
hand-authored and its pre-annotations and summary were committed in
`33eade74c973f60f89c4e682460ad3f5b1e9d413` before any model output on it
was produced. The frozen evaluation code from `evaluate_split_model.py`
was reused unchanged; see `docs/unseen-heldout-preannotation.md` and
`reports/heldout-unseen-report.md`.

| step | grouping passed | refusal passed | fabricated failures | meets >= 9/10 grouping |
|---|---|---|---|---|
| epic | 3/10 | 1/1 | 0 | no |
| story | 1/10 | 1/1 | 0 | no |
| issue | 10/10 | 1/1 | 0 | yes |

Overall 17/33 passed. The answer to the "at least 9 of 10 per step match
the pre-label grouping with no fabrication" criterion is **not met** for
`epic` and `story`; it is met for `issue`. No fabricated clause text,
title or criterion was emitted and all 3 refusal samples passed. Grouping
failures are dominated by the pair head splitting same-target paraphrases
and occasionally merging different targets; criteria mismatches follow
those grouping errors, and the quota sample drops a target clause. The
model on the unseen set is weaker than on the original held-out set, so
the earlier 4/10 and 5/10 results should not be read as unseen
performance. No retraining, retuning, feature change or post-processing
was performed after viewing these results; proposed retraining directions
are recorded in `reports/heldout-unseen-report.md`. `issue` passes because
its contract always merges one item per parent, not because multi-target
discrimination succeeds there.

## Offline ablation (learned weights removed)

Ablations reuse the same held-out corpus, lexicons, feature code and
thresholds and only zero weight blocks at evaluation time:

| mode | epic | story | issue | total passed / total |
|---|---|---|---|---|
| none | 4/10 (+1 refusal) | 5/10 (+1 refusal) | 10/10 (+1 refusal) | 22/33 |
| zero-all | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 3/33 |
| zero-clause-head | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 3/33 |
| zero-pair-head | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 10/10 (+1 refusal) | 13/33 |

Original held-out ablation: removing all learned weights makes every
non-refusal sample refuse (zero clause score is below the positive
threshold), leaving only 3 refusal passes. Removing the clause head
collapses target selection; removing the pair head collapses all target
clauses into one cluster per parent, so single-target samples (including
all `issue` samples) still match while multi-target epic/story samples
fail. This is the offline evidence that the learned weights, not rules or
fixtures, drive the model's grouping behaviour; per-example ablation
records are in `reports/ablation.json`.

Independent unseen ablation:

| mode | epic | story | issue | total passed / total |
|---|---|---|---|---|
| none | 3/10 (+1 refusal) | 1/10 (+1 refusal) | 10/10 (+1 refusal) | 17/33 |
| zero-all | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 3/33 |
| zero-clause-head | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 3/33 |
| zero-pair-head | 0/10 (+1 refusal) | 0/10 (+1 refusal) | 10/10 (+1 refusal) | 13/33 |

On the unseen set, removing learned weights again collapses grouping to
refusals only (3/33), and removing the pair head leaves only merged
`issue` samples and refusals (13/33); per-example ablation records are in
`reports/ablation_unseen.json`.

## Limitations and retraining suggestions

- The model is not production qualified and does not meet the per-step
  9/10 bar for epic/story on either held-out set. Compiled wasm module
  build, double-build digest, real sandbox probe and 30 repeated
  executions are out of scope here.
- The original held-out split was inspected during development diagnosis
  and training templates were revised in response; its numbers are a
  frozen-artifact regression evaluation, not an untouched blind test. The
  independent unseen split is the untouched evaluation for this frozen
  artifact and it scores lower (epic 3/10, story 1/10, issue 10/10).
- The pair head depends on canonical lexicon overlap. Paraphrases that
  swap an action synonym or share only an object/topic word are the main
  error source.
- Suggested retraining: build a new development corpus with hand-authored
  paraphrase pairs and cross-topic wording; calibrate thresholds on that
  split; expand training paraphrase patterns with only action sharing,
  only object sharing, synonym swaps and cross-paragraph restatements;
  grow lexicon coverage for unseen domains; consider additional pair
  features for shared qualifiers/entities, clause-level context and
  criteria-to-clause overlap; increase corpus size while keeping
  topic-disjoint held-out topics. Any retrained model must be evaluated
  on a further unseen set, not on this one.
- `sub_issue` is in the feature one-hot table but has no corpus samples
  yet, so its behaviour is untuned and should not be treated as evaluated.

## Reproduction commands

```sh
python3 tools/split-model/train_split_model.py \
  --corpus tools/split-model/corpus --out tools/split-model/weights
python3 tools/split-model/evaluate_split_model.py \
  --corpus tools/split-model/corpus --weights tools/split-model/weights \
  --out tools/split-model/reports
python3 tools/split-model/evaluate_unseen.py \
  --corpus tools/split-model/corpus --weights tools/split-model/weights \
  --out tools/split-model/reports
```

All exit `0` on success. Re-running training reproduces the weights
sha256 above; re-running either evaluation reproduces byte-identical
report files (asserted by `tests/test_split_model_integration.py`).
