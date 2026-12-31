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
| `reports/wasm/` | Restricted wasm32 module probe, execution measurements, per-example deviations, target-change check and offline ablation report (`wasm-eval.json`, `wasm-eval.md`). |
| `evaluate_wasm.py` | Drives the opt-in daemon measurement harness, then evaluates raw wasm outputs with the frozen reference rules unchanged; supports target-change and ablation runs. |
| `wasm/model.c`, `wasm/wasm_core.h`, `wasm/wasm_features.h` | Freestanding C11 port of the frozen integer-only split model. |
| `wasm/gen_wasm_data.py` | Generates the C data header (Unicode NFKC tables, lexicon buckets, 37 weights/thresholds) and supports offline ablation zero-modes. |
| `wasm/build_wasm.py` | Clean offline build: regenerates corpus/weights/header, verifies committed digests, compiles wasm32 and writes a deterministic build manifest. |
| `wasm/Dockerfile.build` | Pinned linux/arm64 build image definition (base digest + apt package versions). |
| `wasm/generated_data.h` | Generated C data header committed for direct compilation and digest comparison. |
| `wasm/dist/sha256/c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44/model.wasm` | Published read-only content-addressed restricted module artifact (149,820 bytes). |
| `wasm/release/` | Release manifest, dual-build receipts, ablation manifests, CycloneDX SBOM and review checklist. |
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

## Restricted wasm32 module M

The frozen reference is also compiled as a freestanding wasm32 module under
`tools/split-model/wasm`. It imports nothing (no WASI, files, network,
clock or tools), has no start section, and exports only `memory`,
`alloc(len)->ptr` and `generate(ptr,len)->i64` (high 32 bits output address,
low 32 bits output length). Input is the UTF-8 JSON envelope `{step,input}`
where `input` is a `SplitLayerInput` (`schema`, `batch_id`, `step`,
`source`, `parents[].key` with authorized text, `constraints`,
`remaining_quota`). A non-empty output is a strict single `split.v1` object
carrying only `title`, `description`, `criteria`, `type`, `priority` and is
capped at 1 MiB. Refusal follows the 409a reference convention and returns
empty bytes; note that the current server `validateRestrictedOutput` step in
`restricted_exec.go` rejects empty output as invalid split.v1 (recorded as
an unresolved integration contract gap in the measurement report).

### Build and reproduce

The recorded build image is
`split-model-build@sha256:bdb34514bac00f8a7e40fc3ae1a73de554abd9f52480225e9d8fd874bb8e4a84`
(linux/arm64), built from `wasm/Dockerfile.build` whose base digest and apt
package versions are pinned. Both clean offline builds below were run with
`--network none` from a `git archive` of source commit
`75e2136719c289fba825fe7fb9caa94365f5c9e0`; they produced identical wasm
SHA-256 and byte-identical build manifests (`release/build-1.json`,
`release/build-2.json`).

```sh
OUT="$PWD/.split-wasm-out"
mkdir -p "$OUT"
docker run --rm --network none \
  --user "$(id -u):$(id -g)" \
  -v "$PWD:/src:ro" -v "$OUT:/out" \
  split-model-build@sha256:bdb34514bac00f8a7e40fc3ae1a73de554abd9f52480225e9d8fd874bb8e4a84 \
  python3 /src/tools/split-model/wasm/build_wasm.py \
    --repo-root /src --out-dir /out \
    --source-commit "$(git rev-parse HEAD)" \
    --image-digest sha256:bdb34514bac00f8a7e40fc3ae1a73de554abd9f52480225e9d8fd874bb8e4a84
```

Repeat with `--zero-mode zero-all`, `--zero-mode zero-clause-head` or
`--zero-mode zero-pair-head` to reproduce the three offline ablation
modules; only the generated weight vector changes. The manifest records
source commit, image digest, compiler versions, package inventory, compile
command/flags, input file and corpus/weights/lexicon/header SHA-256s, and
output wasm SHA-256.

### Distribution and digest pinning

- Published artifact (read-only copy, Git immutable content-addressed path):
  `wasm/dist/sha256/c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44/model.wasm`,
  SHA-256 `c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44`.
- `wasm/release/release-manifest.json` pins source commit, artifact digest,
  build image digest, dual-build receipts, corpus/weights/header hashes,
  license, SBOM, checklist and evaluation summary.
- Consumers copy the artifact to an absolute host path (or read it in place)
  and register the absolute `path` plus exact `sha256` in the restricted
  registry with `max_memory_bytes` and `timeout_ms`; the daemon verifies the
  file digest and probes exports/ABI before activation. Never overwrite a
  content-addressed path: any rebuild must use a new SHA-256 directory.
- `wasm/release/sbom.cyclonedx.json` is a CycloneDX 1.5 SBOM (project source
  inputs, embedded Unicode data, build-toolchain packages; zero third-party
  runtime libraries linked). `wasm/release/review-checklist.md` is the
  engineering self-review record.
- License: project artifact and sources under the repository Multica
  License (`LICENSE`, Apache-2.0 Part II subject to Part I additional
  conditions). Build-time clang/LLD/Python/base-image packages are not
  linked into or redistributed with the wasm; derived Unicode 14.0.0 NFKC
  tables are generated at build time from Python 3.11.2 `unicodedata`. See
  `docs/license-redistribution-review.md`.

### Measurement report

Run from the repository root with a Go toolchain available (the script
sets `SPLIT_MODEL_WASM_MEASURE_CONFIG` and invokes
`server/internal/daemon/restricted_split_wasm_measure_test.go`, which uses
the production registry loader, `inspectRestrictedWASM`,
`probeRestrictedModuleBytes` and `executeRestrictedModule` semantics):

```sh
python3 tools/split-model/evaluate_wasm.py \
  --wasm tools/split-model/wasm/dist/sha256/c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44/model.wasm \
  --out-dir tools/split-model/reports/wasm \
  --ablation zero-all=/path/to/zero-all/model.wasm \
  --ablation zero-clause-head=/path/to/zero-clause-head/model.wasm \
  --ablation zero-pair-head=/path/to/zero-pair-head/model.wasm
```

Measured result (one local macOS arm64 run; see
`reports/wasm/wasm-eval.md` for per-example deviations and metrics):

| check | result |
|---|---|
| probe (2 s budget, memory/alloc 0/1/generate signature) | PASS; imports 0, no start, probe ~14.6 ms |
| 33 unseen cases (30 grouping + 3 refusal) | all calls ok; max elapsed ~12.6 ms, max generate ~0.9 ms, max peak memory 256 KiB, max output 1,195 bytes |
| strict split.v1, parent coverage, input unchanged, fabrics | PASS on 30 grouping outputs; 0 fabricated; inputs unchanged |
| per-step grouping (full passed / grouping-only passed) | epic 3/10 / 3/10; story 1/10 / 2/10; issue 10/10 / 10/10 |
| target-change check (one replacement per step) | output changed for epic, story, issue |
| offline ablation grouping passed | zero-all 0/30, zero-clause-head 0/30, zero-pair-head 10/30; production 14/30 full (15/30 grouping-only) |
| refusal samples | 3/3 empty per 409a convention, but rejected by server `validateRestrictedOutput` (integration mismatch) |
| **C1 acceptance** | **NOT met** for epic/story >=9/10 grouping; not production qualified |

Limitations: the corpus is fully synthetic and self-authored, the unseen
set has only 10 grouping samples per step, weights are not independently
verified and there is no accuracy guarantee; D6 is an internal minimum
threshold only. No isolation was relaxed and no deterministic fixture or
fixed return was substituted. This is not a production-quality conclusion
or a merge/deploy authorization.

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
results and retraining suggestions.

The compiled restricted module, dual-build digest, sandbox probe and
30 + 3 execution measurements are recorded in `reports/wasm/` and
`wasm/release/`. The module meets the isolation/probe/measurement,
structure, parent-coverage, no-fabrication, target-change and ablation
evidence requirements, but the C1 per-step grouping bar still fails for
`epic` and `story`; the module is not production qualified, and no merge
or deploy authorization is implied.
