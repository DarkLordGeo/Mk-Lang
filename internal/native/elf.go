// Why: on x86_64-linux the direct dev backend writes ELF64 relocatable object
// files (.o) directly in Go so packs compile without clang.
//
// What: buildELF turns an ObjModule into valid ELF64-x86-64 bytes with per-fn
// .text.<sym> sections, mk_funcs SHF_LINK_ORDER FuncRow descriptors, .eh_frame
// CIE/FDE unwind info, DWARF line tables (dwarf.go),
// .rodata/.data.rel.ro/.data/.bss, .note.GNU-stack, and
// .symtab/.strtab/.shstrtab/.rela.* sections.
//
// How: separates local symbols before global symbols in .symtab (setting
// sh_info properly), places relocation-bearing constants in .data.rel.ro for
// PIE compatibility, emits DWARF CFI FDEs referencing each function's text
// section, and encodes ELF64 structures in deterministic little-endian order.

package native

import (
	"encoding/binary"
	"sort"
)

const (
	elfClass64  = 2
	elfData2LSB = 1
	elfTypeRel  = 1
	elfEMX86_64 = 62

	shtNull     uint32 = 0
	shtProgbits uint32 = 1
	shtSymtab   uint32 = 2
	shtStrtab   uint32 = 3
	shtRela     uint32 = 4
	shtNobits   uint32 = 8

	shfWrite     uint64 = 0x1
	shfAlloc     uint64 = 0x2
	shfExecInstr uint64 = 0x4
	shfInfoLink  uint64 = 0x40
	shfLinkOrder uint64 = 0x80

	stbLocal  uint8 = 0
	stbGlobal uint8 = 1

	sttNotype  uint8 = 0
	sttObject  uint8 = 1
	sttFunc    uint8 = 2
	sttSection uint8 = 3

	stvDefault uint8 = 0
	stvHidden  uint8 = 2

	rX86_64_64           uint32 = 1
	rX86_64_PC32         uint32 = 2
	rX86_64_32           uint32 = 10
	rX86_64_PLT32        uint32 = 4
	rX86_64_REXGOTPCRELX uint32 = 42
)

type elfRela struct {
	off    uint64
	sym    string
	secSym int // >= 0 when targeting a section symbol instead of a named symbol
	typ    uint32
	addend int64
}

type elfSection struct {
	name    string
	typ     uint32
	flags   uint64
	align   uint64
	link    uint32
	info    uint32
	entsize uint64
	data    []byte
	nobits  uint64
	relas   []elfRela
	offset  uint64
	symIdx  uint32 // index of this section's STT_SECTION symbol
}

type elfSym struct {
	name  string
	info  uint8
	other uint8
	shndx uint16
	val   uint64
	size  uint64
}

type elfStrtab struct {
	buf []byte
}

func newElfStrtab() *elfStrtab { return &elfStrtab{buf: []byte{0}} }

func (s *elfStrtab) add(str string) uint32 {
	if str == "" {
		return 0
	}
	off := uint32(len(s.buf))
	s.buf = append(s.buf, str...)
	s.buf = append(s.buf, 0)
	return off
}

// buildELF serializes mod into an ELF64 x86-64 relocatable object file.
func buildELF(mod *ObjModule) ([]byte, error) {
	secs := []*elfSection{
		{name: "", typ: shtNull}, // section 0
	}
	addSec := func(s *elfSection) int {
		idx := len(secs)
		secs = append(secs, s)
		return idx
	}

	// Partition static data into .rodata (no relocs), .data.rel.ro (ro + relocs),
	// .data (rw initialized), and .bss (rw zero).
	var roBuf, relRoBuf, rwBuf []byte
	var roAlign, relRoAlign, rwAlign, bssAlign uint64 = 16, 16, 16, 16
	var bssSize uint64
	var relRoRelocs, rwRelocs []Reloc

	type dataPlace struct {
		secKind int // 0=rodata, 1=data.rel.ro, 2=data, 3=bss
		off     uint64
		size    uint64
		ds      *DataSym
	}
	var places []dataPlace

	for _, ds := range mod.Data {
		if ds.Extern {
			continue
		}
		al := uint64(max(ds.Align, 1))
		if ds.Writable && ds.BSS {
			if al > bssAlign {
				bssAlign = al
			}
			bssSize = alignUp64(bssSize, al)
			sz := max(ds.BSSSize, 1)
			places = append(places, dataPlace{secKind: 3, off: bssSize, size: sz, ds: ds})
			bssSize += sz
			continue
		}
		if ds.Writable {
			if al > rwAlign {
				rwAlign = al
			}
			off := alignUp64(uint64(len(rwBuf)), al)
			rwBuf = padZeroTo(rwBuf, int(off))
			rwBuf = append(rwBuf, ds.Bytes...)
			for _, r := range ds.Relocs {
				rwRelocs = append(rwRelocs, Reloc{Off: uint32(off) + r.Off, Sym: r.Sym, Kind: r.Kind, Addend: r.Addend})
			}
			places = append(places, dataPlace{secKind: 2, off: off, size: uint64(len(ds.Bytes)), ds: ds})
			continue
		}
		if len(ds.Relocs) > 0 {
			if al > relRoAlign {
				relRoAlign = al
			}
			off := alignUp64(uint64(len(relRoBuf)), al)
			relRoBuf = padZeroTo(relRoBuf, int(off))
			relRoBuf = append(relRoBuf, ds.Bytes...)
			for _, r := range ds.Relocs {
				relRoRelocs = append(relRoRelocs, Reloc{Off: uint32(off) + r.Off, Sym: r.Sym, Kind: r.Kind, Addend: r.Addend})
			}
			places = append(places, dataPlace{secKind: 1, off: off, size: uint64(len(ds.Bytes)), ds: ds})
			continue
		}
		if al > roAlign {
			roAlign = al
		}
		off := alignUp64(uint64(len(roBuf)), al)
		roBuf = padZeroTo(roBuf, int(off))
		roBuf = append(roBuf, ds.Bytes...)
		places = append(places, dataPlace{secKind: 0, off: off, size: uint64(len(ds.Bytes)), ds: ds})
	}

	roSecIdx, relRoSecIdx, rwSecIdx, bssSecIdx := 0, 0, 0, 0
	if len(roBuf) > 0 {
		roSecIdx = addSec(&elfSection{name: ".rodata", typ: shtProgbits, flags: shfAlloc, align: roAlign, data: roBuf})
	}
	if len(relRoBuf) > 0 {
		s := &elfSection{name: ".data.rel.ro", typ: shtProgbits, flags: shfAlloc | shfWrite, align: relRoAlign, data: relRoBuf}
		for _, r := range relRoRelocs {
			s.relas = append(s.relas, elfRela{off: uint64(r.Off), sym: r.Sym, secSym: -1, typ: rX86_64_64, addend: r.Addend})
		}
		relRoSecIdx = addSec(s)
	}
	if len(rwBuf) > 0 {
		s := &elfSection{name: ".data", typ: shtProgbits, flags: shfAlloc | shfWrite, align: rwAlign, data: rwBuf}
		for _, r := range rwRelocs {
			s.relas = append(s.relas, elfRela{off: uint64(r.Off), sym: r.Sym, secSym: -1, typ: rX86_64_64, addend: r.Addend})
		}
		rwSecIdx = addSec(s)
	}
	if bssSize > 0 {
		bssSecIdx = addSec(&elfSection{name: ".bss", typ: shtNobits, flags: shfAlloc | shfWrite, align: bssAlign, nobits: bssSize})
	}

	// Emit per-function text and SHF_LINK_ORDER mk_funcs sections.
	textSecs := make([]int, len(mod.Funcs))
	for i, fn := range mod.Funcs {
		tSec := &elfSection{
			name:  ".text." + fn.Name,
			typ:   shtProgbits,
			flags: shfAlloc | shfExecInstr,
			align: uint64(max(fn.Align, 16)),
			data:  fn.Code,
		}
		for _, r := range fn.Relocs {
			typ, add := rX86_64_PC32, r.Addend-4
			switch r.Kind {
			case RelocCall:
				typ, add = rX86_64_PLT32, r.Addend // callSym already sets -4
			case RelocGOTPCREL:
				typ, add = rX86_64_REXGOTPCRELX, r.Addend // leaSym already sets -4
			case RelocAbs64:
				typ, add = rX86_64_64, r.Addend
			}
			tSec.relas = append(tSec.relas, elfRela{off: uint64(r.Off), sym: r.Sym, secSym: -1, typ: typ, addend: add})
		}
		tIdx := addSec(tSec)
		textSecs[i] = tIdx
		if fn.RowSym != "" {
			row := make([]byte, 24)
			binary.LittleEndian.PutUint32(row[16:], fn.RowKind)
			rSec := &elfSection{
				name:  "mk_funcs",
				typ:   shtProgbits,
				flags: shfAlloc | shfWrite | shfLinkOrder,
				align: 8,
				link:  uint32(tIdx),
				data:  row,
			}
			rSec.relas = append(rSec.relas, elfRela{off: 0, sym: fn.Name, secSym: -1, typ: rX86_64_64})
			if fn.SiteSym != "" {
				rSec.relas = append(rSec.relas, elfRela{off: 8, sym: fn.SiteSym, secSym: -1, typ: rX86_64_64})
			}
			addSec(rSec)
		}
	}

	// Emit .eh_frame if there are functions.
	if len(mod.Funcs) > 0 {
		ehSec := &elfSection{name: ".eh_frame", typ: shtProgbits, flags: shfAlloc, align: 8}
		// Standard x86-64 CIE (24 bytes): len=20, id=0, ver=1, "zR\0", codeAlign=1, dataAlign=-8, retReg=16, augLen=1, R=0x1B, DW_CFA_def_cfa rsp(7),8, DW_CFA_offset rip(16),1
		cie := []byte{
			20, 0, 0, 0,
			0, 0, 0, 0,
			1, 'z', 'R', 0,
			1, 0x78, 16, 1,
			0x1B, 0x0C, 7, 8,
			0x90, 1, 0, 0,
		}
		ehSec.data = append(ehSec.data, cie...)
		for i, fn := range mod.Funcs {
			fdeStart := len(ehSec.data)
			// 32-byte FDE: length=28, CIE_pointer=fdeStart+4, PC_begin(4)+PC_range(4)+augLen(1)+CFI(8)+pad(7)
			fde := make([]byte, 32)
			binary.LittleEndian.PutUint32(fde[0:], 28)
			binary.LittleEndian.PutUint32(fde[4:], uint32(fdeStart+4))
			binary.LittleEndian.PutUint32(fde[12:], uint32(len(fn.Code)))
			fde[16] = 0 // augLen
			// advance_loc 1 (push rbp), def_cfa_offset 16, offset rbp(6) at -16(2*8), advance_loc 3 (mov rbp,rsp), def_cfa_register rbp(6)
			copy(fde[17:], []byte{0x41, 0x0E, 0x10, 0x86, 0x02, 0x43, 0x0D, 0x06})
			ehSec.data = append(ehSec.data, fde...)
			ehSec.relas = append(ehSec.relas, elfRela{off: uint64(fdeStart + 8), secSym: textSecs[i], typ: rX86_64_PC32})
		}
		addSec(ehSec)
	}

	addDWARF(mod, textSecs, addSec) // dwarf.go

	addSec(&elfSection{name: ".note.GNU-stack", typ: shtProgbits, flags: 0, align: 1})

	// Build symbol table: NULL (0), STB_LOCAL section & local symbols, then STB_GLOBAL symbols.
	var syms []elfSym
	symMap := make(map[string]uint32)
	syms = append(syms, elfSym{}) // index 0: STN_UNDEF
	for si := 1; si < len(secs); si++ {
		if secs[si].typ == shtNull {
			continue
		}
		secs[si].symIdx = uint32(len(syms))
		syms = append(syms, elfSym{info: (stbLocal << 4) | sttSection, shndx: uint16(si)})
	}
	// Local data symbols.
	for _, pl := range places {
		var sh uint16
		switch pl.secKind {
		case 0:
			sh = uint16(roSecIdx)
		case 1:
			sh = uint16(relRoSecIdx)
		case 2:
			sh = uint16(rwSecIdx)
		case 3:
			sh = uint16(bssSecIdx)
		}
		if pl.ds.Hidden || pl.ds.Export || (pl.ds.Writable && !pl.ds.Hidden) {
			// Emit non-private globals/symbols in global section below; purely private constants stay local.
			if !pl.ds.Export && !pl.ds.Writable && pl.ds.Name != "" && (hasPrefixAny(pl.ds.Name, "mk.s.", "mk.c.", "mk.pos.")) {
				symMap[pl.ds.Name] = uint32(len(syms))
				syms = append(syms, elfSym{name: pl.ds.Name, info: (stbLocal << 4) | sttObject, shndx: sh, val: pl.off, size: pl.size})
				continue
			}
		} else {
			symMap[pl.ds.Name] = uint32(len(syms))
			syms = append(syms, elfSym{name: pl.ds.Name, info: (stbLocal << 4) | sttObject, shndx: sh, val: pl.off, size: pl.size})
			continue
		}
	}

	// File-local functions (spawn thunks).
	for i, fn := range mod.Funcs {
		if !fn.Local {
			continue
		}
		symMap[fn.Name] = uint32(len(syms))
		syms = append(syms, elfSym{name: fn.Name, info: (stbLocal << 4) | sttFunc, shndx: uint16(textSecs[i]), size: uint64(len(fn.Code))})
	}

	firstGlobal := uint32(len(syms))
	// Global defined functions and globals.
	for i, fn := range mod.Funcs {
		if fn.Local {
			continue
		}
		other := stvDefault
		if fn.Hidden && !fn.Export {
			other = stvHidden
		}
		symMap[fn.Name] = uint32(len(syms))
		syms = append(syms, elfSym{
			name:  fn.Name,
			info:  (stbGlobal << 4) | sttFunc,
			other: other,
			shndx: uint16(textSecs[i]),
			val:   0,
			size:  uint64(len(fn.Code)),
		})
	}
	for _, pl := range places {
		if _, done := symMap[pl.ds.Name]; done {
			continue
		}
		var sh uint16
		switch pl.secKind {
		case 0:
			sh = uint16(roSecIdx)
		case 1:
			sh = uint16(relRoSecIdx)
		case 2:
			sh = uint16(rwSecIdx)
		case 3:
			sh = uint16(bssSecIdx)
		}
		other := stvDefault
		if pl.ds.Hidden && !pl.ds.Export {
			other = stvHidden
		}
		symMap[pl.ds.Name] = uint32(len(syms))
		syms = append(syms, elfSym{name: pl.ds.Name, info: (stbGlobal << 4) | sttObject, other: other, shndx: sh, val: pl.off, size: pl.size})
	}
	// Collect undefined extern symbols deterministically.
	extSet := make(map[string]bool)
	for name := range mod.Externs {
		if _, ok := symMap[name]; !ok {
			extSet[name] = true
		}
	}
	for _, sec := range secs {
		for _, r := range sec.relas {
			if r.secSym >= 0 {
				continue
			}
			if _, ok := symMap[r.sym]; !ok {
				extSet[r.sym] = true
			}
		}
	}
	var exts []string
	for name := range extSet {
		exts = append(exts, name)
	}
	sort.Strings(exts)
	for _, name := range exts {
		symMap[name] = uint32(len(syms))
		syms = append(syms, elfSym{name: name, info: (stbGlobal << 4) | sttNotype, shndx: 0})
	}

	// Reserve section indices for .symtab, .strtab, .shstrtab, and append .rela.* sections.
	symtabIdx := len(secs)
	addSec(&elfSection{name: ".symtab", typ: shtSymtab, align: 8, info: firstGlobal, entsize: 24})
	strtabIdx := len(secs)
	addSec(&elfSection{name: ".strtab", typ: shtStrtab, align: 1})
	secs[symtabIdx].link = uint32(strtabIdx)

	origCount := symtabIdx
	for si := 1; si < origCount; si++ {
		if len(secs[si].relas) == 0 {
			continue
		}
		rBuf := make([]byte, 0, len(secs[si].relas)*24)
		for _, r := range secs[si].relas {
			var sIdx uint32
			if r.secSym >= 0 {
				sIdx = secs[r.secSym].symIdx
			} else {
				sIdx = symMap[r.sym]
			}
			var ent [24]byte
			binary.LittleEndian.PutUint64(ent[0:], r.off)
			binary.LittleEndian.PutUint64(ent[8:], (uint64(sIdx)<<32)|uint64(r.typ))
			binary.LittleEndian.PutUint64(ent[16:], uint64(r.addend))
			rBuf = append(rBuf, ent[:]...)
		}
		addSec(&elfSection{
			name:    ".rela" + secs[si].name,
			typ:     shtRela,
			flags:   shfInfoLink,
			align:   8,
			link:    uint32(symtabIdx),
			info:    uint32(si),
			entsize: 24,
			data:    rBuf,
		})
	}
	shstrtabIdx := len(secs)
	addSec(&elfSection{name: ".shstrtab", typ: shtStrtab, align: 1})

	// Materialize .strtab, .symtab, .shstrtab.
	strtab := newElfStrtab()
	symBuf := make([]byte, 0, len(syms)*24)
	for _, sy := range syms {
		var ent [24]byte
		binary.LittleEndian.PutUint32(ent[0:], strtab.add(sy.name))
		ent[4] = sy.info
		ent[5] = sy.other
		binary.LittleEndian.PutUint16(ent[6:], sy.shndx)
		binary.LittleEndian.PutUint64(ent[8:], sy.val)
		binary.LittleEndian.PutUint64(ent[16:], sy.size)
		symBuf = append(symBuf, ent[:]...)
	}
	secs[symtabIdx].data = symBuf
	secs[strtabIdx].data = strtab.buf

	shstrtab := newElfStrtab()
	shNames := make([]uint32, len(secs))
	for i := 1; i < len(secs); i++ {
		shNames[i] = shstrtab.add(secs[i].name)
	}
	secs[shstrtabIdx].data = shstrtab.buf

	// Layout section offsets after 64-byte Elf64_Ehdr.
	cur := uint64(64)
	for i := 1; i < len(secs); i++ {
		s := secs[i]
		if s.typ == shtNobits {
			cur = alignUp64(cur, max(s.align, 1))
			s.offset = cur
			continue
		}
		cur = alignUp64(cur, max(s.align, 1))
		s.offset = cur
		cur += uint64(len(s.data))
	}
	shoff := alignUp64(cur, 8)
	out := make([]byte, 0, int(shoff)+len(secs)*64)

	var ehdr [64]byte
	copy(ehdr[0:4], "\x7fELF")
	ehdr[4] = elfClass64
	ehdr[5] = elfData2LSB
	ehdr[6] = 1
	binary.LittleEndian.PutUint16(ehdr[16:], elfTypeRel)
	binary.LittleEndian.PutUint16(ehdr[18:], elfEMX86_64)
	binary.LittleEndian.PutUint32(ehdr[20:], 1)
	binary.LittleEndian.PutUint64(ehdr[40:], shoff)
	binary.LittleEndian.PutUint16(ehdr[52:], 64)
	binary.LittleEndian.PutUint16(ehdr[58:], 64)
	binary.LittleEndian.PutUint16(ehdr[60:], uint16(len(secs)))
	binary.LittleEndian.PutUint16(ehdr[62:], uint16(shstrtabIdx))
	out = append(out, ehdr[:]...)

	for i := 1; i < len(secs); i++ {
		s := secs[i]
		if s.typ == shtNobits || len(s.data) == 0 {
			continue
		}
		out = padZeroTo(out, int(s.offset))
		out = append(out, s.data...)
	}
	out = padZeroTo(out, int(shoff))
	for i, s := range secs {
		var sh [64]byte
		binary.LittleEndian.PutUint32(sh[0:], shNames[i])
		binary.LittleEndian.PutUint32(sh[4:], s.typ)
		binary.LittleEndian.PutUint64(sh[8:], s.flags)
		binary.LittleEndian.PutUint64(sh[24:], s.offset)
		sz := uint64(len(s.data))
		if s.typ == shtNobits {
			sz = s.nobits
		}
		binary.LittleEndian.PutUint64(sh[32:], sz)
		binary.LittleEndian.PutUint32(sh[40:], s.link)
		binary.LittleEndian.PutUint32(sh[44:], s.info)
		binary.LittleEndian.PutUint64(sh[48:], s.align)
		binary.LittleEndian.PutUint64(sh[56:], s.entsize)
		out = append(out, sh[:]...)
	}
	return out, nil
}

func alignUp64(v, align uint64) uint64 {
	if align <= 1 {
		return v
	}
	m := align - 1
	return (v + m) &^ m
}

func hasPrefixAny(s string, prefs ...string) bool {
	for _, p := range prefs {
		if len(s) >= len(p) && s[:len(p)] == p {
			return true
		}
	}
	return false
}
