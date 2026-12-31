# Restricted wasm32 module review checklist

Engineering self-review record for the split-model restricted module M
(`split.v1`). This checklist is evidence for independent review; it is not
an approval or a production qualification decision.

## 1. Fixed basis and scope

- [x] Requirement basis: REQ-MUL-002 v1.0; architecture ARC-MUL-372
      v1.0-RC1+D1+D6 / platform history 3 (fixed reference; later D7 is not
      part of this delivery).
- [x] Fixed baseline: `imalvingao/multica` PR #50 branch
      `agent/mini/3b69735f6115` @ `3c4a9b501e54d29ac047e28b3f9735351ba5c961`.
- [x] Input 409a frozen corpus, weights and reports are unmodified from
      remote SHA `2c971512dbbc32099fe89e2d7bd5a1aa76cb3306`.
- [x] Build and measurement source commit:
      `75e2136719c289fba825fe7fb9caa94365f5c9e0`.
- [ ] Independent rebuild/replay by the architecture owner and coordinator
      verification are still required (not claimed here).

## 2. Artifact and ABI

- [x] Artifact path:
      `tools/split-model/wasm/dist/sha256/c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44/model.wasm`.
- [x] SHA-256:
      `c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44`;
      149,820 bytes; matches `release-manifest.json` and both build
      manifests.
- [x] Freestanding wasm32, zero imports, no start section; exports only
      `memory`, `alloc` (i32->i32) and `generate` (i32,i32)->i64.
- [x] Input envelope is `{step,input}` with a `SplitLayerInput`; output is
      a strict single `split.v1` object (only title, description,
      criteria, type, priority) with a 1 MiB cap on non-empty outputs.
- [x] Fresh wazero runtime and module instance per call; input bytes are
      written once and never mutated (`all_inputs_unchanged=true`).
- [x] Host copy is read-only (0444) and the path is content-addressed;
      consumers must pin both absolute path and SHA-256. Any rebuild gets
      a new SHA-256 directory.

## 3. Reproducible offline build

- [x] Pinned build image digest:
      `sha256:bdb34514bac00f8a7e40fc3ae1a73de554abd9f52480225e9d8fd874bb8e4a84`
      (`split-model-build@sha256:bdb...`, linux/arm64; base
      `golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34`).
- [x] Compile flags fixed in `build_wasm.py` (freestanding, `-nostdlib`,
      `-O2`, no builtins/stack protector, `--no-entry`, exports `alloc`/
      `generate`, strip, 64 KiB stack).
- [x] Dependency inventory captured by `build-1.json`/`build-2.json`
      (`build_image.packages`, clang 14.0.6, LLD 14.0.6, Python 3.11.2,
      Unicode 14.0.0); `Dockerfile.build` pins base digest and apt versions.
- [x] Corpus and weight SHA-256s recorded in the build manifests; clean
      builds delete and regenerate corpus, weights and header and verify
      byte identity with the committed files.
- [x] Two independent `--network none` builds from `git archive
      75e2136719c289fba825fe7fb9caa94365f5c9e0 tools/split-model` both
      produced the same WASM SHA-256 and byte-identical build manifests
      (`741c701552cb6c78e25f910c0ca1137dbe52fae1484b8994a909d764c4b61a2f`).
- [x] Offline ablation manifests (`zero-all`, `zero-clause-head`,
      `zero-pair-head`) were built the same way from the same source
      commit and pinned image; only the zero-mode changed.

## 4. Measurement and acceptance honesty

- [x] Real probe through the daemon registry loader and
      `probeRestrictedModuleBytes` (2 s budget): `probe_ok=true`, imports 0,
      no start section, `alloc(0)` and `alloc(1)` in bounds.
- [x] 33 unseen cases measured through the daemon sandbox (30 grouping +
      3 refusal); all calls ok within 2 s; max elapsed 12.6 ms, max
      generate 0.9 ms, max peak memory 256 KiB.
- [x] Strict split.v1 structure, parent coverage, input immutability and
      zero fabricated fields hold on all 30 grouping outputs.
- [ ] C1 per-step >=9/10 grouping: **FAIL**. `epic` 3/10 grouping-only
      (3/10 full), `story` 2/10 grouping-only (1/10 full), `issue` 10/10
      (always-merge contract). Reported honestly; no isolation relaxation,
      deterministic fixture or fixed return was substituted.
- [x] Target-change check for epic/story/issue: output changed in all 3
      cases; no validate errors.
- [x] Learned-weight ablation: zero-all 0/30, zero-clause-head 0/30,
      zero-pair-head 10/30 grouping passed versus production 14/30 full
      (15/30 grouping-only), so learned weights contribute to grouping.
- [x] Refusal samples: module returns empty bytes (409a convention) but
      server-side `validateRestrictedOutput` in `restricted_exec.go`
      rejects empty output as invalid split.v1; recorded as an unresolved
      integration contract gap.
- [x] Limitations disclosed: synthetic self-authored corpus, 10 examples
      per step, no verified production weights or accuracy guarantee, not
      production qualified, no merge/deploy authorization.

## 5. Distribution, SBOM, license and hygiene

- [x] `release-manifest.json` records artifact path/digest, source commit,
      build image digest, dual-build receipts, inputs, license, SBOM,
      checklist, evaluation summary and pinning guidance.
- [x] CycloneDX 1.5 SBOM at `wasm/release/sbom.cyclonedx.json` lists
      project source inputs, embedded Unicode data and build-toolchain
      components; zero third-party runtime libraries are linked.
- [x] License/redistribution review updated in
      `docs/license-redistribution-review.md`; artifact is under the
      repository Multica License.
- [x] No absolute local host paths, secrets, production data or
      unpublished business details in committed artifacts/reports; public
      repository writing rules followed.
- [ ] Reviewer confirmation and any legal review beyond engineering
      self-review are not claimed.
