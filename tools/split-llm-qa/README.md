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
  provider-misbehavior rejection, and the gated real-API 30-case runner.
- `run_overlay.sh` — overlay builder and `go test` launcher.

## Run

```sh
tools/split-llm-qa/run_overlay.sh TestQABQ
```

Real-API execution is gated: without all of `QA_SPLIT_LLM_API_KEY`,
`QA_SPLIT_LLM_BASE_URL`, `QA_SPLIT_LLM_MODEL` and `QA_SPLIT_LLM_TEMPLATE_FILE`
the real runner skips and logs `QA_BQ_REAL_API_STATUS=blocked`. Never substitute
the capture transport for a real-API quality result. Optional
`QA_SPLIT_LLM_OUT` writes JSON results for review; never write credentials to it.
