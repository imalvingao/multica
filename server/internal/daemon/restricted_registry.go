package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/util"
)

const (
	restrictedDefaultMaxMemoryBytes = 16 << 20
	restrictedMaxMemoryBytesLimit   = 512 << 20
	restrictedProbeTimeout          = 2 * time.Second
)

// restrictedModuleSpec is one admin-preset local inference module. Modules are
// bound to a runtime (provider plus optional profile/runtime id) and to the
// selected agent/model; tasks can never pick a path, model or download.
type restrictedModuleSpec struct {
	ID              string `json:"id"`
	RuntimeProvider string `json:"runtime_provider"`
	RuntimeID       string `json:"runtime_id,omitempty"`
	ProfileID       string `json:"profile_id,omitempty"`
	AgentID         string `json:"agent_id"`
	Model           string `json:"model"`
	Path            string `json:"path"`
	SHA256          string `json:"sha256"`
	MaxMemoryBytes  int64  `json:"max_memory_bytes"`
	TimeoutMS       int64  `json:"timeout_ms,omitempty"`
}

func (s restrictedModuleSpec) timeout() time.Duration {
	if s.TimeoutMS <= 0 {
		return collabv1.SplitLayerTimeout
	}
	d := time.Duration(s.TimeoutMS) * time.Millisecond
	if d > collabv1.SplitLayerTimeout {
		return collabv1.SplitLayerTimeout
	}
	return d
}

func (s restrictedModuleSpec) memoryPages() uint32 {
	bytesLimit := s.MaxMemoryBytes
	if bytesLimit <= 0 {
		bytesLimit = restrictedDefaultMaxMemoryBytes
	}
	pages := bytesLimit / 65536
	if pages < 1 {
		pages = 1
	}
	if maxPages := int64(restrictedMaxMemoryBytesLimit / 65536); pages > maxPages {
		pages = maxPages
	}
	return uint32(pages)
}

type restrictedRegistryConfig struct {
	Generation string                 `json:"generation"`
	Modules    []restrictedModuleSpec `json:"modules"`
}

type restrictedVerifiedModule struct {
	Spec   restrictedModuleSpec
	Binary []byte
	Digest string
}

type restrictedRegistrySnapshot struct {
	Usable      bool
	Generation  string
	Fingerprint string
	Modules     []restrictedVerifiedModule
	Path        string
}

func (s restrictedRegistrySnapshot) moduleFor(provider, profileID, runtimeID, agentID, model string) (restrictedVerifiedModule, bool) {
	if !s.Usable || s.Generation == "" {
		return restrictedVerifiedModule{}, false
	}
	var matches []restrictedVerifiedModule
	for _, m := range s.Modules {
		if m.Spec.RuntimeProvider != provider || m.Spec.ProfileID != profileID ||
			m.Spec.AgentID != agentID || m.Spec.Model != model {
			continue
		}
		if m.Spec.RuntimeID != "" && m.Spec.RuntimeID != runtimeID {
			continue
		}
		matches = append(matches, m)
	}
	// Ambiguous bindings fail closed: a task must map to exactly one fixed
	// admin-preset module.
	if len(matches) != 1 {
		return restrictedVerifiedModule{}, false
	}
	return matches[0], true
}

func (s restrictedRegistrySnapshot) runtimeEligible(provider, profileID, runtimeID string) bool {
	if !s.Usable || s.Generation == "" {
		return false
	}
	for _, m := range s.Modules {
		if m.Spec.RuntimeProvider != provider || m.Spec.ProfileID != profileID {
			continue
		}
		if m.Spec.RuntimeID != "" && runtimeID != "" && m.Spec.RuntimeID != runtimeID {
			continue
		}
		if m.Spec.RuntimeID != "" && runtimeID == "" {
			// A module pinned to an exact runtime id cannot be certified before
			// the server returns that runtime's id.
			continue
		}
		return true
	}
	return false
}

// loadRestrictedRegistrySnapshot reads and probes the admin-preset registry.
// Any parse, digest, import, memory-limit, export or ABI failure closes the
// capability for all runtimes (fail-closed).
func loadRestrictedRegistrySnapshot(path string) restrictedRegistrySnapshot {
	path = strings.TrimSpace(path)
	if path == "" {
		return restrictedRegistrySnapshot{Path: path}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return restrictedRegistrySnapshot{Path: path}
	}
	sum := sha256.Sum256(data)
	fingerprint := hex.EncodeToString(sum[:])
	var cfg restrictedRegistryConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return restrictedRegistrySnapshot{Path: path}
	}
	if _, err := dec.Token(); err != io.EOF {
		return restrictedRegistrySnapshot{Path: path}
	}
	if strings.TrimSpace(cfg.Generation) == "" {
		return restrictedRegistrySnapshot{Path: path}
	}
	snap := restrictedRegistrySnapshot{
		Usable:      true,
		Generation:  cfg.Generation,
		Fingerprint: fingerprint,
		Path:        path,
	}
	seenIDs := make(map[string]struct{}, len(cfg.Modules))
	for _, spec := range cfg.Modules {
		if err := validateRestrictedModuleSpec(spec); err != nil {
			snap.Usable = false
			snap.Modules = nil
			return snap
		}
		if _, dup := seenIDs[spec.ID]; dup {
			snap.Usable = false
			snap.Modules = nil
			return snap
		}
		seenIDs[spec.ID] = struct{}{}
		binaryBytes, err := os.ReadFile(spec.Path)
		if err != nil {
			continue
		}
		digest := sha256.Sum256(binaryBytes)
		if !strings.EqualFold(hex.EncodeToString(digest[:]), spec.SHA256) {
			continue
		}
		if err := probeRestrictedModuleBytes(spec, binaryBytes); err != nil {
			continue
		}
		snap.Modules = append(snap.Modules, restrictedVerifiedModule{
			Spec:   spec,
			Binary: binaryBytes,
			Digest: hex.EncodeToString(digest[:]),
		})
	}
	return snap
}

func validateRestrictedModuleSpec(spec restrictedModuleSpec) error {
	if strings.TrimSpace(spec.ID) == "" || strings.TrimSpace(spec.RuntimeProvider) == "" ||
		strings.TrimSpace(spec.AgentID) == "" || strings.TrimSpace(spec.Model) == "" ||
		strings.TrimSpace(spec.Path) == "" || strings.TrimSpace(spec.SHA256) == "" {
		return errors.New("restricted module spec is incomplete")
	}
	if _, err := util.ParseUUID(spec.AgentID); err != nil {
		return errors.New("restricted module agent id is invalid")
	}
	if spec.RuntimeID != "" {
		if _, err := util.ParseUUID(spec.RuntimeID); err != nil {
			return errors.New("restricted module runtime id is invalid")
		}
	}
	if spec.ProfileID != "" {
		if _, err := util.ParseUUID(spec.ProfileID); err != nil {
			return errors.New("restricted module profile id is invalid")
		}
	}
	if !filepath.IsAbs(spec.Path) {
		return errors.New("restricted module path must be absolute")
	}
	if len(spec.SHA256) != 64 {
		return errors.New("restricted module sha256 is invalid")
	}
	if _, err := hex.DecodeString(spec.SHA256); err != nil {
		return errors.New("restricted module sha256 is invalid")
	}
	if spec.MaxMemoryBytes < 65536 || spec.MaxMemoryBytes > restrictedMaxMemoryBytesLimit {
		return errors.New("restricted module memory limit is invalid")
	}
	if spec.TimeoutMS < 0 || time.Duration(spec.TimeoutMS)*time.Millisecond > collabv1.SplitLayerTimeout {
		return errors.New("restricted module timeout exceeds the 120s layer limit")
	}
	return nil
}

// probeRestrictedModuleBytes enforces the sandbox contract before a module can
// be advertised: no imports/start section, fixed exports with the exact ABI,
// bounded memory and a fresh-instance alloc self-check.
func probeRestrictedModuleBytes(spec restrictedModuleSpec, binaryBytes []byte) error {
	imports, hasStart, err := inspectRestrictedWASM(binaryBytes)
	if err != nil {
		return err
	}
	if imports != 0 || hasStart {
		return errors.New("restricted module must have zero imports and no start section")
	}
	ctx, cancel := context.WithTimeout(context.Background(), restrictedProbeTimeout)
	defer cancel()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(spec.memoryPages()))
	defer rt.Close(context.Background())
	compiled, err := rt.CompileModule(ctx, binaryBytes)
	if err != nil {
		return err
	}
	if len(compiled.ImportedFunctions()) != 0 || len(compiled.ImportedMemories()) != 0 {
		return errors.New("restricted module has imports")
	}
	if _, ok := compiled.ExportedMemories()["memory"]; !ok {
		return errors.New("restricted module does not export memory")
	}
	allocDef, ok := compiled.ExportedFunctions()["alloc"]
	if !ok || !matchRestrictedFunc(allocDef, []api.ValueType{api.ValueTypeI32}, []api.ValueType{api.ValueTypeI32}) {
		return errors.New("restricted module alloc ABI mismatch")
	}
	genDef, ok := compiled.ExportedFunctions()["generate"]
	if !ok || !matchRestrictedFunc(genDef, []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI64}) {
		return errors.New("restricted module generate ABI mismatch")
	}
	mod, err := rt.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().
		WithName("restricted-probe").
		WithStartFunctions())
	if err != nil {
		return err
	}
	defer mod.Close(context.Background())
	mem := mod.ExportedMemory("memory")
	if mem == nil || uint64(mem.Size()) > uint64(spec.memoryPages())*65536 {
		return errors.New("restricted module memory exceeds the configured limit")
	}
	alloc := mod.ExportedFunction("alloc")
	if alloc == nil {
		return errors.New("restricted module alloc is unavailable")
	}
	res, err := alloc.Call(ctx, 0)
	if err != nil || len(res) != 1 {
		return errors.New("restricted module alloc self-check failed")
	}
	ptr := uint32(res[0])
	if uint64(ptr) > uint64(mem.Size()) {
		return errors.New("restricted module alloc returned an out-of-bounds pointer")
	}
	res, err = alloc.Call(ctx, 1)
	if err != nil || len(res) != 1 {
		return errors.New("restricted module alloc self-check failed")
	}
	ptr = uint32(res[0])
	if uint64(ptr)+1 > uint64(mem.Size()) {
		return errors.New("restricted module alloc returned an out-of-bounds pointer")
	}
	return nil
}

func matchRestrictedFunc(def api.FunctionDefinition, params, results []api.ValueType) bool {
	gotParams := def.ParamTypes()
	gotResults := def.ResultTypes()
	if len(gotParams) != len(params) || len(gotResults) != len(results) {
		return false
	}
	for i := range params {
		if gotParams[i] != params[i] {
			return false
		}
	}
	for i := range results {
		if gotResults[i] != results[i] {
			return false
		}
	}
	return true
}

// inspectRestrictedWASM counts all import entries (functions, tables, memories
// and globals) and reports whether a start section is present. wazero's
// CompiledModule exposes only function/memory imports, so the raw import
// section is checked too to guarantee zero host imports of every kind.
func inspectRestrictedWASM(binaryBytes []byte) (int, bool, error) {
	if len(binaryBytes) < 8 || !bytes.Equal(binaryBytes[:4], []byte{0x00, 0x61, 0x73, 0x6d}) {
		return 0, false, errors.New("restricted module is not a wasm binary")
	}
	if !bytes.Equal(binaryBytes[4:8], []byte{0x01, 0x00, 0x00, 0x00}) {
		return 0, false, errors.New("restricted module wasm version is unsupported")
	}
	imports := 0
	hasStart := false
	pos := 8
	readU32 := func() (uint32, error) {
		v, n := binary.Uvarint(binaryBytes[pos:])
		if n <= 0 || n > 5 {
			return 0, errors.New("invalid wasm u32")
		}
		pos += n
		return uint32(v), nil
	}
	for pos < len(binaryBytes) {
		sectionID := binaryBytes[pos]
		pos++
		size, err := readU32()
		if err != nil {
			return 0, false, err
		}
		end := pos + int(size)
		if end < pos || end > len(binaryBytes) {
			return 0, false, errors.New("wasm section extends past binary")
		}
		section := binaryBytes[pos:end]
		if sectionID == 8 {
			hasStart = true
		}
		if sectionID == 2 {
			if err := parseRestrictedImportSection(section, &imports); err != nil {
				return 0, false, err
			}
		}
		pos = end
	}
	return imports, hasStart, nil
}

func parseRestrictedImportSection(section []byte, imports *int) error {
	pos := 0
	readU32 := func() (uint32, error) {
		if pos >= len(section) {
			return 0, errors.New("truncated wasm import section")
		}
		v, n := binary.Uvarint(section[pos:])
		if n <= 0 || n > 5 {
			return 0, errors.New("invalid wasm u32")
		}
		pos += n
		return uint32(v), nil
	}
	readName := func() error {
		l, err := readU32()
		if err != nil {
			return err
		}
		if uint64(pos)+uint64(l) > uint64(len(section)) {
			return errors.New("truncated wasm import name")
		}
		pos += int(l)
		return nil
	}
	skipLimits := func() error {
		flags, err := readU32()
		if err != nil {
			return err
		}
		if flags > 1 {
			return errors.New("unsupported wasm limits")
		}
		if _, err := readU32(); err != nil {
			return err
		}
		if flags == 1 {
			if _, err := readU32(); err != nil {
				return err
			}
		}
		return nil
	}
	count, err := readU32()
	if err != nil {
		return err
	}
	for i := uint32(0); i < count; i++ {
		if err := readName(); err != nil {
			return err
		}
		if err := readName(); err != nil {
			return err
		}
		if pos >= len(section) {
			return errors.New("truncated wasm import entry")
		}
		kind := section[pos]
		pos++
		switch kind {
		case 0: // function type index
			if _, err := readU32(); err != nil {
				return err
			}
		case 1: // table
			if pos >= len(section) {
				return errors.New("truncated wasm table import")
			}
			pos++
			if err := skipLimits(); err != nil {
				return err
			}
		case 2: // memory
			if err := skipLimits(); err != nil {
				return err
			}
		case 3: // global
			if pos+2 > len(section) {
				return errors.New("truncated wasm global import")
			}
			pos += 2
		default:
			return errors.New("unsupported wasm import kind")
		}
		*imports++
	}
	if pos != len(section) {
		return errors.New("trailing bytes in wasm import section")
	}
	return nil
}
