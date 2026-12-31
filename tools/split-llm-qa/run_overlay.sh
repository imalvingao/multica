#!/usr/bin/env bash
# Run the QA-owned independent split-LLM harness against internal/splitllm
# without editing product code. Requires Go on PATH (or GO_BIN).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
qa_dir="${repo_root}/tools/split-llm-qa"
server_dir="${repo_root}/server"
go_bin="${GO_BIN:-go}"

overlay_file="${qa_dir}/.qa_bq_overlay.json"
cleanup() { rm -f "${overlay_file}"; }
trap cleanup EXIT

python3 - "${server_dir}/internal/splitllm/qa_bq_overlay_test.go" "${qa_dir}/qa_bq_overlay_test.go" "${overlay_file}" <<'PY'
import json, sys
virtual, real, out = sys.argv[1], sys.argv[2], sys.argv[3]
with open(out, "w", encoding="utf-8") as fh:
    json.dump({"Replace": {virtual: real}}, fh)
PY

pattern="${1:-TestQABQ}"
shift || true
cd "${server_dir}"
export QA_SPLIT_LLM_QA_DIR="${QA_SPLIT_LLM_QA_DIR:-${qa_dir}}"
set +e
"${go_bin}" test -overlay "${overlay_file}" ./internal/splitllm -run "${pattern}" -count=1 -v "$@"
status=$?
set -e
exit "${status}"
