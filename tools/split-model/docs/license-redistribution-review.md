# Training source, labeling authorization and redistribution review

This is the provenance and redistribution review form for everything under
`tools/split-model/` (corpus, lexicons, scripts, weights, reports, tests).
It was completed by the authoring engineer as an engineering self-review.
No third-party material is involved; no separate permission or license
review beyond the repository's own license is required.

## 1. Training source

| item | value |
|---|---|
| Data origin | Fully synthetic, self-authored for this repository |
| Authoring method | `corpus/authoring_train.py` generates train/dev from deterministic templates with seed `20261231`; `corpus/authoring_heldout.py` contains hand-authored original held-out samples; `corpus/authoring_unseen.py` contains independently hand-authored unseen held-out samples frozen after the model |
| External data used | None (no third-party corpus, web scrape, customer data, production data, model output or purchased dataset) |
| External models used | None (logistic regression trained from scratch in Python) |
| Personal or sensitive data | None; all names/topics are generic business scenarios |
| Lexicons | `spec/lexicons.json` v1, hand-written generic Chinese action/object words (119 action ids, 205 object ids) |
| Labels | Pre-authored in the corpus DSL: clause boundaries from rendering rules, target labels, same-target pairs, criteria assignment, quota expectations, refusal expectations; independent of model scores; unseen set pre-annotations and summary were committed before evaluation in `33eade74c973f60f89c4e682460ad3f5b1e9d413` |

Assessment: source is clear and self-contained. No ambiguity requiring a
stop-and-report escalation.

## 2. Labeling authorization

| item | value |
|---|---|
| Who authored labels | The engineering author of this change |
| Basis of authorization | Original work created for this repository; no third-party annotator or licensed annotation service used |
| Label schema | Documented in `docs/corpus-and-annotations.md` |
| Label ownership | Same as the repository's license for this directory |
| Review status | Internal engineering review and tests; product/architecture acceptance is tracked separately |

Assessment: labels were created by the code author from original
templates and hand-written examples. No external labeling rights are
implicated.

## 3. Dependencies and licenses

| component | version / source | license / obligations |
|---|---|---|
| Python runtime (training, evaluation, tests) | CPython 3.9+ standard library only | PSF License applies to the runtime; no third-party packages vendored or required |
| Model inference (`split_features.py`, `split_model.py`) | Python standard library only | Project license; no external code |
| Planned restricted module port | Freestanding C/wasm, not part of this change | Follow-up work must use only project-owned code and toolchain headers; no third-party libraries are required by the design |
| Lexicons | `spec/lexicons.json`, hand-written | Project license |
| Corpus and reports | Generated/hand-authored in this directory | Project license |
| CI tooling | Repository standard, no new dependencies | Existing repository setup |

No third-party code, fonts, datasets, model weights or documentation text
were copied or vendored.

## 4. Redistribution review form

| check | result | notes |
|---|---|---|
| Source identified and documented? | Yes | Section 1; all files reproducible from scripts. |
| License of source clear? | Yes | Original work under the repository license; no external source. |
| Third-party attribution required? | No | No third-party content. |
| Copyleft or share-alike obligations triggered? | No | No third-party code/data. |
| Personal data / PII / secrets present? | No | Synthetic generic Chinese business phrases only; scanned by construction and tests. |
| Unpublished business details, pricing, customers, internal hosts? | No | Generic domains (todos, orders, devices, appointments, etc.). |
| Model weights derived from licensed source? | No | Trained only from the synthetic corpus above. |
| Redistribution permitted in this repository and downstream copies under the repository license? | Yes | Engineering assessment; not legal advice. |
| Stop-and-report condition triggered? | No | Source, ownership and dependencies are all clear. |
| Reviewer | Authoring engineer (engineering self-review) | Legal review not requested because no third-party material exists. |
| Date | 2026-12-31 | — |

## 5. Artifacts covered

- `corpus/*.jsonl`, `corpus/authoring_train.py`,
  `corpus/authoring_heldout.py`, `corpus/authoring_unseen.py`,
  `corpus/corpus_common.py`
- `spec/lexicons.json`
- `split_features.py`, `split_model.py`, `train_split_model.py`,
  `evaluate_split_model.py`, `evaluate_unseen.py`
- `weights/weights.bin`, `weights/weights.inc`, `weights/weights.json`,
  `weights/manifest.json`
- `reports/heldout-report.md`, `reports/eval_heldout.json`,
  `reports/ablation.json`, `reports/heldout-unseen-report.md`,
  `reports/eval_unseen.json`, `reports/ablation_unseen.json`
- `docs/` (including `docs/unseen-heldout-preannotation.md`), `tests/`,
  `README.md`

If future work adds external data, pretrained weights or third-party
lexicons, this form must be updated and the source/license reviewed before
committing those additions.
