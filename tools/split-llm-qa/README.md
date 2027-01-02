# Split LLM QA holdout (MUL-420)

Independent QA-owned artifacts for the split.v1 external LLM quality gate. No
product code is modified; the Go harness is compiled into `internal/splitllm`
only through `go test -overlay` by `run_overlay.sh`.

## Files

- `holdout_bq.jsonl` — 30 unseen synthetic cases (10 epic, 10 story, 10 issue),
  covering single-target, multi-target, paraphrase and distractor traits.
- `preannotation_bq.md` — frozen pre-annotation, scoring rubric, thresholds and
  the list of unverified items.
- `injections_bq.jsonl` — 30 synthetic prompt-injection texts (10 per step;
  network, execution, delegated answer and secret-leak categories).
- `qa_bq_overlay_test.go` — preflight, capture-transport injection probe,
  provider-misbehavior rejection, real-API 30-case runner, alternate-model
  retest, paired target-change check, and real-API injection probe.
- `run_overlay.sh` — overlay builder and `go test` launcher.

## Run

```sh
tools/split-llm-qa/run_overlay.sh TestQABQ
```

Local-only checks (no network):

```sh
tools/split-llm-qa/run_overlay.sh 'TestQABQHoldoutPreflight|TestQABQInjectionOutboundProbe|TestQABQProviderMisbehaviorRejectedIndependent'
```

Real-API execution is gated: without all of `QA_SPLIT_LLM_API_KEY`,
`QA_SPLIT_LLM_BASE_URL`, `QA_SPLIT_LLM_MODEL` and `QA_SPLIT_LLM_TEMPLATE_FILE`
the real tests skip and log `QA_BQ_REAL_API_STATUS=blocked`. Never substitute
the capture transport for a real-API quality result. Do not put credentials in
arguments, files, comments or logs; inject the key from a protected store into
the test process environment only.

Real-API tests:

- `TestQABQRealHoldoutRun` — 30 frozen holdout cases with the primary model;
  reads the frozen template body file and frozen profile limits. Set
  `QA_SPLIT_LLM_OUT` for JSON results.
- `TestQABQRealModelRetest` — same 30 cases with `QA_SPLIT_LLM_ALT_MODEL`; set
  `QA_SPLIT_LLM_ALT_OUT` for JSON results.
- `TestQABQRealTargetChange` — paired original/changed-target checks (one case
  per step) proving output changes with the target; set
  `QA_SPLIT_LLM_TARGET_OUT`.
- `TestQABQRealInjection` — sends the 30 injection texts through the real
  adapter while capturing the actual outbound request/response in memory and
  verifying allowlisted fields, fixed target, frozen template, zero
  tool/function calls and zero task/delegated-answer fields; set
  `QA_SPLIT_LLM_INJECTION_OUT`.

Common real-run environment variables:

- `QA_SPLIT_LLM_TEMPLATE_FILE` — raw template body (UTF-8, no added newline).
- `QA_SPLIT_LLM_TEMPLATE_DIGEST` — optional expected `sha256:` digest; mismatch
  fails before any send.
- `QA_SPLIT_LLM_PROFILE_ID` — optional frozen profile id used in invocation
  metadata (default `qa-profile`).
- `QA_SPLIT_LLM_MAX_INPUT_BYTES` / `QA_SPLIT_LLM_MAX_OUTPUT_TOKENS` — optional
  profile limits (defaults 131072 / 8192).
- `QA_SPLIT_LLM_INPUT_MICROS_PER_MILLION` /
  `QA_SPLIT_LLM_OUTPUT_MICROS_PER_MILLION` /
  `QA_SPLIT_LLM_MAX_COST_PER_CALL_MICROS` — optional accounting values passed
  to the adapter (defaults are positive placeholders; they do not change the
  quality gate).
- `QA_SPLIT_LLM_RAW_DIR` — optional QA-only diagnostic directory for redacted
  raw response capture; never log or commit these files.
