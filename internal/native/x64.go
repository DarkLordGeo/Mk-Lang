// Why: the pure-Go x86-64 dev backend emits machine code directly into memory
// without calling clang or an external assembler, so every instruction form it
// uses must have an exact, self-contained encoder.
//
// What: x86-64 general-purpose and XMM register constants, relocation types,
// code buffer x64Asm (prologue/epilogue, ALU, shifts, branches, calls, atomics,
// SSE2 scalar float ops, labels and stack probes), and COFF/ELF object builders'
// shared DataSym/FuncSym/ObjModule IR types (a FuncSym carries its line table).
//
// How: x64Asm appends Little-Endian x86-64 encodings to a byte slice, tracks
// internal label offsets for backpatching rel32 branches/jumps/RIP loads, and
// records external symbol relocations with format-neutral RelocKind tags.

package native

import "encoding/binary"

// Reg names an x86-64 general-purpose register (0..15) or invalid sentinel.
type Reg uint8

const (
	RAX Reg = 0
	RCX Reg = 1
	RDX Reg = 2
	RBX Reg = 3
	RSP Reg = 4
	RBP Reg = 5
	RSI Reg = 6
	RDI Reg = 7
	R8  Reg = 8
	R9  Reg = 9
	R10 Reg = 10
	R11 Reg = 11
	R12 Reg = 12
	R13 Reg = 13
	R14 Reg = 14
	R15 Reg = 15

	RegNone Reg = 255
)

// XMM names an x86-64 SIMD/floating-point register (0..15).
type XMM uint8

const (
	XMM0  XMM = 0
	XMM1  XMM = 1
	XMM2  XMM = 2
	XMM3  XMM = 3
	XMM4  XMM = 4
	XMM5  XMM = 5
	XMM6  XMM = 6
	XMM7  XMM = 7
	XMM8  XMM = 8
	XMM9  XMM = 9
	XMM10 XMM = 10
	XMM11 XMM = 11
	XMM12 XMM = 12
	XMM13 XMM = 13
	XMM14 XMM = 14
	XMM15 XMM = 15
)

// CC names an x86-64 condition code (low 4 bits of Jcc/SETcc/CMOVcc opcode).
type CC uint8

const (
	CCO  CC = 0x0
	CCNO CC = 0x1
	CCB  CC = 0x2 // below (unsigned <)
	CCAE CC = 0x3 // above or equal (unsigned >=)
	CCE  CC = 0x4 // equal
	CCNE CC = 0x5 // not equal
	CCBE CC = 0x6 // below or equal (unsigned <=)
	CCA  CC = 0x7 // above (unsigned >)
	CCS  CC = 0x8 // sign (negative)
	CCNS CC = 0x9 // not sign
	CCP  CC = 0xA // parity (NaN in ucomis*)
	CCNP CC = 0xB // no parity
	CCL  CC = 0xC // less (signed <)
	CCGE CC = 0xD // greater or equal (signed >=)
	CCLE CC = 0xE // less or equal (signed <=)
	CCG  CC = 0xF // greater (signed >)
)

// RelocKind tags a relocation inside code or static data.
type RelocKind uint8

const (
	RelocCall     RelocKind = iota // 32-bit PC-rel call target (COFF REL32, ELF PLT32)
	RelocPC32                      // 32-bit RIP-rel symbol reference (COFF REL32, ELF PC32)
	RelocGOTPCREL                  // 32-bit GOT slot load on ELF (ELF REX_GOTPCRELX; PC32 on COFF)
	RelocAbs64                     // 64-bit absolute pointer in data (COFF ADDR64, ELF R_X86_64_64)
)

// Reloc records one symbol relocation inside a section or function buffer.
type Reloc struct {
	Off    uint32
	Sym    string
	Kind   RelocKind
	Addend int64
}

// DataSym is one read-only, relocatable read-only, or writable static datum.
type DataSym struct {
	Name     string
	Bytes    []byte
	Relocs   []Reloc
	Align    uint32
	Writable bool
	Export   bool
	Hidden   bool
	Extern   bool // zero Bytes -> BSS/Zero-init only if !Extern; if Extern, declared undefined
	BSS      bool // zero-initialized data of Len = uint64(Align/Size) stored in BSSSize
	BSSSize  uint64
}

// FuncSym is one compiled x86-64 function and its optional FuncTable row metadata.
type FuncSym struct {
	Name      string
	Code      []byte
	Relocs    []Reloc
	Align     uint32
	Hidden    bool
	Export    bool
	Local     bool // a file-local symbol (a spawn thunk): STB_LOCAL, COFF static
	PrologLen uint8
	HasFrame  bool
	SiteSym   string // optional FuncTable site symbol name ("" => null site)
	RowKind   uint32
	RowSym    string     // symbol name for the private FuncRow descriptor
	Lines     *FuncLines // line table (lines.go), nil for code with no source
	Epilogues []Epilogue // each exit after its `leave` (epilogue.go)
}

// ObjModule collects all functions, static data, and external symbols of one pack.
type ObjModule struct {
	Unit    string // the pack's name: its first function's symbol
	Funcs   []*FuncSym
	Data    []*DataSym // emitted to rodata, data.rel.ro, data, or bss
	Externs map[string]bool
}

// Label is an internal branch/jump target within one function's x64Asm buffer.
type Label int

type labelFix struct {
	off  int
	lbl  Label
	disp int // additional addend (typically 0; RIP targets end at off+4)
}

// x64Asm encodes one function's x86-64 machine code with label backpatching.
type x64Asm struct {
	buf    []byte
	relocs []Reloc
	labels []int // -1 until bound
	fixes  []labelFix
	binds  int // labels bound so far: a join point ends what is known about registers
}

func newX64Asm() *x64Asm { return &x64Asm{} }

func (a *x64Asm) newLabel() Label {
	id := Label(len(a.labels))
	a.labels = append(a.labels, -1)
	return id
}

func (a *x64Asm) bind(l Label) {
	a.labels[l] = len(a.buf)
	a.binds++
}

func (a *x64Asm) off() int { return len(a.buf) }

func (a *x64Asm) bytes() ([]byte, []Reloc) {
	for _, fx := range a.fixes {
		tgt := a.labels[fx.lbl]
		if tgt < 0 {
			panic("native: unbound x64 label")
		}
		rel := int32(tgt - (fx.off + 4) + fx.disp)
		binary.LittleEndian.PutUint32(a.buf[fx.off:], uint32(rel))
	}
	return a.buf, a.relocs
}

func (a *x64Asm) u8(v byte)    { a.buf = append(a.buf, v) }
func (a *x64Asm) u32(v uint32) { a.buf = binary.LittleEndian.AppendUint32(a.buf, v) }
func (a *x64Asm) i32(v int32)  { a.u32(uint32(v)) }
func (a *x64Asm) u64(v uint64) { a.buf = binary.LittleEndian.AppendUint64(a.buf, v) }

func (a *x64Asm) rex(w, force bool, reg, idx, rm uint8) {
	var b byte = 0x40
	if w {
		b |= 0x08
	}
	if reg >= 8 {
		b |= 0x04
	}
	if idx < 16 && idx >= 8 {
		b |= 0x02
	}
	if rm >= 8 {
		b |= 0x01
	}
	if b != 0x40 || force {
		a.u8(b)
	}
}

func (a *x64Asm) modRM(reg, rm uint8) {
	a.u8(0xC0 | ((reg & 7) << 3) | (rm & 7))
}

func (a *x64Asm) modMem(reg uint8, base, idx Reg, scale uint8, disp int32) {
	hasIdx := idx != RegNone
	b := uint8(base)
	needSIB := hasIdx || (b&7) == 4
	mod := byte(0)
	switch {
	case disp == 0 && (b&7) != 5:
		mod = 0
	case disp >= -128 && disp <= 127:
		mod = 1
	default:
		mod = 2
	}
	rmField := b & 7
	if needSIB {
		rmField = 4
	}
	a.u8((mod << 6) | ((reg & 7) << 3) | rmField)
	if needSIB {
		idxBits := byte(4)
		if hasIdx {
			idxBits = byte(idx) & 7
		}
		scBits := byte(0)
		switch scale {
		case 2:
			scBits = 1
		case 4:
			scBits = 2
		case 8:
			scBits = 3
		}
		a.u8((scBits << 6) | (idxBits << 3) | (b & 7))
	}
	switch mod {
	case 1:
		a.u8(byte(int8(disp)))
	case 2:
		a.i32(disp)
	}
}

func (a *x64Asm) rexRegReg(w, forceByte bool, reg, rm Reg) {
	a.rex(w, forceByte, uint8(reg), 0, uint8(rm))
}

func (a *x64Asm) rexMem(w, forceByte bool, reg uint8, base, idx Reg) {
	ix := uint8(0)
	if idx != RegNone {
		ix = uint8(idx)
	}
	a.rex(w, forceByte, reg, ix, uint8(base))
}

func needByteREX(r Reg) bool { return r >= RSP && r <= RDI }

// Stack / basic instructions.
func (a *x64Asm) push(r Reg) {
	if r >= 8 {
		a.u8(0x41)
	}
	a.u8(0x50 + byte(r&7))
}

func (a *x64Asm) pop(r Reg) {
	if r >= 8 {
		a.u8(0x41)
	}
	a.u8(0x58 + byte(r&7))
}

func (a *x64Asm) ret()   { a.u8(0xC3) }
func (a *x64Asm) leave() { a.u8(0xC9) }
func (a *x64Asm) ud2()   { a.u8(0x0F); a.u8(0x0B) }
func (a *x64Asm) nop()   { a.u8(0x90) }
func (a *x64Asm) pause() { a.u8(0xF3); a.u8(0x90) }
func (a *x64Asm) repMovsb() {
	a.u8(0xF3)
	a.u8(0xA4)
}
func (a *x64Asm) repStosb() {
	a.u8(0xF3)
	a.u8(0xAA)
}
func (a *x64Asm) mfence() {
	a.u8(0x0F)
	a.u8(0xAE)
	a.u8(0xF0)
}
func (a *x64Asm) cqo() { a.u8(0x48); a.u8(0x99) }
func (a *x64Asm) cdq() { a.u8(0x99) }

// Moves: 64-bit and sized integer moves.
func (a *x64Asm) movRR(dst, src Reg) {
	if dst == src {
		return
	}
	a.rexRegReg(true, false, src, dst)
	a.u8(0x89)
	a.modRM(uint8(src), uint8(dst))
}

func (a *x64Asm) movImm64(dst Reg, imm uint64) {
	if imm == 0 {
		a.xorRR32(dst, dst)
		return
	}
	if imm <= 0xFFFFFFFF {
		a.rexRegReg(false, false, 0, dst)
		a.u8(0xB8 + byte(dst&7))
		a.u32(uint32(imm))
		return
	}
	if int64(imm) >= -0x80000000 && int64(imm) < 0 {
		a.rexRegReg(true, false, 0, dst)
		a.u8(0xC7)
		a.modRM(0, uint8(dst))
		a.i32(int32(int64(imm)))
		return
	}
	a.rexRegReg(true, false, 0, dst)
	a.u8(0xB8 + byte(dst&7))
	a.u64(imm)
}

func (a *x64Asm) movLoad(bytes int, dst, base Reg, disp int32) {
	a.movLoadIdx(bytes, dst, base, RegNone, 1, disp)
}

func (a *x64Asm) movLoadIdx(bytes int, dst, base, idx Reg, scale uint8, disp int32) {
	switch bytes {
	case 1:
		a.rexMem(false, false, uint8(dst), base, idx)
		a.u8(0x0F)
		a.u8(0xB6) // movzx r32, r/m8
		a.modMem(uint8(dst), base, idx, scale, disp)
	case 2:
		a.rexMem(false, false, uint8(dst), base, idx)
		a.u8(0x0F)
		a.u8(0xB7) // movzx r32, r/m16
		a.modMem(uint8(dst), base, idx, scale, disp)
	case 4:
		a.rexMem(false, false, uint8(dst), base, idx)
		a.u8(0x8B)
		a.modMem(uint8(dst), base, idx, scale, disp)
	case 8:
		a.rexMem(true, false, uint8(dst), base, idx)
		a.u8(0x8B)
		a.modMem(uint8(dst), base, idx, scale, disp)
	default:
		panic("native: bad movLoad size")
	}
}

func (a *x64Asm) movsxLoad(bytes int, dst, base Reg, disp int32) {
	switch bytes {
	case 1:
		a.rexMem(true, false, uint8(dst), base, RegNone)
		a.u8(0x0F)
		a.u8(0xBE)
		a.modMem(uint8(dst), base, RegNone, 1, disp)
	case 2:
		a.rexMem(true, false, uint8(dst), base, RegNone)
		a.u8(0x0F)
		a.u8(0xBF)
		a.modMem(uint8(dst), base, RegNone, 1, disp)
	case 4:
		a.rexMem(true, false, uint8(dst), base, RegNone)
		a.u8(0x63)
		a.modMem(uint8(dst), base, RegNone, 1, disp)
	default:
		a.movLoad(8, dst, base, disp)
	}
}

func (a *x64Asm) movStore(bytes int, base Reg, disp int32, src Reg) {
	a.movStoreIdx(bytes, base, RegNone, 1, disp, src)
}

func (a *x64Asm) movStoreIdx(bytes int, base, idx Reg, scale uint8, disp int32, src Reg) {
	switch bytes {
	case 1:
		a.rexMem(false, needByteREX(src), uint8(src), base, idx)
		a.u8(0x88)
		a.modMem(uint8(src), base, idx, scale, disp)
	case 2:
		a.u8(0x66)
		a.rexMem(false, false, uint8(src), base, idx)
		a.u8(0x89)
		a.modMem(uint8(src), base, idx, scale, disp)
	case 4:
		a.rexMem(false, false, uint8(src), base, idx)
		a.u8(0x89)
		a.modMem(uint8(src), base, idx, scale, disp)
	case 8:
		a.rexMem(true, false, uint8(src), base, idx)
		a.u8(0x89)
		a.modMem(uint8(src), base, idx, scale, disp)
	default:
		panic("native: bad movStore size")
	}
}

func (a *x64Asm) movStoreImm(bytes int, base Reg, disp int32, imm uint64) {
	switch bytes {
	case 1:
		a.rexMem(false, false, 0, base, RegNone)
		a.u8(0xC6)
		a.modMem(0, base, RegNone, 1, disp)
		a.u8(byte(imm))
	case 2:
		a.u8(0x66)
		a.rexMem(false, false, 0, base, RegNone)
		a.u8(0xC7)
		a.modMem(0, base, RegNone, 1, disp)
		a.u8(byte(imm))
		a.u8(byte(imm >> 8))
	case 4:
		a.rexMem(false, false, 0, base, RegNone)
		a.u8(0xC7)
		a.modMem(0, base, RegNone, 1, disp)
		a.u32(uint32(imm))
	case 8:
		if int64(imm) >= -0x80000000 && int64(imm) <= 0x7FFFFFFF {
			a.rexMem(true, false, 0, base, RegNone)
			a.u8(0xC7)
			a.modMem(0, base, RegNone, 1, disp)
			a.i32(int32(int64(imm)))
			return
		}
		panic("native: movStoreImm 64-bit immediate out of int32 range")
	}
}

func (a *x64Asm) lea(dst, base Reg, disp int32) {
	a.leaIdx(dst, base, RegNone, 1, disp)
}

func (a *x64Asm) leaIdx(dst, base, idx Reg, scale uint8, disp int32) {
	a.rexMem(true, false, uint8(dst), base, idx)
	a.u8(0x8D)
	a.modMem(uint8(dst), base, idx, scale, disp)
}

func (a *x64Asm) leaSym(dst Reg, sym string, kind RelocKind, addend int64) {
	op := byte(0x8D)
	if kind == RelocGOTPCREL {
		op = 0x8B
	}
	a.rex(true, false, uint8(dst), 0, 0)
	a.u8(op)
	a.u8(0x05 | ((byte(dst) & 7) << 3))
	off := uint32(len(a.buf))
	if kind == RelocGOTPCREL {
		a.i32(-4)
		a.relocs = append(a.relocs, Reloc{Off: off, Sym: sym, Kind: RelocGOTPCREL, Addend: -4})
		if addend != 0 {
			a.addImm(dst, int32(addend))
		}
		return
	}
	// On COFF REL32, addend sits inside the 4-byte displacement slot; ELF RELA carries addend explicitly.
	a.i32(int32(addend))
	a.relocs = append(a.relocs, Reloc{Off: off, Sym: sym, Kind: kind, Addend: addend})
}

func (a *x64Asm) leaLabel(dst Reg, l Label) {
	a.rex(true, false, uint8(dst), 0, 0)
	a.u8(0x8D)
	a.u8(0x05 | ((byte(dst) & 7) << 3))
	off := len(a.buf)
	a.i32(0)
	a.fixes = append(a.fixes, labelFix{off: off, lbl: l})
}

// Integer ALU and extensions.
func (a *x64Asm) aluRR(bits int, op byte, dst, src Reg) {
	w := bits == 64
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(w, bits == 8 && (needByteREX(dst) || needByteREX(src)), src, dst)
	if bits == 8 {
		a.u8(op &^ 1)
	} else {
		a.u8(op | 1)
	}
	a.modRM(uint8(src), uint8(dst))
}

func (a *x64Asm) xorRR32(dst, src Reg) { a.aluRR(32, 0x31, dst, src) }
func (a *x64Asm) addRR(dst, src Reg)   { a.aluRR(64, 0x01, dst, src) }
func (a *x64Asm) subRR(dst, src Reg)   { a.aluRR(64, 0x29, dst, src) }
func (a *x64Asm) andRR(dst, src Reg)   { a.aluRR(64, 0x21, dst, src) }
func (a *x64Asm) orRR(dst, src Reg)    { a.aluRR(64, 0x09, dst, src) }
func (a *x64Asm) xorRR(dst, src Reg)   { a.aluRR(64, 0x31, dst, src) }

func (a *x64Asm) aluImm(bits int, subop byte, dst Reg, imm int32) {
	w := bits == 64
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(w, bits == 8 && needByteREX(dst), 0, dst)
	if bits == 8 {
		a.u8(0x80)
		a.modRM(subop, uint8(dst))
		a.u8(byte(imm))
		return
	}
	if imm >= -128 && imm <= 127 {
		a.u8(0x83)
		a.modRM(subop, uint8(dst))
		a.u8(byte(int8(imm)))
		return
	}
	a.u8(0x81)
	a.modRM(subop, uint8(dst))
	if bits == 16 {
		a.u8(byte(imm))
		a.u8(byte(imm >> 8))
	} else {
		a.i32(imm)
	}
}

func (a *x64Asm) addImm(dst Reg, imm int32) {
	if imm == 0 {
		return
	}
	a.aluImm(64, 0, dst, imm)
}

func (a *x64Asm) subImm(dst Reg, imm int32) {
	if imm == 0 {
		return
	}
	a.aluImm(64, 5, dst, imm)
}

func (a *x64Asm) cmpRR(bits int, l, r Reg) { a.aluRR(bits, 0x39, l, r) }
func (a *x64Asm) cmpImm(bits int, l Reg, imm int32) {
	a.aluImm(bits, 7, l, imm)
}

func (a *x64Asm) testRR(bits int, l, r Reg) {
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(bits == 64, bits == 8 && (needByteREX(l) || needByteREX(r)), r, l)
	if bits == 8 {
		a.u8(0x84)
	} else {
		a.u8(0x85)
	}
	a.modRM(uint8(r), uint8(l))
}

func (a *x64Asm) negR(bits int, r Reg) {
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(bits == 64, bits == 8 && needByteREX(r), 0, r)
	if bits == 8 {
		a.u8(0xF6)
	} else {
		a.u8(0xF7)
	}
	a.modRM(3, uint8(r))
}

func (a *x64Asm) notR(bits int, r Reg) {
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(bits == 64, bits == 8 && needByteREX(r), 0, r)
	if bits == 8 {
		a.u8(0xF6)
	} else {
		a.u8(0xF7)
	}
	a.modRM(2, uint8(r))
}

func (a *x64Asm) imulRR(bits int, dst, src Reg) {
	w := bits == 64
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(w, false, dst, src)
	a.u8(0x0F)
	a.u8(0xAF)
	a.modRM(uint8(dst), uint8(src))
}

// mulR / imul1 multiplies RAX by r into RDX:RAX (bits 8/16/32/64).
func (a *x64Asm) mul1(bits int, signed bool, r Reg) {
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(bits == 64, bits == 8 && needByteREX(r), 0, r)
	if bits == 8 {
		a.u8(0xF6)
	} else {
		a.u8(0xF7)
	}
	sub := byte(4)
	if signed {
		sub = 5
	}
	a.modRM(sub, uint8(r))
}

func (a *x64Asm) div1(bits int, signed bool, r Reg) {
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(bits == 64, bits == 8 && needByteREX(r), 0, r)
	if bits == 8 {
		a.u8(0xF6)
	} else {
		a.u8(0xF7)
	}
	sub := byte(6)
	if signed {
		sub = 7
	}
	a.modRM(sub, uint8(r))
}

// shiftCL shifts dst by CL (subop: 4=shl, 5=shr, 7=sar).
func (a *x64Asm) shiftCL(bits int, subop byte, dst Reg) {
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(bits == 64, bits == 8 && needByteREX(dst), 0, dst)
	if bits == 8 {
		a.u8(0xD2)
	} else {
		a.u8(0xD3)
	}
	a.modRM(subop, uint8(dst))
}

func (a *x64Asm) shiftImm(bits int, subop byte, dst Reg, imm uint8) {
	if imm == 0 {
		return
	}
	if bits == 16 {
		a.u8(0x66)
	}
	a.rexRegReg(bits == 64, bits == 8 && needByteREX(dst), 0, dst)
	if bits == 8 {
		a.u8(0xC0)
	} else {
		a.u8(0xC1)
	}
	a.modRM(subop, uint8(dst))
	a.u8(imm)
}

func (a *x64Asm) extZ(srcBits int, dst, src Reg) {
	switch srcBits {
	case 8:
		a.rexRegReg(false, needByteREX(src), dst, src)
		a.u8(0x0F)
		a.u8(0xB6)
		a.modRM(uint8(dst), uint8(src))
	case 16:
		a.rexRegReg(false, false, dst, src)
		a.u8(0x0F)
		a.u8(0xB7)
		a.modRM(uint8(dst), uint8(src))
	case 32:
		a.rexRegReg(false, false, src, dst)
		a.u8(0x89)
		a.modRM(uint8(src), uint8(dst))
	case 64:
		a.movRR(dst, src)
	}
}

func (a *x64Asm) extS(srcBits int, dst, src Reg) {
	switch srcBits {
	case 8:
		a.rexRegReg(true, needByteREX(src), dst, src)
		a.u8(0x0F)
		a.u8(0xBE)
		a.modRM(uint8(dst), uint8(src))
	case 16:
		a.rexRegReg(true, false, dst, src)
		a.u8(0x0F)
		a.u8(0xBF)
		a.modRM(uint8(dst), uint8(src))
	case 32:
		a.rexRegReg(true, false, dst, src)
		a.u8(0x63)
		a.modRM(uint8(dst), uint8(src))
	case 64:
		a.movRR(dst, src)
	}
}

func (a *x64Asm) setcc(cc CC, dst Reg) {
	a.rexRegReg(false, needByteREX(dst), 0, dst)
	a.u8(0x0F)
	a.u8(0x90 | byte(cc))
	a.modRM(0, uint8(dst))
}

func (a *x64Asm) cmov(cc CC, dst, src Reg) {
	a.rexRegReg(true, false, dst, src)
	a.u8(0x0F)
	a.u8(0x40 | byte(cc))
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) bsf64(dst, src Reg) {
	a.rexRegReg(true, false, dst, src)
	a.u8(0x0F)
	a.u8(0xBC)
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) bsr64(dst, src Reg) {
	a.rexRegReg(true, false, dst, src)
	a.u8(0x0F)
	a.u8(0xBD)
	a.modRM(uint8(dst), uint8(src))
}

// Control flow and calls.
func (a *x64Asm) jmp(l Label) {
	a.u8(0xE9)
	off := len(a.buf)
	a.i32(0)
	a.fixes = append(a.fixes, labelFix{off: off, lbl: l})
}

func (a *x64Asm) jcc(cc CC, l Label) {
	a.u8(0x0F)
	a.u8(0x80 | byte(cc))
	off := len(a.buf)
	a.i32(0)
	a.fixes = append(a.fixes, labelFix{off: off, lbl: l})
}

func (a *x64Asm) callSym(sym string) {
	a.u8(0xE8)
	off := uint32(len(a.buf))
	a.i32(0)
	a.relocs = append(a.relocs, Reloc{Off: off, Sym: sym, Kind: RelocCall, Addend: -4})
}

func (a *x64Asm) jmpSym(sym string) {
	a.u8(0xE9)
	off := uint32(len(a.buf))
	a.i32(0)
	a.relocs = append(a.relocs, Reloc{Off: off, Sym: sym, Kind: RelocCall, Addend: -4})
}

func (a *x64Asm) callReg(r Reg) {
	if r >= 8 {
		a.u8(0x41)
	}
	a.u8(0xFF)
	a.modRM(2, uint8(r))
}

// jmpReg is jmp r with REX.W (REX.W FF /4). REX.W changes nothing in 64-bit
// mode, but the Win64 unwinder takes a jump through a register after an
// epilogue for a tail call out of the function only when it carries REX.W.
func (a *x64Asm) jmpReg(r Reg) {
	rex := uint8(0x48)
	if r >= 8 {
		rex |= 0x01
	}
	a.u8(rex)
	a.u8(0xFF)
	a.modRM(4, uint8(r))
}

// Atomics: lock xchg / lock cmpxchg / lock xadd / lock and / atomic load & store.
// bytes is the operand size in bytes (1, 2, 4 or 8); 2 takes the 0x66 prefix.
func (a *x64Asm) xchgMem(bytes int, base Reg, disp int32, reg Reg) {
	if bytes == 2 {
		a.u8(0x66)
	}
	a.rexMem(bytes == 8, bytes == 1 && needByteREX(reg), uint8(reg), base, RegNone)
	if bytes == 1 {
		a.u8(0x86)
	} else {
		a.u8(0x87)
	}
	a.modMem(uint8(reg), base, RegNone, 1, disp)
}

func (a *x64Asm) lockXaddMem(bytes int, base Reg, disp int32, reg Reg) {
	a.u8(0xF0)
	if bytes == 2 {
		a.u8(0x66)
	}
	a.rexMem(bytes == 8, bytes == 1 && needByteREX(reg), uint8(reg), base, RegNone)
	a.u8(0x0F)
	if bytes == 1 {
		a.u8(0xC0)
	} else {
		a.u8(0xC1)
	}
	a.modMem(uint8(reg), base, RegNone, 1, disp)
}

func (a *x64Asm) lockAndMem(bytes int, base Reg, disp int32, reg Reg) {
	a.u8(0xF0)
	if bytes == 2 {
		a.u8(0x66)
	}
	a.rexMem(bytes == 8, bytes == 1 && needByteREX(reg), uint8(reg), base, RegNone)
	if bytes == 1 {
		a.u8(0x20)
	} else {
		a.u8(0x21)
	}
	a.modMem(uint8(reg), base, RegNone, 1, disp)
}

func (a *x64Asm) lockCmpxchgMem(bytes int, base Reg, disp int32, reg Reg) {
	a.u8(0xF0)
	if bytes == 2 {
		a.u8(0x66)
	}
	a.rexMem(bytes == 8, bytes == 1 && needByteREX(reg), uint8(reg), base, RegNone)
	a.u8(0x0F)
	if bytes == 1 {
		a.u8(0xB0)
	} else {
		a.u8(0xB1)
	}
	a.modMem(uint8(reg), base, RegNone, 1, disp)
}

// SSE2 scalar f32/f64 instructions.
func (a *x64Asm) ssePrefix(pref byte, w bool, reg, rm uint8) {
	if pref != 0 {
		a.u8(pref)
	}
	a.rex(w, false, reg, 0, rm)
}

func (a *x64Asm) movXMMFromGP(f64 bool, dst XMM, src Reg) {
	a.u8(0x66)
	a.rex(f64, false, uint8(dst), 0, uint8(src))
	a.u8(0x0F)
	a.u8(0x6E)
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) movGPFromXMM(f64 bool, dst Reg, src XMM) {
	a.u8(0x66)
	a.rex(f64, false, uint8(src), 0, uint8(dst))
	a.u8(0x0F)
	a.u8(0x7E)
	a.modRM(uint8(src), uint8(dst))
}

func (a *x64Asm) movXMMLoad(f64 bool, dst XMM, base Reg, disp int32) {
	pref := byte(0xF3)
	if f64 {
		pref = 0xF2
	}
	a.u8(pref)
	a.rexMem(false, false, uint8(dst), base, RegNone)
	a.u8(0x0F)
	a.u8(0x10)
	a.modMem(uint8(dst), base, RegNone, 1, disp)
}

func (a *x64Asm) movXMMStore(f64 bool, base Reg, disp int32, src XMM) {
	pref := byte(0xF3)
	if f64 {
		pref = 0xF2
	}
	a.u8(pref)
	a.rexMem(false, false, uint8(src), base, RegNone)
	a.u8(0x0F)
	a.u8(0x11)
	a.modMem(uint8(src), base, RegNone, 1, disp)
}

func (a *x64Asm) movXMM(f64 bool, dst, src XMM) {
	if dst == src {
		return
	}
	pref := byte(0xF3)
	if f64 {
		pref = 0xF2
	}
	a.u8(pref)
	a.rex(false, false, uint8(dst), 0, uint8(src))
	a.u8(0x0F)
	a.u8(0x10)
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) sseBin(f64 bool, op byte, dst, src XMM) {
	pref := byte(0xF3)
	if f64 {
		pref = 0xF2
	}
	a.u8(pref)
	a.rex(false, false, uint8(dst), 0, uint8(src))
	a.u8(0x0F)
	a.u8(op) // 0x58 add, 0x5C sub, 0x59 mul, 0x5E div, 0x51 sqrt
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) ucomis(f64 bool, x, y XMM) {
	if f64 {
		a.u8(0x66)
	}
	a.rex(false, false, uint8(x), 0, uint8(y))
	a.u8(0x0F)
	a.u8(0x2E)
	a.modRM(uint8(x), uint8(y))
}

func (a *x64Asm) xorps(dst, src XMM) {
	a.rex(false, false, uint8(dst), 0, uint8(src))
	a.u8(0x0F)
	a.u8(0x57)
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) cvtF32ToF64(dst, src XMM) {
	a.u8(0xF3)
	a.rex(false, false, uint8(dst), 0, uint8(src))
	a.u8(0x0F)
	a.u8(0x5A)
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) cvtF64ToF32(dst, src XMM) {
	a.u8(0xF2)
	a.rex(false, false, uint8(dst), 0, uint8(src))
	a.u8(0x0F)
	a.u8(0x5A)
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) cvtsi2fp(f64 bool, dst XMM, src Reg) {
	pref := byte(0xF3)
	if f64 {
		pref = 0xF2
	}
	a.u8(pref)
	a.rex(true, false, uint8(dst), 0, uint8(src))
	a.u8(0x0F)
	a.u8(0x2A)
	a.modRM(uint8(dst), uint8(src))
}

func (a *x64Asm) cvttfp2si(f64 bool, dst Reg, src XMM) {
	pref := byte(0xF3)
	if f64 {
		pref = 0xF2
	}
	a.u8(pref)
	a.rex(true, false, uint8(dst), 0, uint8(src))
	a.u8(0x0F)
	a.u8(0x2C)
	a.modRM(uint8(dst), uint8(src))
}

// stackProbe emits Windows __chkstk or Linux 4KB guard-page touch loop before
// reserving frameSize bytes on RSP (preserving RAX = frameSize on return or
// subtracting inside). frameSize must be > 0 and 16-byte aligned.
func (a *x64Asm) allocStack(windows bool, frameSize int32) {
	if frameSize <= 0 {
		return
	}
	if frameSize < 4096 {
		a.subImm(RSP, frameSize)
		return
	}
	if windows {
		// Win64 __chkstk expects size in RAX, preserves all regs (including RAX),
		// and does not decrement RSP itself.
		a.movImm64(RAX, uint64(frameSize))
		a.callSym("__chkstk")
		a.subRR(RSP, RAX)
		return
	}
	// Linux x86-64: touch one byte per 4096-byte page downward, then subtract remainder.
	a.movImm64(R11, uint64(frameSize))
	loop := a.newLabel()
	done := a.newLabel()
	a.bind(loop)
	a.subImm(RSP, 4096)
	a.u8(0xF6)
	a.u8(0x04)
	a.u8(0x24)
	a.u8(0x00) // test byte ptr [rsp], 0
	a.subImm(R11, 4096)
	a.cmpImm(64, R11, 4096)
	a.jcc(CCB, done)
	a.jmp(loop)
	a.bind(done)
	skipRem := a.newLabel()
	a.testRR(64, R11, R11)
	a.jcc(CCE, skipRem)
	a.subRR(RSP, R11)
	a.u8(0xF6)
	a.u8(0x04)
	a.u8(0x24)
	a.u8(0x00) // test byte ptr [rsp], 0
	a.bind(skipRem)
}
