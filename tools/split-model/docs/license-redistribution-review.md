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
| Python runtime (training, evaluation, tests) | CPython 3.9+ standard library locally; pinned CPython 3.11.2 in the build image | PSF License applies to the runtime; no third-party Python packages vendored or required |
| Model inference (`split_features.py`, `split_model.py`) | Python standard library only | Project license; no external code |
| Restricted module port (`wasm/model.c`, `wasm_core.h`, `wasm_features.h`, `wasm/gen_wasm_data.py`, `wasm/build_wasm.py`, `wasm/generated_data.h`) | Freestanding C11/wasm32 with `-nostdlib -ffreestanding`, zero wasm imports and no start section; compiled artifact at `wasm/dist/sha256/c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44/model.wasm` | Project license (repository `LICENSE`, the Multica License); no third-party runtime libraries are linked into the wasm |
| Build toolchain (build time only, not redistributed) | Pinned image `split-model-build@sha256:bdb34514bac00f8a7e40fc3ae1a73de554abd9f52480225e9d8fd874bb8e4a84` (linux/arm64): base `golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34`; Debian clang 14.0.6 / LLD 14.0.6 (Apache-2.0 WITH LLVM-exception) and Python 3.11.2 (PSF-2.0) | Toolchain packages stay in the build image and are not linked into or redistributed with the wasm; full package inventory is in `wasm/release/build-1.json` and the SBOM |
| Embedded Unicode lookup tables | NFKC/ccc/composition and whitespace tables generated at build time by `wasm/gen_wasm_data.py` from Python 3.11.2 `unicodedata` (Unicode 14.0.0) | Derived data only; CPython/PSF and Unicode data terms are recorded in the SBOM; no Python runtime is linked |
| Lexicons | `spec/lexicons.json`, hand-written | Project license |
| Corpus and reports | Generated/hand-authored in this directory, including `reports/wasm/` | Project license |
| SBOM and release metadata | `wasm/release/sbom.cyclonedx.json`, `wasm/release/release-manifest.json`, `wasm/release/build-{1,2}.json`, `wasm/release/ablations/*.json` | Project license |
| CI tooling | Repository standard, no new dependencies | Existing repository setup |

No third-party code, fonts, datasets, model weights or documentation text
were copied or vendored.

## 4. Redistribution review form

| check | result | notes |
|---|---|---|
| Source identified and documented? | Yes | Section 1; all files reproducible from scripts. |
| License of source clear? | Yes | Original work under the repository license; no external source. |
| Third-party attribution required? | No third-party code is linked into the artifact | Build-time toolchain and derived Unicode table provenance are recorded in the SBOM; no third-party code, data or weights are vendored into this directory. |
| Copyleft or share-alike obligations triggered? | No | No third-party code/data. |
| Personal data / PII / secrets present? | No | Synthetic generic Chinese business phrases only; scanned by construction and tests. |
| Unpublished business details, pricing, customers, internal hosts? | No | Generic domains (todos, orders, devices, appointments, etc.). |
| Model weights derived from licensed source? | No | Trained only from the synthetic corpus above. |
| Redistribution permitted in this repository and downstream copies under the repository license? | Yes | Project code and the published wasm artifact are under the repository Multica License (`LICENSE`, Apache-2.0 Part II subject to Part I conditions). Build image/toolchain packages are not redistributed with the artifact. Engineering assessment; not legal advice. |
| Stop-and-report condition triggered? | No | Source, ownership and dependencies are all clear. |
| Reviewer | Authoring engineer (engineering self-review) | Legal review not requested because no third-party material exists. |
| Date | 2026-12-31 | — |

## 5. Artifacts covered

- `corpus/*.jsonl`, `corpus/authoring_train.py`,
  `corpus/authoring_heldout.py`, `corpus/authoring_unseen.py`,
  `corpus/corpus_common.py`
- `spec/lexicons.json`
- `split_features.py`, `split_model.py`, `train_split_model.py`,
  `evaluate_split_model.py`, `evaluate_unseen.py`, `evaluate_wasm.py`
- `weights/weights.bin`, `weights/weights.inc`, `weights/weights.json`,
  `weights/manifest.json`
- `reports/heldout-report.md`, `reports/eval_heldout.json`,
  `reports/ablation.json`, `reports/heldout-unseen-report.md`,
  `reports/eval_unseen.json`, `reports/ablation_unseen.json`,
  `reports/wasm/wasm-eval.json`, `reports/wasm/wasm-eval.md`
- `wasm/model.c`, `wasm/wasm_core.h`, `wasm/wasm_features.h`,
  `wasm/generated_data.h`, `wasm/gen_wasm_data.py`, `wasm/build_wasm.py`,
  `wasm/Dockerfile.build`
- `wasm/dist/sha256/c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44/model.wasm`
- `wasm/release/release-manifest.json`, `wasm/release/build-1.json`,
  `wasm/release/build-2.json`, `wasm/release/ablations/*.json`,
  `wasm/release/sbom.cyclonedx.json`, `wasm/release/review-checklist.md`
- `docs/` (including `docs/unseen-heldout-preannotation.md`), `tests/`,
  `README.md`
- `server/internal/daemon/restricted_split_wasm_measure_test.go` (opt-in
  measurement harness; no production behavior change)

If future work adds external data, pretrained weights, third-party lexicons,
or changes the build toolchain or embedded Unicode data source, this form
must be updated and the source/license reviewed before committing those
additions.
