// Why: gdb, perf, addr2line and llvm-symbolizer map an ELF program's code
// to source lines through its DWARF line tables; the direct backend's
// objects carry the DWARF LLVM writes for a line-tables-only build.
//
// What: addDWARF, which adds .debug_abbrev, .debug_line, .debug_ranges and
// .debug_info to an ELF object.
//
// How: DWARF 4 as LLVM writes it: one compile unit without children
// (producer "mk", DW_LANG_C99, the pack's name, comp dir ".", low_pc 0 and
// one range per function), and one line program whose file table lists
// each package-relative path once (directory 0, the comp dir) in first-use
// order. Each function with a line table is one sequence: set_address (a
// relocation against its .text section), then per row advance_pc,
// advance_line, set_column and copy, then end_sequence at its last byte.
// Offsets into the other debug sections are R_X86_64_32 relocations
// against their section symbols.

package native

import "encoding/binary"

// DWARF constants of the sections addDWARF writes.
const (
	dwTagCompileUnit = 0x11
	dwAtName         = 0x03
	dwAtStmtList     = 0x10
	dwAtLowPC        = 0x11
	dwAtLanguage     = 0x13
	dwAtCompDir      = 0x1b
	dwAtProducer     = 0x25
	dwAtRanges       = 0x55
	dwFormAddr       = 0x01
	dwFormData2      = 0x05
	dwFormString     = 0x08
	dwFormSecOffset  = 0x17
	dwLangC99        = 0x0c

	dwLnsCopy        = 0x01
	dwLnsAdvancePC   = 0x02
	dwLnsAdvanceLine = 0x03
	dwLnsSetFile     = 0x04
	dwLnsSetColumn   = 0x05
	dwLneEndSequence = 0x01
	dwLneSetAddress  = 0x02
)

// addDWARF adds the debug sections of mod's line tables (textSecs[i] is
// function i's .text section); it adds none when no function has one.
func addDWARF(mod *ObjModule, textSecs []int, addSec func(*elfSection) int) {
	var fns []int
	for i, fn := range mod.Funcs {
		if hasLines(fn) {
			fns = append(fns, i)
		}
	}
	if len(fns) == 0 {
		return
	}

	abbrev := []byte{1, dwTagCompileUnit, 0,
		dwAtProducer, dwFormString, dwAtLanguage, dwFormData2, dwAtName, dwFormString,
		dwAtStmtList, dwFormSecOffset, dwAtCompDir, dwFormString, dwAtLowPC, dwFormAddr,
		dwAtRanges, dwFormSecOffset, 0, 0, 0}
	abbrevSec := addSec(&elfSection{name: ".debug_abbrev", typ: shtProgbits, align: 1, data: abbrev})

	// The line program's header: minimum instruction length 1, one op per
	// instruction, default is_stmt, line base -5, line range 14, opcode
	// base 13 and the standard opcodes' operand counts.
	hdr := []byte{1, 1, 1, 0xFB, 14, 13, 0, 1, 1, 1, 1, 0, 0, 0, 1, 0, 0, 1}
	hdr = append(hdr, 0) // no include directories
	fileNum := map[string]uint64{}
	for _, i := range fns {
		p := mod.Funcs[i].Lines.File
		if _, ok := fileNum[p]; ok {
			continue
		}
		fileNum[p] = uint64(len(fileNum) + 1)
		hdr = append(hdr, p...)
		hdr = append(hdr, 0, 0, 0, 0) // NUL, directory 0, no time, no length
	}
	hdr = append(hdr, 0)
	var prog []byte
	var progRelas []elfRela
	for _, i := range fns {
		fn := mod.Funcs[i]
		prog = append(prog, 0, 9, dwLneSetAddress)
		progRelas = append(progRelas, elfRela{off: uint64(len(prog)), secSym: textSecs[i], typ: rX86_64_64})
		prog = append(prog, make([]byte, 8)...)
		if f := fileNum[fn.Lines.File]; f != 1 {
			prog = append(prog, dwLnsSetFile)
			prog = binary.AppendUvarint(prog, f)
		}
		var addr, line, col uint64 = 0, 1, 0
		for _, r := range fn.Lines.Rows {
			if d := uint64(r.Off) - addr; d > 0 {
				prog = append(prog, dwLnsAdvancePC)
				prog = binary.AppendUvarint(prog, d)
				addr = uint64(r.Off)
			}
			if uint64(r.Line) != line {
				prog = append(prog, dwLnsAdvanceLine)
				prog = appendSLEB(prog, int64(r.Line)-int64(line))
				line = uint64(r.Line)
			}
			if uint64(r.Col) != col {
				prog = append(prog, dwLnsSetColumn)
				prog = binary.AppendUvarint(prog, uint64(r.Col))
				col = uint64(r.Col)
			}
			prog = append(prog, dwLnsCopy)
		}
		if d := uint64(len(fn.Code)) - addr; d > 0 {
			prog = append(prog, dwLnsAdvancePC)
			prog = binary.AppendUvarint(prog, d)
		}
		prog = append(prog, 0, 1, dwLneEndSequence)
	}
	ln := binary.LittleEndian.AppendUint32(nil, uint32(2+4+len(hdr)+len(prog)))
	ln = binary.LittleEndian.AppendUint16(ln, 4)
	ln = binary.LittleEndian.AppendUint32(ln, uint32(len(hdr)))
	ln = append(ln, hdr...)
	lineSec := &elfSection{name: ".debug_line", typ: shtProgbits, align: 1}
	for _, r := range progRelas {
		r.off += uint64(len(ln))
		lineSec.relas = append(lineSec.relas, r)
	}
	lineSec.data = append(ln, prog...)
	lineIdx := addSec(lineSec)

	rangesSec := &elfSection{name: ".debug_ranges", typ: shtProgbits, align: 1}
	for _, i := range fns {
		off := uint64(len(rangesSec.data))
		rangesSec.relas = append(rangesSec.relas,
			elfRela{off: off, secSym: textSecs[i], typ: rX86_64_64},
			elfRela{off: off + 8, secSym: textSecs[i], typ: rX86_64_64, addend: int64(len(mod.Funcs[i].Code))})
		rangesSec.data = append(rangesSec.data, make([]byte, 16)...)
	}
	rangesSec.data = append(rangesSec.data, make([]byte, 16)...)
	rangesIdx := addSec(rangesSec)

	info := &elfSection{name: ".debug_info", typ: shtProgbits, align: 1}
	d := make([]byte, 4, 64+len(mod.Unit))
	d = binary.LittleEndian.AppendUint16(d, 4)
	info.relas = append(info.relas, elfRela{off: uint64(len(d)), secSym: abbrevSec, typ: rX86_64_32})
	d = append(d, 0, 0, 0, 0, 8)
	d = append(d, 1) // the compile unit's abbreviation
	d = append(d, "mk\x00"...)
	d = binary.LittleEndian.AppendUint16(d, dwLangC99)
	d = append(d, mod.Unit...)
	d = append(d, 0)
	info.relas = append(info.relas, elfRela{off: uint64(len(d)), secSym: lineIdx, typ: rX86_64_32})
	d = append(d, 0, 0, 0, 0)
	d = append(d, ".\x00"...)
	d = append(d, make([]byte, 8)...) // low_pc 0: the ranges are absolute
	info.relas = append(info.relas, elfRela{off: uint64(len(d)), secSym: rangesIdx, typ: rX86_64_32})
	d = append(d, 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(d, uint32(len(d)-4))
	info.data = d
	addSec(info)
}

// appendSLEB appends v as a signed LEB128.
func appendSLEB(b []byte, v int64) []byte {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && c&0x40 == 0) || (v == -1 && c&0x40 != 0) {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}
