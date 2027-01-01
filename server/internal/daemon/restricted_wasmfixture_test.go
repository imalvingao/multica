package daemon

// wasmTestImport describes one entry of a test module's import section.
type wasmTestImport struct {
	module string
	name   string
	// kind is the wasm external kind: 0 function, 1 table, 2 memory, 3 global.
	kind    byte
	typeIdx byte
}

// wasmTestModule builds the tiny import-free modules used by the restricted
// runner tests. Test fixtures are encoded inline so no prebuilt artifact can
// accidentally ship in the production registry or module tree.
type wasmTestModule struct {
	imports                  []wasmTestImport
	allocType                byte
	generateType             byte
	omitMemoryExport         bool
	omitAllocExport          bool
	omitGenerateExport       bool
	allocOOB                 bool
	generateTrap             bool
	generateLoop             bool
	assertFreshMemory        bool
	mutateInput              bool
	outputJSON               string
	outAddr                  uint32
	outLenOverride           uint32
	outLenOverrideSet        bool
	minPages                 uint32
	extraStartSection        bool
	extraUnknownSectionBytes bool
}

func wasmULEB(v uint64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			return out
		}
	}
}

func wasmSLEB(v int64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		sign := b&0x40 != 0
		if (v == 0 && !sign) || (v == -1 && sign) {
			out = append(out, b)
			return out
		}
		b |= 0x80
		out = append(out, b)
	}
}

func wasmSection(id byte, payload []byte) []byte {
	out := []byte{id}
	out = append(out, wasmULEB(uint64(len(payload)))...)
	return append(out, payload...)
}

func wasmVector(items ...[]byte) []byte {
	out := wasmULEB(uint64(len(items)))
	for _, item := range items {
		out = append(out, item...)
	}
	return out
}

func wasmName(s string) []byte {
	out := wasmULEB(uint64(len(s)))
	return append(out, []byte(s)...)
}

func wasmFuncType(params, results []byte) []byte {
	out := []byte{0x60}
	out = append(out, wasmULEB(uint64(len(params)))...)
	out = append(out, params...)
	out = append(out, wasmULEB(uint64(len(results)))...)
	return append(out, results...)
}

func (m wasmTestModule) build() []byte {
	const (
		valI32 = 0x7f
		valI64 = 0x7e
	)
	// Type 0: alloc(i32)->i32. Type 1: generate(i32,i32)->i64.
	// Types 2-4 are deliberately mismatched ABI shapes for negative tests.
	types := wasmVector(
		wasmFuncType([]byte{valI32}, []byte{valI32}),
		wasmFuncType([]byte{valI32, valI32}, []byte{valI64}),
		wasmFuncType(nil, []byte{valI32}),
		wasmFuncType([]byte{valI32}, nil),
		wasmFuncType([]byte{valI32, valI32}, []byte{valI32}),
	)

	importFuncs := 0
	importMemory := false
	for _, imp := range m.imports {
		switch imp.kind {
		case 0:
			importFuncs++
		case 2:
			importMemory = true
		}
	}
	var out []byte
	out = append(out, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	out = append(out, wasmSection(1, types)...)
	if len(m.imports) > 0 {
		entries := make([][]byte, 0, len(m.imports))
		for _, imp := range m.imports {
			entry := append(wasmName(imp.module), wasmName(imp.name)...)
			entry = append(entry, imp.kind)
			switch imp.kind {
			case 0:
				entry = append(entry, imp.typeIdx)
			case 2:
				entry = append(entry, 0x00, 0x01) // limits: min 1 page, no max
			}
			entries = append(entries, entry)
		}
		out = append(out, wasmSection(2, wasmVector(entries...))...)
	}

	generateType := m.generateType
	if generateType == 0 {
		generateType = 1
	}
	out = append(out, wasmSection(3, wasmVector([]byte{m.allocType}, []byte{generateType}))...)

	minPages := m.minPages
	if minPages == 0 {
		minPages = 1
	}
	if !importMemory {
		mem := append([]byte{0x01}, 0x00)
		mem = append(mem, wasmULEB(uint64(minPages))...)
		out = append(out, wasmSection(5, mem)...)
	}

	// One mutable i32 global, the bump allocator cursor starting at 4096.
	global := append([]byte{0x01, valI32, 0x01, 0x41}, wasmSLEB(4096)...)
	global = append(global, 0x0b)
	out = append(out, wasmSection(6, global)...)

	funcBase := importFuncs
	var exports [][]byte
	if !m.omitMemoryExport && !importMemory {
		exports = append(exports, append(wasmName("memory"), 0x02, 0x00))
	}
	if !m.omitAllocExport {
		exports = append(exports, append(wasmName("alloc"), 0x00, byte(funcBase)))
	}
	if !m.omitGenerateExport {
		exports = append(exports, append(wasmName("generate"), 0x00, byte(funcBase+1)))
	}
	out = append(out, wasmSection(7, wasmVector(exports...))...)

	if m.extraStartSection {
		out = append(out, wasmSection(8, []byte{0x00})...)
	}

	var allocBody []byte
	switch {
	case m.allocType == 2 || m.allocType == 4:
		allocBody = []byte{0x00, 0x41, 0x00, 0x0b}
	case m.allocType == 3:
		allocBody = []byte{0x00, 0x0b}
	case m.allocOOB:
		allocBody = []byte{0x00, 0x41}
		allocBody = append(allocBody, wasmSLEB(2000000)...)
		allocBody = append(allocBody, 0x0b)
	default:
		// locals: one i32 (slot 1); saves old cursor, advances it by len,
		// returns the old cursor.
		allocBody = []byte{0x01, 0x01, valI32}
		allocBody = append(allocBody,
			0x23, 0x00, // global.get 0
			0x21, 0x01, // local.set 1
			0x23, 0x00, // global.get 0
			0x20, 0x00, // local.get 0 (len)
			0x6a,       // i32.add
			0x24, 0x00, // global.set 0
			0x20, 0x01, // local.get 1
			0x0b,
		)
	}

	outAddr := m.outAddr
	if outAddr == 0 {
		outAddr = 1024
	}
	outLen := uint32(len(m.outputJSON))
	if m.outLenOverrideSet {
		outLen = m.outLenOverride
	}
	packed := uint64(outAddr)<<32 | uint64(outLen)

	var genBody []byte
	genBody = append(genBody, 0x00) // no locals
	switch {
	case generateType != 1:
		genBody = append(genBody, 0x41, 0x00, 0x0b)
	case m.generateTrap:
		genBody = append(genBody, 0x00, 0x0b)
	case m.generateLoop:
		genBody = append(genBody, 0x03, 0x40, 0x0c, 0x00, 0x0b, 0x00, 0x0b)
	default:
		if m.assertFreshMemory {
			// Trap if the marker at 2048 was already set by a previous run;
			// otherwise set it to prove this is a brand-new instance.
			genBody = append(genBody, 0x41)
			genBody = append(genBody, wasmSLEB(2048)...)
			genBody = append(genBody, 0x2d, 0x00, 0x00, 0x45, 0x45, 0x04, 0x40, 0x00, 0x0b)
			genBody = append(genBody, 0x41)
			genBody = append(genBody, wasmSLEB(2048)...)
			genBody = append(genBody, 0x41, 0x01, 0x3a, 0x00, 0x00)
		}
		if m.mutateInput {
			// Overwrite the first byte of the module's private input copy.
			genBody = append(genBody, 0x20, 0x00, 0x41, 0x58, 0x3a, 0x00, 0x00)
		}
		genBody = append(genBody, 0x42)
		genBody = append(genBody, wasmSLEB(int64(packed))...)
		genBody = append(genBody, 0x0b)
	}

	bodies := make([][]byte, 0, 2)
	for _, body := range [][]byte{allocBody, genBody} {
		encoded := append(wasmULEB(uint64(len(body))), body...)
		bodies = append(bodies, encoded)
	}
	out = append(out, wasmSection(10, wasmVector(bodies...))...)

	if len(m.outputJSON) > 0 {
		seg := []byte{0x00, 0x41}
		seg = append(seg, wasmSLEB(1024)...)
		seg = append(seg, 0x0b)
		seg = append(seg, wasmName(m.outputJSON)...)
		out = append(out, wasmSection(11, wasmVector(seg))...)
	}
	if m.extraUnknownSectionBytes {
		out = append(out, 0xff, 0x01, 0x00)
	}
	return out
}
