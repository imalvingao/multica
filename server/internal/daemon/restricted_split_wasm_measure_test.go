package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
)

// restrictedSplitWASMMeasureConfig points the opt-in split restricted module
// measurement test at a verified registry and a JSONL case file. The test is
// skipped unless SPLIT_MODEL_WASM_MEASURE_CONFIG names a readable config file.
type restrictedSplitWASMMeasureConfig struct {
	RegistryPath string `json:"registry_path"`
	CasesPath    string `json:"cases_path"`
	OutPath      string `json:"out_path"`
}

type restrictedSplitWASMMeasureCase struct {
	ID    string          `json:"id"`
	Step  string          `json:"step"`
	Input json.RawMessage `json:"input"`
}

type restrictedSplitWASMMeasureResult struct {
	ID               string `json:"id"`
	Step             string `json:"step"`
	OK               bool   `json:"ok"`
	Error            string `json:"error,omitempty"`
	OutputBase64     string `json:"output_base64"`
	OutputBytes      int    `json:"output_bytes"`
	Refused          bool   `json:"refused"`
	ElapsedNS        int64  `json:"elapsed_ns"`
	GenerateNS       int64  `json:"generate_ns"`
	PeakMemoryBytes  uint32 `json:"peak_memory_bytes"`
	MemoryLimitBytes uint64 `json:"memory_limit_bytes"`
	InputUnchanged   bool   `json:"input_unchanged"`
	ProductionMatch  bool   `json:"production_match"`
	ProductionError  string `json:"production_error,omitempty"`
	ValidateError    string `json:"validate_error,omitempty"`
}

type restrictedSplitWASMMeasureReport struct {
	RegistryUsable      bool   `json:"registry_usable"`
	RegistryPath        string `json:"registry_path"`
	RegistryFingerprint string `json:"registry_fingerprint"`
	Generation          string `json:"generation"`
	ModuleID            string `json:"module_id"`
	ModuleDigest        string `json:"module_digest"`
	ModulePath          string `json:"module_path"`
	ModuleBytes         int    `json:"module_bytes"`
	Imports             int    `json:"imports"`
	HasStart            bool   `json:"has_start"`
	ProbeOK             bool   `json:"probe_ok"`
	ProbeError          string `json:"probe_error,omitempty"`
	ProbeElapsedNS      int64  `json:"probe_elapsed_ns"`
	MemoryLimitBytes    uint64 `json:"memory_limit_bytes"`
	TimeoutMS           int64  `json:"timeout_ms"`
	MaxMemoryBytes      int64  `json:"max_memory_bytes"`
	CaseCount           int    `json:"case_count"`
	CasesPath           string `json:"cases_path"`
	OutPath             string `json:"out_path"`
	TotalElapsedNS      int64  `json:"total_elapsed_ns"`
	MaxAttemptElapsed   int64  `json:"max_attempt_elapsed_ns"`
	MaxPeakMemory       uint32 `json:"max_peak_memory_bytes"`
}

// measureRestrictedSplitAttempt mirrors executeRestrictedModule while
// exposing the linear-memory peak and call timing. It still creates a brand
// new runtime and module instance per attempt.
func measureRestrictedSplitAttempt(ctx context.Context, mod restrictedVerifiedModule, envelope []byte) (out []byte, elapsedNS, generateNS int64, peakMemory uint32, inputUnchanged bool, err error) {
	start := time.Now()
	runCtx, cancel := context.WithTimeoutCause(ctx, mod.Spec.timeout(), errRestrictedTimeout)
	defer cancel()

	rt := wazero.NewRuntimeWithConfig(runCtx, wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(mod.Spec.memoryPages()))
	defer rt.Close(context.Background())

	compiled, cerr := rt.CompileModule(runCtx, mod.Binary)
	if cerr != nil {
		_, err = restrictedSandboxFailure(runCtx, cerr)
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, 0, 0, false, err
	}
	instance, ierr := rt.InstantiateModule(runCtx, compiled, wazero.NewModuleConfig().
		WithName("restricted-measure").
		WithStartFunctions())
	if ierr != nil {
		_, err = restrictedSandboxFailure(runCtx, ierr)
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, 0, 0, false, err
	}
	defer instance.Close(context.Background())

	mem := instance.ExportedMemory("memory")
	alloc := instance.ExportedFunction("alloc")
	generate := instance.ExportedFunction("generate")
	if mem == nil || alloc == nil || generate == nil {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, 0, 0, false, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	peak := mem.Size()
	if len(envelope) == 0 || uint64(len(envelope)) > restrictedMaxModuleCallArgs {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, 0, peak, false, &restrictedSandboxError{Category: restrictedReasonContext}
	}
	allocRes, aerr := alloc.Call(runCtx, uint64(len(envelope)))
	if aerr != nil {
		_, err = restrictedSandboxFailure(runCtx, aerr)
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, 0, peak, false, err
	}
	if len(allocRes) != 1 {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, 0, peak, false, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	ptr := uint32(allocRes[0])
	if uint64(ptr)+uint64(len(envelope)) > uint64(mem.Size()) {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, 0, peak, false, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	if !mem.Write(ptr, envelope) {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, 0, peak, false, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	original := append([]byte(nil), envelope...)
	if sz := mem.Size(); sz > peak {
		peak = sz
	}
	genStart := time.Now()
	genRes, gerr := generate.Call(runCtx, uint64(ptr), uint64(len(envelope)))
	generateNS = time.Since(genStart).Nanoseconds()
	if gerr != nil {
		_, err = restrictedSandboxFailure(runCtx, gerr)
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, generateNS, peak, false, err
	}
	if sz := mem.Size(); sz > peak {
		peak = sz
	}
	if len(genRes) != 1 {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, generateNS, peak, false, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	view, ok := mem.Read(ptr, uint32(len(envelope)))
	inputUnchanged = ok && bytes.Equal(view, original)
	ret := genRes[0]
	outAddr := uint32(ret >> 32)
	outLen := uint32(ret & 0xffffffff)
	if uint64(outAddr)+uint64(outLen) > uint64(mem.Size()) {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, generateNS, peak, inputUnchanged, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	if outLen > restrictedMaxOutputBytes {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, generateNS, peak, inputUnchanged, &restrictedSandboxError{Category: restrictedReasonInvalidOutput}
	}
	if outLen == 0 {
		elapsedNS = time.Since(start).Nanoseconds()
		return []byte{}, elapsedNS, generateNS, peak, inputUnchanged, nil
	}
	outView, ok := mem.Read(outAddr, outLen)
	if !ok {
		elapsedNS = time.Since(start).Nanoseconds()
		return nil, elapsedNS, generateNS, peak, inputUnchanged, &restrictedSandboxError{Category: restrictedReasonTrap}
	}
	out = append([]byte(nil), outView...)
	elapsedNS = time.Since(start).Nanoseconds()
	return out, elapsedNS, generateNS, peak, inputUnchanged, nil
}

func TestRestrictedSplitWASMMeasure(t *testing.T) {
	configPath := os.Getenv("SPLIT_MODEL_WASM_MEASURE_CONFIG")
	if configPath == "" {
		t.Skip("SPLIT_MODEL_WASM_MEASURE_CONFIG is not set")
	}
	rawConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg restrictedSplitWASMMeasureConfig
	if err := json.Unmarshal(rawConfig, &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	snap := loadRestrictedRegistrySnapshot(cfg.RegistryPath)
	report := restrictedSplitWASMMeasureReport{
		RegistryUsable:      snap.Usable,
		RegistryPath:        cfg.RegistryPath,
		RegistryFingerprint: snap.Fingerprint,
		Generation:          snap.Generation,
		CasesPath:           cfg.CasesPath,
		OutPath:             cfg.OutPath,
	}
	if !snap.Usable || len(snap.Modules) != 1 {
		t.Fatalf("registry snapshot usable=%v modules=%d path=%s", snap.Usable, len(snap.Modules), cfg.RegistryPath)
	}
	mod := snap.Modules[0]
	imports, hasStart, inspectErr := inspectRestrictedWASM(mod.Binary)
	report.Imports = imports
	report.HasStart = hasStart
	report.ModuleID = mod.Spec.ID
	report.ModuleDigest = mod.Digest
	report.ModulePath = mod.Spec.Path
	report.ModuleBytes = len(mod.Binary)
	report.MemoryLimitBytes = uint64(mod.Spec.memoryPages()) * 65536
	report.TimeoutMS = mod.Spec.timeout().Milliseconds()
	report.MaxMemoryBytes = mod.Spec.MaxMemoryBytes
	if inspectErr != nil {
		t.Fatalf("inspect module: %v", inspectErr)
	}
	probeStart := time.Now()
	probeErr := probeRestrictedModuleBytes(mod.Spec, mod.Binary)
	report.ProbeElapsedNS = time.Since(probeStart).Nanoseconds()
	report.ProbeOK = probeErr == nil
	if probeErr == nil {
		report.ProbeError = ""
	} else {
		report.ProbeError = probeErr.Error()
	}
	if probeErr != nil {
		t.Fatalf("probe failed: %v", probeErr)
	}

	casesFile, err := os.Open(cfg.CasesPath)
	if err != nil {
		t.Fatalf("open cases: %v", err)
	}
	defer casesFile.Close()
	outFile, err := os.Create(cfg.OutPath)
	if err != nil {
		t.Fatalf("create output: %v", err)
	}
	defer outFile.Close()
	writer := bufio.NewWriter(outFile)
	defer writer.Flush()

	totalStart := time.Now()
	scanner := bufio.NewScanner(casesFile)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var c restrictedSplitWASMMeasureCase
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatalf("decode case: %v", err)
		}
		envelope, err := json.Marshal(restrictedModuleEnvelope{Step: c.Step, Input: c.Input})
		if err != nil {
			t.Fatalf("build envelope %s: %v", c.ID, err)
		}
		envCopy := append([]byte(nil), envelope...)
		ctx := context.Background()
		out, elapsedNS, generateNS, peak, inputUnchanged, merr := measureRestrictedSplitAttempt(ctx, mod, envelope)
		res := restrictedSplitWASMMeasureResult{
			ID:               c.ID,
			Step:             c.Step,
			OK:               merr == nil,
			OutputBase64:     base64.StdEncoding.EncodeToString(out),
			OutputBytes:      len(out),
			Refused:          merr == nil && len(out) == 0,
			ElapsedNS:        elapsedNS,
			GenerateNS:       generateNS,
			PeakMemoryBytes:  peak,
			MemoryLimitBytes: report.MemoryLimitBytes,
			InputUnchanged:   inputUnchanged && bytes.Equal(envelope, envCopy),
		}
		if merr != nil {
			res.Error = merr.Error()
		} else if verr := validateRestrictedOutput(out, c.Step); verr != nil {
			res.ValidateError = verr.Error()
		}
		prodOut, perr := executeRestrictedModule(ctx, mod, envelope)
		if perr != nil {
			res.ProductionError = perr.Error()
		} else {
			res.ProductionMatch = bytes.Equal(out, prodOut)
		}
		if res.ElapsedNS > report.MaxAttemptElapsed {
			report.MaxAttemptElapsed = res.ElapsedNS
		}
		if res.PeakMemoryBytes > report.MaxPeakMemory {
			report.MaxPeakMemory = res.PeakMemoryBytes
		}
		report.CaseCount++
		encoded, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("encode result %s: %v", c.ID, err)
		}
		if _, err := writer.Write(append(encoded, '\n')); err != nil {
			t.Fatalf("write result %s: %v", c.ID, err)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan cases: %v", err)
	}
	report.TotalElapsedNS = time.Since(totalStart).Nanoseconds()
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush results: %v", err)
	}
	reportPath := cfg.OutPath + ".summary.json"
	encodedReport, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("encode report: %v", err)
	}
	if err := os.WriteFile(reportPath, encodedReport, 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
}
