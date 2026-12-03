// Why: lld-link builds a PDB's line information and procedure list from the
// .debug$S sections of each COFF object, and a debugger, a profiler or a
// symbolized backtrace on Windows reads them from there; the direct
// backend's objects carry the records LLVM writes for a line-tables-only
// build.
//
// What: coffBuilder.addCodeView and the CodeView (C13) encoders.
//
// How: one .debug$S holds S_OBJNAME and S_COMPILE3 (language C, machine
// x64, version "mk"), the file checksums subsection (no checksum, one entry
// per file in first-use order) and the string table of the file names. Each
// function with a line table gets its own .debug$S, a COMDAT associative
// with its .text so /OPT:REF drops both: S_GPROC32 (no type index; S_LPROC32
// for a file-local function, as LLVM's for a static one) with its readable
// name, S_END, and a lines subsection of one file block with a
// row and a column per line. The procedure's and the block's code offset
// and section are SECREL and SECTION relocations against the function's
// symbol. A file is named as LLVM names it: ".\" before the
// package-relative path, with "\" separators. A symbol record's name
// is shortened only if it would overflow the record's length field.

package native

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"unicode/utf8"
)

const (
	cvSignatureC13 = 4

	cvSubSymbols   = 0xF1
	cvSubLines     = 0xF2
	cvSubStrings   = 0xF3
	cvSubChecksums = 0xF4

	cvSObjName  = 0x1101
	cvSCompile3 = 0x113C
	cvSGProc32  = 0x1110
	cvSLProc32  = 0x110F
	cvSEnd      = 0x0006

	// The uint16 length excludes its own two bytes. Requiring four-byte
	// alignment gives a largest complete record of 65536 bytes.
	cvRecordMaxSize = 1 << 16

	cvMachineX64       = 0xD0
	cvLinesHaveColumns = 0x0001
	cvLineMax          = 0x00FFFFFF
	cvColumnMax        = 0xFFFF

	coffRelSection        uint16 = 0x000A
	coffRelSecRel         uint16 = 0x000B
	coffScnMemDiscardable uint32 = 0x02000000
)

// cvFunc is a function's .text section number and symbol index.
type cvFunc struct {
	fn      *FuncSym
	textSec int16
	sym     uint32
}

// cvFileName is the CodeView file name of a package-relative path.
func cvFileName(p string) string {
	p = strings.ReplaceAll(p, "/", `\`)
	if strings.HasPrefix(p, `\`) || (len(p) > 1 && p[1] == ':') {
		return p
	}
	return `.\` + p
}

// addCodeView adds the .debug$S sections of fns' line tables; it adds none
// when no function has one.
func (c *coffBuilder) addCodeView(fns []cvFunc) {
	fileID := map[string]uint32{}
	strs := []byte{0}
	var checks []byte
	for _, f := range fns {
		if !hasLines(f.fn) {
			continue
		}
		name := cvFileName(f.fn.Lines.File)
		if _, ok := fileID[name]; ok {
			continue
		}
		fileID[name] = uint32(len(checks))
		checks = binary.LittleEndian.AppendUint32(checks, uint32(len(strs)))
		checks = append(checks, 0, 0, 0, 0) // checksum size 0, kind none, padding
		strs = append(strs, name...)
		strs = append(strs, 0)
	}
	if len(checks) == 0 {
		return
	}
	var syms []byte
	objName, version := "", "mk"
	syms = cvRecord(syms, cvSObjName, []byte{0, 0, 0, 0}, &objName)
	comp := binary.LittleEndian.AppendUint32(nil, 0) // language C, no flags
	comp = binary.LittleEndian.AppendUint16(comp, cvMachineX64)
	comp = append(comp, make([]byte, 16)...) // front end and back end versions
	syms = cvRecord(syms, cvSCompile3, comp, &version)
	main := binary.LittleEndian.AppendUint32(nil, cvSignatureC13)
	main = cvSubsection(main, cvSubSymbols, syms)
	main = cvSubsection(main, cvSubChecksums, checks)
	main = cvSubsection(main, cvSubStrings, padZeroTo(strs, int(alignUp32(uint32(len(strs)), 4))))
	c.addDebugS(main, nil, 0)

	for _, f := range fns {
		if !hasLines(f.fn) {
			continue
		}
		data, relocs := cvFuncSection(f, fileID[cvFileName(f.fn.Lines.File)])
		c.addDebugS(data, relocs, f.textSec)
	}
}

func hasLines(fn *FuncSym) bool { return fn.Lines != nil && len(fn.Lines.Rows) > 0 }

// cvFuncSection is a function's .debug$S: its procedure and its lines.
func cvFuncSection(f cvFunc, file uint32) ([]byte, []coffReloc) {
	fn, size := f.fn, uint32(len(f.fn.Code))
	data := binary.LittleEndian.AppendUint32(nil, cvSignatureC13)
	var relocs []coffReloc
	at := func(off int) {
		relocs = append(relocs,
			coffReloc{off: uint32(off), sym: f.sym, typ: coffRelSecRel},
			coffReloc{off: uint32(off + 4), sym: f.sym, typ: coffRelSection})
	}

	var proc [35]byte
	binary.LittleEndian.PutUint32(proc[12:], size) // parent, end and next stay 0
	kind := uint16(cvSGProc32)
	if fn.Local {
		kind = cvSLProc32
	}
	var syms []byte
	syms = cvRecord(syms, kind, proc[:], &fn.Lines.Name)
	syms = cvRecord(syms, cvSEnd, nil, nil)
	at(len(data) + 8 + 4 + 28) // subsection header, record header, then offset and section
	data = cvSubsection(data, cvSubSymbols, syms)

	var lines, cols []byte
	n := 0
	for _, r := range fn.Lines.Rows {
		if r.Line > cvLineMax {
			continue
		}
		lines = binary.LittleEndian.AppendUint32(lines, r.Off)
		lines = binary.LittleEndian.AppendUint32(lines, r.Line)
		col := r.Col
		if col > cvColumnMax {
			col = 0
		}
		cols = binary.LittleEndian.AppendUint16(cols, uint16(col))
		cols = binary.LittleEndian.AppendUint16(cols, 0)
		n++
	}
	sub := make([]byte, 12, 24+len(lines)+len(cols))
	binary.LittleEndian.PutUint16(sub[6:], cvLinesHaveColumns)
	binary.LittleEndian.PutUint32(sub[8:], size)
	sub = binary.LittleEndian.AppendUint32(sub, file)
	sub = binary.LittleEndian.AppendUint32(sub, uint32(n))
	sub = binary.LittleEndian.AppendUint32(sub, uint32(12+len(lines)+len(cols)))
	sub = append(sub, lines...)
	sub = append(sub, cols...)
	at(len(data) + 8)
	data = cvSubsection(data, cvSubLines, sub)
	return data, relocs
}

// cvRecord appends a symbol record with its fixed body and optional
// NUL-terminated name. It shortens oversized names to a UTF-8 prefix and
// a digest of the full name. An unencodable fixed body writes no record.
func cvRecord(b []byte, kind uint16, body []byte, name *string) []byte {
	const header = 4
	if len(body) > cvRecordMaxSize-header {
		return b
	}
	size := header + len(body)
	var spelling string
	if name != nil {
		spelling = *name
		limit := cvRecordMaxSize - size - 1 // reserve the NUL byte
		if len(spelling) > limit {
			const digestLen = 1 + 2*sha256.Size
			if limit < digestLen {
				return b
			}
			end := limit - digestLen
			for end > 0 && !utf8.RuneStart(spelling[end]) {
				end--
			}
			sum := sha256.Sum256([]byte(spelling))
			spelling = spelling[:end] + "#" + hex.EncodeToString(sum[:])
		}
		size += len(spelling) + 1
	}
	pad := int(alignUp32(uint32(size), 4)) - size
	b = binary.LittleEndian.AppendUint16(b, uint16(size+pad-2))
	b = binary.LittleEndian.AppendUint16(b, kind)
	b = append(b, body...)
	if name != nil {
		b = append(b, spelling...)
		b = append(b, 0)
	}
	return append(b, make([]byte, pad)...)
}

// cvSubsection appends a subsection of kind with data, zero-padded to 4.
func cvSubsection(b []byte, kind uint32, data []byte) []byte {
	b = binary.LittleEndian.AppendUint32(b, kind)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(data)))
	b = append(b, data...)
	return padZeroTo(b, int(alignUp32(uint32(len(b)), 4)))
}

// addDebugS adds a .debug$S section with data and relocs: a COMDAT
// associative with section assoc when assoc is not 0.
func (c *coffBuilder) addDebugS(data []byte, relocs []coffReloc, assoc int16) {
	flags := coffScnCntInitData | coffScnMemDiscardable | coffScnMemRead | coffAlignFlag(4)
	var sel uint8
	if assoc != 0 {
		flags |= coffScnLnkComdat
		sel = coffComdatAssoc
	}
	c.secs = append(c.secs, &coffSection{name: ".debug$S", data: data, flags: flags, relocs: relocs})
	c.addSym(coffSymEntry{
		name:   ".debug$S",
		secNum: int16(len(c.secs)),
		class:  coffSymClassStatic,
		aux:    [][]byte{makeSecAux(uint32(len(data)), uint16(min(len(relocs), 0xFFFF)), assoc, sel)},
	})
}
