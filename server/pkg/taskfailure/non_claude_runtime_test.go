package taskfailure

import (
	"strings"
	"testing"
)

func TestClassifyCodexReconnectTimeoutAsProviderNetwork(t *testing.T) {
	t.Parallel()

	firstTurn := `codex no progress timeout after 1m0s: Codex kept reconnecting to the model service and made no progress (last reconnect: Reconnecting... waiting for network; Connection failed: error sending request; thread: thr-1; turn: turn-1)`
	semantic := `codex semantic inactivity timeout after 10m0s: Codex kept reconnecting to the model service without agent progress (last reconnect: Reconnecting... waiting for network; last activity: turn/start; thread: thr-1; turn: turn-1)`
	for _, input := range []string{firstTurn, semantic, strings.ToUpper(firstTurn)} {
		if got := Classify(input); got != ReasonAgentProviderNetwork {
			t.Errorf("Classify(%q) = %s, want %s", input, got, ReasonAgentProviderNetwork)
		}
		if !CodexReconnectTimeout(input) {
			t.Errorf("CodexReconnectTimeout(%q) = false, want true", input)
		}
	}
	if CodexReconnectTimeout("") || CodexReconnectTimeout("codex timed out after 30m0s") {
		t.Fatal("non-reconnect errors must not match the reconnect witness")
	}
}

func TestNormalizeDaemonReasonUpgradesCodexReconnectTimeout(t *testing.T) {
	t.Parallel()

	raw := `codex no progress timeout after 1m0s: Codex kept reconnecting to the model service and made no progress (last reconnect: Reconnecting... waiting for network; thread: thr-1; turn: turn-1)`
	for _, legacy := range []string{
		"codex_semantic_inactivity",
		string(ReasonWallClockExceeded),
		string(ReasonTimeout),
		string(ReasonAgentTimeout),
		string(ReasonAgentUnknown),
		string(ReasonAgentProcessFailure),
		"agent_error",
	} {
		if got := NormalizeDaemonReason(legacy, raw); got != ReasonAgentProviderNetwork {
			t.Errorf("NormalizeDaemonReason(%q, reconnect timeout) = %s, want %s", legacy, got, ReasonAgentProviderNetwork)
		}
	}
	// An unrelated timeout without the reconnect witness stays wall_clock.
	if got := NormalizeDaemonReason(string(ReasonWallClockExceeded), "codex timed out after 2h0m0s"); got != ReasonWallClockExceeded {
		t.Errorf("ordinary timeout normalized to %s, want %s", got, ReasonWallClockExceeded)
	}
	// A mixed error where the classifier finds auth must not be upgraded to
	// provider_network; NormalizeDaemonReason keeps the daemon's original bucket.
	if got := NormalizeDaemonReason(string(ReasonWallClockExceeded), raw+"\nHTTP 401 Unauthorized"); got == ReasonAgentProviderNetwork {
		t.Errorf("auth evidence in raw error must not be upgraded to provider_network, got %s", got)
	}
}

func TestClassifyDshProviderErrors(t *testing.T) {
	t.Parallel()

	network := []string{
		`TRANSPORT: Connection error.: read ECONNRESET`,
		`TRANSPORT: connect ETIMEDOUT 203.0.113.10:443`,
		`TRANSPORT: fetch failed`,
		`DSH_RUNTIME_ERROR: pi-ai provider "deepseek-ai" transport failed: socket hang up`,
		`TRANSPORT: Connection error.: read ECONNRESET; dsh stderr: retrying`,
	}
	for _, input := range network {
		if got := Classify(input); got != ReasonAgentProviderNetwork {
			t.Errorf("Classify(%q) = %s, want %s", input, got, ReasonAgentProviderNetwork)
		}
	}
	notNetwork := []string{
		`local tool output: TRANSPORT: Connection error`,
		`DSH_RUNTIME_ERROR: pi-ai provider "deepseek-ai" rate limit exceeded`,
		`DSH_RUNTIME_ERROR: internal error`,
		`TRANSPORT: invalid frame`,
	}
	for _, input := range notNetwork {
		if got := Classify(input); got == ReasonAgentProviderNetwork {
			t.Errorf("Classify(%q) = %s, must not be provider_network", input, got)
		}
	}

	const missingModel = `DSH_RUNTIME_ERROR: pi-ai provider "deepseek-ai" has no configured model "DeepSeek-V4.1-Flash-1214"`
	if got := Classify(missingModel); got != ReasonAgentMissingConfig {
		t.Fatalf("Classify(missing DSH model) = %s, want %s", got, ReasonAgentMissingConfig)
	}
}

func TestNormalizeDaemonReasonUpgradesDshErrors(t *testing.T) {
	t.Parallel()

	const transport = `TRANSPORT: Connection error.: read ECONNRESET`
	for _, legacy := range []string{
		string(ReasonAgentUnknown),
		string(ReasonAgentProcessFailure),
		string(ReasonWallClockExceeded),
		string(ReasonTimeout),
		string(ReasonAgentTimeout),
		"agent_error",
	} {
		if got := NormalizeDaemonReason(legacy, transport); got != ReasonAgentProviderNetwork {
			t.Errorf("NormalizeDaemonReason(%q, DSH transport) = %s, want %s", legacy, got, ReasonAgentProviderNetwork)
		}
	}
	const missingModel = `DSH_RUNTIME_ERROR: pi-ai provider "deepseek-ai" has no configured model "DeepSeek-V4.1-Flash-1214"`
	for _, legacy := range []string{
		string(ReasonAgentUnknown),
		string(ReasonAgentProcessFailure),
		string(ReasonWallClockExceeded),
		"agent_error",
	} {
		if got := NormalizeDaemonReason(legacy, missingModel); got != ReasonAgentMissingConfig {
			t.Errorf("NormalizeDaemonReason(%q, missing DSH model) = %s, want %s", legacy, got, ReasonAgentMissingConfig)
		}
	}
	// DSH runtime non-transport errors are not upgraded to provider_network or
	// missing_config by the narrow legacy upgrades.
	if got := NormalizeDaemonReason(string(ReasonAgentUnknown), `DSH_RUNTIME_ERROR: internal error`); got == ReasonAgentProviderNetwork || got == ReasonAgentMissingConfig {
		t.Errorf("DSH internal error normalized to %s, must stay non-transport", got)
	}
}
