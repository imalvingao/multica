# Split-model restricted wasm32 module execution report

This report records the real daemon sandbox probe and execution
measurements for the compiled freestanding `split.v1` module M on the
independent unseen held-out corpus (`corpus/heldout_unseen.jsonl`, 33
synthetic samples: 30 grouping + 3 refusal). Module outputs were captured
through the opted-in Go measurement test using the production registry
loader, `inspectRestrictedWASM`, `probeRestrictedModuleBytes` and
`executeRestrictedModule`, then compared with the frozen pre-label rules
in `evaluate_split_model.py` unchanged.

## Module and sandbox probe

- artifact: `tools/split-model/wasm/dist/sha256/c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44/model.wasm`
- sha256: `c1da0ec8b17aebe3234e78791155469c0b4b76526f87d7f8904b22fb350a9e44` (149820 bytes)
- imports: `0`; start section: `False`; probe ok: `True`; probe elapsed: `14.624 ms`
- registry memory limit: `16777216` bytes; timeout: `2000` ms; fresh runtime and instance per call (measurement mirrors `executeRestrictedModule`)
- probe checks: zero imports, no start section, exported `memory`,
  `alloc` i32->i32, `generate` (i32,i32)->i64, fresh-instance `alloc(0)`
  and `alloc(1)` in-bounds.

## Execution measurements

- cases executed: `33` (grouping `30`, refusal `3`)
- max elapsed per attempt: `12.573 ms`; max generate call: `0.924 ms`
- max peak linear memory: `262144` bytes (`256` KiB); output max: `1195` bytes
- all calls ok: `True`; all inputs unchanged: `True`
- timing budget: `2000` ms; memory cap: `16777216` bytes

## Structure, parent coverage and acceptance result

- strict split.v1 structure and production-path validation on all 30
  non-empty outputs: `True`
- all non-empty outputs matched `executeRestrictedModule`: `True`
- parent coverage all grouped samples: `True`
- all inputs unchanged after generate: `True`
- fabricated (title/description/criteria) failures total: `0`

| step | grouping samples | full passed (grouping+criteria+quota) | grouping-only passed | refusal passed | fabricated | meets >=9/10 grouping |
|---|---|---|---|---|---|---|
| epic | 10 | 3 | 3 | 1/1 | 0 | no |
| story | 10 | 1 | 2 | 1/1 | 0 | no |
| issue | 10 | 10 | 10 | 1/1 | 0 | yes |

Refusal-sample production behavior: the module returns an empty payload
for all 3 refusal samples (matching the 409a reference convention).
`executeRestrictedModule` itself accepts `outLen == 0` as an empty byte
slice, but its caller in `restricted_exec.go` then runs
`validateRestrictedOutput`, which rejects the empty output as invalid
split.v1 (`AGENT_INVALID_OUTPUT` / `invalid_output`). This is an integration
mismatch recorded explicitly, not hidden:

- `epic-u09` (epic): output_bytes=0, production_error=``, validate_error=`restricted output violates split.v1`
- `issue-u11` (issue): output_bytes=0, production_error=``, validate_error=`restricted output violates split.v1`
- `story-u05` (story): output_bytes=0, production_error=``, validate_error=`restricted output violates split.v1`

## Per-example deviations and execution metrics

| id | step | result | failures | elapsed ms | generate ms | peak KiB | out bytes |
|---|---|---|---|---|---|---|---|
| epic-u01 | epic | PASS | none | 12.573 | 0.674 | 192.0 | 487 |
| epic-u02 | epic | FAIL | grouping-mismatch:$source:expected=[(0, 1), (2, 3)]:got=[(0,), (1,), (2, 3)]; criteria-mismatch:$source | 11.204 | 0.704 | 192.0 | 916 |
| epic-u03 | epic | FAIL | grouping-mismatch:$source:expected=[(1, 2), (4, 5)]:got=[(1,), (2,), (4,), (5,)]; criteria-mismatch:$source | 11.677 | 0.898 | 256.0 | 1019 |
| epic-u04 | epic | FAIL | grouping-mismatch:$source:expected=[(0, 4), (1, 3)]:got=[(0,), (1,), (3,), (4,)]; criteria-mismatch:$source | 11.486 | 0.718 | 192.0 | 968 |
| epic-u05 | epic | FAIL | grouping-mismatch:$source:expected=[(1, 2, 3)]:got=[(1,), (2,), (3,)]; criteria-mismatch:$source | 12.059 | 0.673 | 192.0 | 818 |
| epic-u06 | epic | PASS | none | 10.896 | 0.486 | 192.0 | 436 |
| epic-u07 | epic | FAIL | grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0,), (1,), (2, 3)]; criteria-mismatch:$source | 11.587 | 0.661 | 192.0 | 856 |
| epic-u08 | epic | FAIL | grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0, 2), (1,), (3,)]; criteria-mismatch:$source | 11.245 | 0.616 | 192.0 | 844 |
| epic-u09 | epic | PASS | none (expected refusal, empty output) | 10.645 | 0.122 | 192.0 | 0 |
| epic-u10 | epic | PASS | none | 10.408 | 0.351 | 192.0 | 423 |
| epic-u11 | epic | FAIL | grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0,), (1,), (2,), (3,)]; criteria-mismatch:$source | 11.340 | 0.616 | 192.0 | 950 |
| issue-u01 | issue | PASS | none | 10.768 | 0.467 | 192.0 | 426 |
| issue-u02 | issue | PASS | none | 11.137 | 0.443 | 192.0 | 384 |
| issue-u03 | issue | PASS | none | 10.900 | 0.435 | 192.0 | 442 |
| issue-u04 | issue | PASS | none | 10.892 | 0.422 | 192.0 | 427 |
| issue-u05 | issue | PASS | none | 10.457 | 0.348 | 192.0 | 363 |
| issue-u06 | issue | PASS | none | 10.990 | 0.565 | 192.0 | 686 |
| issue-u07 | issue | PASS | none | 10.743 | 0.462 | 192.0 | 375 |
| issue-u08 | issue | PASS | none | 11.006 | 0.543 | 192.0 | 439 |
| issue-u09 | issue | PASS | none | 10.813 | 0.336 | 192.0 | 375 |
| issue-u10 | issue | PASS | none | 11.077 | 0.558 | 192.0 | 680 |
| issue-u11 | issue | PASS | none (expected refusal, empty output) | 10.604 | 0.105 | 192.0 | 0 |
| story-u01 | story | FAIL | grouping-mismatch:ep1:expected=[(1, 2)]:got=[(1,), (2,)] | 11.146 | 0.397 | 192.0 | 498 |
| story-u02 | story | FAIL | grouping-mismatch:ep1:expected=[(0, 1), (2, 3)]:got=[(0,), (1,), (2,), (3,)]; criteria-mismatch:ep1 | 10.999 | 0.582 | 192.0 | 923 |
| story-u03 | story | FAIL | grouping-mismatch:ep1:expected=[(1, 2), (4, 5)]:got=[(1, 2), (4,), (5,)] | 11.056 | 0.714 | 192.0 | 851 |
| story-u04 | story | FAIL | grouping-mismatch:ep1:expected=[(0, 3), (1, 4), (2, 5)]:got=[(0,), (1, 2, 5), (3,), (4,)]; criteria-mismatch:ep1 | 11.355 | 0.924 | 256.0 | 1145 |
| story-u05 | story | PASS | none (expected refusal, empty output) | 10.557 | 0.117 | 192.0 | 0 |
| story-u06 | story | FAIL | grouping-mismatch:ep1:expected=[(0, 1, 2)]:got=[(1, 2)]; criteria-mismatch:ep1; quota-target-missing:ep1:t1 | 10.897 | 0.478 | 192.0 | 329 |
| story-u07 | story | FAIL | grouping-mismatch:ep1:expected=[(0, 1)]:got=[(0,), (1,)]; criteria-mismatch:ep1; grouping-mismatch:ep2:expected=[(0, 1), (2,)]:got=[(0,), (1,), (2,)]; criteria-mismatch:ep2 | 11.352 | 0.816 | 256.0 | 1195 |
| story-u08 | story | FAIL | grouping-mismatch:ep1:expected=[(1, 3)]:got=[(1,), (3,)]; criteria-mismatch:ep1 | 10.825 | 0.497 | 192.0 | 504 |
| story-u09 | story | PASS | none | 11.373 | 0.347 | 192.0 | 393 |
| story-u10 | story | FAIL | criteria-mismatch:ep1 | 11.068 | 0.586 | 192.0 | 712 |
| story-u11 | story | FAIL | grouping-mismatch:ep1:expected=[(0, 2), (1, 3)]:got=[(0, 1, 2, 3)]; criteria-mismatch:ep1 | 11.159 | 0.546 | 192.0 | 518 |

Detailed expected vs predicted groups for every sample are in
`wasm-eval.json` (`production.per_example[].parents`).

## Target-change check

For each step, one parent's title/description was replaced with a
different target from another unseen sample of the same step; the module
must not return a fixed or input-independent result.

| step | base sample | replacement target | output changed | validate error |
|---|---|---|---|---|
| epic | epic-u01 | epic-u02 | yes | none |
| story | story-u01 | story-u02 | yes | none |
| issue | issue-u01 | issue-u02 | yes | none |

## Offline ablation (learned weights removed)

The same corpus, lexicons, feature code, thresholds, ABI and
measurement harness were used; only the learned weight vector in the
generated header was zeroed with `gen_wasm_data.py --zero-mode`.

| mode | wasm sha256 (prefix) | epic passed | story passed | issue passed | total grouping passed | refusal passed | fabricated |
|---|---|---|---|---|---|---|---|
| zero-all | `f2db5d7ea9607129` | 0/10 | 0/10 | 0/10 | 0/30 | 3/3 | 0 |
| zero-clause-head | `423b3943432dc4ad` | 0/10 | 0/10 | 0/10 | 0/30 | 3/3 | 0 |
| zero-pair-head | `45f9269736e9467c` | 0/10 | 0/10 | 10/10 | 10/30 | 3/3 | 0 |

Ablation interpretation: `model contributes to grouping; modes below production: zero-all, zero-clause-head, zero-pair-head`. Production grouping passed `14/30`

## Explicit limitations and acceptance statement

- Corpus is fully synthetic and self-authored; the unseen set has only 10
  grouping samples per step (plus 1 refusal sample per step). Results are
  internal minimum-threshold evidence, not an accuracy guarantee or
  production-quality conclusion. Weights are not independently verified
  for production use; no production release/merge authorization is implied.
- `epic` and `story` grouping results do not reach the >=9/10 per-step
  pre-label grouping bar (see table above). C1 quality acceptance is
  therefore NOT met; qualified delivery stops here and this report states
  the failure instead of relaxing isolation or fabricating outputs.
- `issue` 10/10 reflects the contract that always merges each parent into
  one item; it does not demonstrate multi-target discrimination.
- Empty refusal outputs are correct for the 409a reference contract but are
  rejected by the server `validateRestrictedOutput` step in
  `restricted_exec.go` after `executeRestrictedModule` returns (3/3 refusal
  samples). That server/module contract gap must be resolved by the owning
  follow-up integration task before any production use.
- Target-change check covers one replacement per step, not a statistical
  sensitivity study; offline ablation covers the three modes designed in
  409a and does not represent retraining or deployment.
- Timings and peak memory are from one local macOS arm64 run of the
  wazero sandbox; they vary by machine/load and are not a latency SLA.

## Verdict

- Build/probe/execution isolation and limits: PASS on this run.
- Structure, parent coverage, input immutability, no fabrication: PASS.
- Target-change sensitivity and learned-weight ablation contribution: PASS.
- Per-step >=9/10 grouping quality: FAIL for epic/story; overall C1
  acceptance NOT met. Not production qualified.
