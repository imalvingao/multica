package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/tetratelabs/wazero"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

const (
	restrictedReasonUnavailable    = "restricted_unavailable"
	restrictedReasonContext        = "restricted_context"
	restrictedReasonTrap           = "restricted_trap"
	restrictedReasonInvalidOutput  = collabv1.SplitAttemptErrorInvalidOutput
	restrictedReasonTimeout        = collabv1.SplitAttemptErrorTimeout
	restrictedReasonCancelled      = "restricted_cancelled"
	restrictedReasonCallbackFailed = "callback_failed"

	restrictedMaxOutputBytes    = collabv1.SplitMaxPayloadBytes
	restrictedMaxEnvelopeBytes  = collabv1.SplitMaxPayloadBytes + 1024
	restrictedMaxModuleCallArgs = uint64(restrictedMaxEnvelopeBytes)
)

var (
	errRestrictedTimeout        = errors.New("restricted module layer timeout")
	errRestrictedCapabilityLost = errors.New("restricted capability lost")
	errRestrictedTaskCancelled  = errors.New("restricted task cancelled")
)

type restrictedModuleEnvelope struct {
	Step  string          `json:"step"`
	Input json.RawMessage `json:"input"`
}

// buildRestrictedEnvelope copies only the whitelisted step and input snapshot
// into the module payload. No runtime config, credentials, proxy, session or
// workdir data can reach the module.
func buildRestrictedEnvelope(rc restrictedContext) ([]byte, error) {
	input := rc.Input
	if len(bytes.TrimSpace(input)) == 0 {
		input = json.RawMessage("null")
	}
	env, err := json.Marshal(restrictedModuleEnvelope{
		Step:  rc.Context.Step,
		Input: append(json.RawMessage(nil), input...),
	})
	if err != nil {
		return nil, err
	}
	if len(env) > restrictedMaxEnvelopeBytes {
		return nil, errors.New("restricted envelope exceeds input limit")
	}
	return env, nil
}

// executeRestrictedModule instantiates a brand new runtime and module instance
// for this attempt, copies the envelope once into module memory, copies the
// returned output once, and destroys the instance before returning. Only the
// validated step+input envelope crosses the boundary.
func executeRestrictedModule(ctx context.Context, mod restrictedVerifiedModule, envelope []byte) ([]byte, error) {
	runCtx, cancel := context.WithTimeoutCause(ctx, mod.Spec.timeout(), errRestrictedTimeout)
	defer cancel()

	rt := wazero.NewRuntimeWithConfig(runCtx, wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(mod.Spec.memoryPages()))
	defer rt.Close(context.Background())

	compiled, err := rt.CompileModule(runCtx, mod.Binary)
	if err != nil {
		return restrictedSandboxFailure(runCtx, err)
	}
	instance, err := rt.InstantiateModule(runCtx, compiled, wazero.NewModuleConfig().
		WithName("restricted-attempt").
		WithStartFunctions())
	if err != nil {
		return restrictedSandboxFailure(runCtx, err)
	}
	defer instance.Close(context.Background())

	mem := instance.ExportedMemory("memory")
	if mem == nil {
		return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	alloc := instance.ExportedFunction("alloc")
	generate := instance.ExportedFunction("generate")
	if alloc == nil || generate == nil {
		return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	if len(envelope) == 0 || uint64(len(envelope)) > restrictedMaxModuleCallArgs {
		return nil, &restrictedSandboxError{Category: restrictedReasonContext}
	}
	allocRes, err := alloc.Call(runCtx, uint64(len(envelope)))
	if err != nil {
		return restrictedSandboxFailure(runCtx, err)
	}
	if len(allocRes) != 1 {
		return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	ptr := uint32(allocRes[0])
	if uint64(ptr)+uint64(len(envelope)) > uint64(mem.Size()) {
		return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	if !mem.Write(ptr, envelope) {
		return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	genRes, err := generate.Call(runCtx, uint64(ptr), uint64(len(envelope)))
	if err != nil {
		return restrictedSandboxFailure(runCtx, err)
	}
	if len(genRes) != 1 {
		return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	ret := genRes[0]
	outAddr := uint32(ret >> 32)
	outLen := uint32(ret & 0xffffffff)
	if uint64(outAddr)+uint64(outLen) > uint64(mem.Size()) {
		return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	if outLen > restrictedMaxOutputBytes {
		// An in-bounds payload exceeding the 1 MiB contract is an invalid
		// output, not a sandbox trap: it keeps AGENT_INVALID_OUTPUT and the
		// existing non-transient retry policy.
		return nil, &restrictedSandboxError{Category: restrictedReasonInvalidOutput}
	}
	if outLen == 0 {
		return []byte{}, nil
	}
	view, ok := mem.Read(outAddr, outLen)
	if !ok {
		return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	// Single copy: memory is invalidated when the instance closes below.
	out := append([]byte(nil), view...)
	return out, nil
}

type restrictedSandboxError struct {
	Category string
}

func (e *restrictedSandboxError) Error() string { return e.Category }

func restrictedSandboxFailure(ctx context.Context, err error) ([]byte, error) {
	if cause := context.Cause(ctx); cause != nil {
		if errors.Is(cause, errRestrictedTimeout) || errors.Is(cause, errRestrictedCapabilityLost) ||
			errors.Is(cause, errRestrictedTaskCancelled) || errors.Is(cause, context.Canceled) ||
			errors.Is(cause, context.DeadlineExceeded) {
			return nil, cause
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	_ = err
	return nil, &restrictedSandboxError{Category: restrictedReasonTrap}
}

// validateRestrictedOutput enforces the split.v1 single-object schema, step,
// items and the 1 MiB cap. Extra command/tool/confirm fields are rejected by
// the strict decoder.
func validateRestrictedOutput(output []byte, step string) error {
	if len(output) > restrictedMaxOutputBytes {
		return errors.New("restricted output exceeds 1 MiB")
	}
	out, derr := collabv1.DecodeSplitCandidateOutput(output)
	if derr != nil {
		return errors.New("restricted output violates split.v1")
	}
	if out.Step != step {
		return errors.New("restricted output step does not match the attempt step")
	}
	return nil
}
