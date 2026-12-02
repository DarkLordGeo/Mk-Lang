// Why: on x86_64-windows the direct dev backend writes PE/COFF relocatable
// object files (.o/.obj) directly in Go so packs compile without clang.
//
// What: buildCOFF turns an ObjModule into valid COFF-x86-64 bytes with COMDAT
// per-function .text sections, associative .mkfn$M FuncRow descriptors, Win64
// .pdata/.xdata unwind metadata, CodeView line tables in .debug$S
// (codeview.go), .rdata/.data/.bss sections, relocations, and COFF
// symbol/string tables; a pack over 32,767 sections is an error (the caller
// falls back).
//
// How: assigns each function its own COMDAT .text section plus associative
// .mkfn$M, .pdata and .debug$S sections (so /OPT:REF keeps rows, unwind data
// and line tables tied to live functions; a file-local function's section is
// a static COMDAT of selection any), shares one UNWIND_INFO in .xdata
// (win64UnwindInfo: the fixed prologue's RBP, RDI and RSI pushes and RBP
// frame), packs
// data sections and relocations deterministically, and serializes little-endian
// COFF headers.

package native

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strconv"
)

const (
	coffMachineAMD64 = 0x8664

	coffScnCntCode     uint32 = 0x00000020
	coffScnCntInitData uint32 = 0x00000040
	coffScnCntUninit   uint32 = 0x00000080
	coffScnLnkComdat   uint32 = 0x00001000
	coffScnLnkNRelOvfl uint32 = 0x01000000
	coffScnMemExecute  uint32 = 0x20000000
	coffScnMemRead     uint32 = 0x40000000
	coffScnMemWrite    uint32 = 0x80000000

	coffRelAddr64   uint16 = 0x0001
	coffRelAddr32NB uint16 = 0x0003
	coffRelRel32    uint16 = 0x0004

	coffSymClassExternal uint8  = 2
	coffSymClassStatic   uint8  = 3
	coffSymTypeFunc      uint16 = 0x20

	coffComdatNoDup uint8 = 1
	coffComdatAny   uint8 = 2
	coffComdatAssoc uint8 = 5

	coffMaxSections = 0x7FFF
)

type coffReloc struct {
	off uint32
	sym uint32
	typ uint16
}

type coffSection struct {
	name    string
	data    []byte
	bssSize uint32
	flags   uint32
	relocs  []coffReloc
	rawPtr  uint32
	relPtr  uint32
}

type coffSymEntry struct {
	name   string
	val    uint32
	secNum int16
	typ    uint16
	class  uint8
	aux    [][]byte // each 18 bytes
}

type coffBuilder struct {
	secs   []*coffSection
	syms   []coffSymEntry
	symIdx map[string]uint32
	str    []byte // starts with 4-byte length placeholder
}

func newCoffBuilder() *coffBuilder {
	return &coffBuilder{
		symIdx: make(map[string]uint32),
		str:    make([]byte, 4),
	}
}

func (c *coffBuilder) addString(s string) uint32 {
	off := uint32(len(c.str))
	c.str = append(c.str, s...)
	c.str = append(c.str, 0)
	return off
}

func (c *coffBuilder) addSym(e coffSymEntry) uint32 {
	idx := uint32(len(c.syms))
	c.syms = append(c.syms, e)
	for range e.aux {
		c.syms = append(c.syms, coffSymEntry{class: 255}) // placeholder slot for aux record
	}
	return idx
}

func (c *coffBuilder) ensureExtern(name string) uint32 {
	if idx, ok := c.symIdx[name]; ok {
		return idx
	}
	idx := c.addSym(coffSymEntry{name: name, secNum: 0, class: coffSymClassExternal})
	c.symIdx[name] = idx
	return idx
}

func coffAlignFlag(align uint32) uint32 {
	switch {
	case align <= 1:
		return 0x00100000
	case align <= 2:
		return 0x00200000
	case align <= 4:
		return 0x00300000
	case align <= 8:
		return 0x00400000
	case align <= 16:
		return 0x00500000
	case align <= 32:
		return 0x00600000
	case align <= 64:
		return 0x00700000
	case align <= 128:
		return 0x00800000
	case align <= 256:
		return 0x00900000
	case align <= 512:
		return 0x00A00000
	case align <= 1024:
		return 0x00B00000
	case align <= 2048:
		return 0x00C00000
	default:
		return 0x00D00000 // 4096
	}
}

func makeSecAux(length uint32, nrel uint16, assocSec int16, sel uint8) []byte {
	aux := make([]byte, 18)
	binary.LittleEndian.PutUint32(aux[0:], length)
	binary.LittleEndian.PutUint16(aux[4:], nrel)
	binary.LittleEndian.PutUint16(aux[12:], uint16(assocSec))
	aux[14] = sel
	return aux
}

// buildCOFF serializes mod into a COFF x86-64 object file.
func buildCOFF(mod *ObjModule) ([]byte, error) {
	c := newCoffBuilder()

	// Pre-populate static/data layout into .rdata, .data, and .bss.
	type dataPlace struct {
		secIdx int
		off    uint32
		ds     *DataSym
	}
	var roBuf, rwBuf []byte
	var roAlign, rwAlign, bssAlign uint32 = 16, 16, 16
	var bssSize uint32
	var roRelocs, rwRelocs []Reloc
	var places []dataPlace

	for _, ds := range mod.Data {
		if ds.Extern {
			continue
		}
		al := max(ds.Align, 1)
		if al > pageBytes {
			// lld-link places a section at a multiple of the image's section
			// alignment only, a page here; LLVM codegen gives such a datum a
			// section of its own (bigStatic).
			return nil, fmt.Errorf("over-page Windows static alignment: %s aligned %d", ds.Name, al)
		}
		if ds.Writable && ds.BSS {
			if al > bssAlign {
				bssAlign = al
			}
			bssSize = alignUp32(bssSize, al)
			places = append(places, dataPlace{secIdx: 2, off: bssSize, ds: ds})
			bssSize += uint32(max(ds.BSSSize, 1))
			continue
		}
		if ds.Writable {
			if al > rwAlign {
				rwAlign = al
			}
			off := alignUp32(uint32(len(rwBuf)), al)
			rwBuf = padZeroTo(rwBuf, int(off))
			rwBuf = append(rwBuf, ds.Bytes...)
			for _, r := range ds.Relocs {
				rwRelocs = append(rwRelocs, Reloc{Off: off + r.Off, Sym: r.Sym, Kind: r.Kind, Addend: r.Addend})
			}
			places = append(places, dataPlace{secIdx: 1, off: off, ds: ds})
			continue
		}
		if al > roAlign {
			roAlign = al
		}
		off := alignUp32(uint32(len(roBuf)), al)
		roBuf = padZeroTo(roBuf, int(off))
		roBuf = append(roBuf, ds.Bytes...)
		for _, r := range ds.Relocs {
			roRelocs = append(roRelocs, Reloc{Off: off + r.Off, Sym: r.Sym, Kind: r.Kind, Addend: r.Addend})
		}
		places = append(places, dataPlace{secIdx: 0, off: off, ds: ds})
	}

	roSecNum, rwSecNum, bssSecNum := int16(0), int16(0), int16(0)
	if len(roBuf) > 0 {
		c.secs = append(c.secs, &coffSection{
			name:  ".rdata",
			data:  roBuf,
			flags: coffScnCntInitData | coffScnMemRead | coffAlignFlag(roAlign),
		})
		roSecNum = int16(len(c.secs))
		c.addSym(coffSymEntry{name: ".rdata", secNum: roSecNum, class: coffSymClassStatic, aux: [][]byte{makeSecAux(uint32(len(roBuf)), 0, 0, 0)}})
	}
	if len(rwBuf) > 0 {
		c.secs = append(c.secs, &coffSection{
			name:  ".data",
			data:  rwBuf,
			flags: coffScnCntInitData | coffScnMemRead | coffScnMemWrite | coffAlignFlag(rwAlign),
		})
		rwSecNum = int16(len(c.secs))
		c.addSym(coffSymEntry{name: ".data", secNum: rwSecNum, class: coffSymClassStatic, aux: [][]byte{makeSecAux(uint32(len(rwBuf)), 0, 0, 0)}})
	}
	if bssSize > 0 {
		c.secs = append(c.secs, &coffSection{
			name:    ".bss",
			bssSize: bssSize,
			flags:   coffScnCntUninit | coffScnMemRead | coffScnMemWrite | coffAlignFlag(bssAlign),
		})
		bssSecNum = int16(len(c.secs))
		c.addSym(coffSymEntry{name: ".bss", secNum: bssSecNum, class: coffSymClassStatic, aux: [][]byte{makeSecAux(bssSize, 0, 0, 0)}})
	}

	// Register data symbols.
	for _, pl := range places {
		var secNum int16
		switch pl.secIdx {
		case 0:
			secNum = roSecNum
		case 1:
			secNum = rwSecNum
		case 2:
			secNum = bssSecNum
		}
		// COFF has no symbol visibility: Hidden (not exported from a DLL)
		// is still linker-global. Only pack-private read-only data (string
		// bytes, constants, site rows, whose names repeat across packs) is
		// file-local; a writable datum is a var global, which other packs
		// reference by name.
		class := coffSymClassExternal
		if pl.ds.Hidden && !pl.ds.Export && !pl.ds.Writable {
			class = coffSymClassStatic
		}
		idx := c.addSym(coffSymEntry{name: pl.ds.Name, val: pl.off, secNum: secNum, class: class})
		c.symIdx[pl.ds.Name] = idx
	}

	// Emit the shared .xdata UNWIND_INFO of the fixed Win64 prologue if any
	// functions exist.
	var xdataSym uint32
	if len(mod.Funcs) > 0 {
		xdata := win64UnwindInfo()
		c.secs = append(c.secs, &coffSection{
			name:  ".xdata",
			data:  xdata,
			flags: coffScnCntInitData | coffScnMemRead | coffAlignFlag(4),
		})
		xSecNum := int16(len(c.secs))
		xdataSym = c.addSym(coffSymEntry{name: ".xdata", secNum: xSecNum, class: coffSymClassStatic, aux: [][]byte{makeSecAux(uint32(len(xdata)), 0, 0, 0)}})
	}

	// Emit each function's COMDAT .text section, symbol, associative .mkfn$M, and associative .pdata.
	type fnSecInfo struct {
		fn     *FuncSym
		sec    *coffSection
		secNum int16
		symIdx uint32
		rowSec *coffSection
		pdata  *coffSection
	}
	var fnSecs []fnSecInfo
	for i, fn := range mod.Funcs {
		al := max(fn.Align, 16)
		sec := &coffSection{
			name:  ".text",
			data:  fn.Code,
			flags: coffScnCntCode | coffScnMemExecute | coffScnMemRead | coffScnLnkComdat | coffAlignFlag(al),
		}
		c.secs = append(c.secs, sec)
		textSecNum := int16(len(c.secs))
		nrel := uint16(min(len(fn.Relocs), 0xFFFF))
		// A file-local function is a static COMDAT leader with selection
		// any, as clang emits an internal function in a comdat: the linker
		// never matches it with another object's symbol of the same name.
		sel, fnClass := coffComdatNoDup, coffSymClassExternal
		if fn.Local {
			sel, fnClass = coffComdatAny, coffSymClassStatic
		}
		c.addSym(coffSymEntry{
			name:   ".text",
			secNum: textSecNum,
			class:  coffSymClassStatic,
			aux:    [][]byte{makeSecAux(uint32(len(fn.Code)), nrel, 0, sel)},
		})
		fnSymIdx := c.addSym(coffSymEntry{
			name:   fn.Name,
			secNum: textSecNum,
			typ:    coffSymTypeFunc,
			class:  fnClass,
		})
		c.symIdx[fn.Name] = fnSymIdx

		var rowSec, pdataSec *coffSection
		if fn.RowSym != "" {
			rowBytes := make([]byte, 24)
			binary.LittleEndian.PutUint32(rowBytes[16:], fn.RowKind)
			rowSec = &coffSection{
				name:  ".mkfn$M",
				data:  rowBytes,
				flags: coffScnCntInitData | coffScnMemRead | coffScnLnkComdat | coffAlignFlag(8),
			}
			c.secs = append(c.secs, rowSec)
			rowSecNum := int16(len(c.secs))
			rowRelN := uint16(1)
			if fn.SiteSym != "" {
				rowRelN = 2
			}
			c.addSym(coffSymEntry{
				name:   ".mkfn$M",
				secNum: rowSecNum,
				class:  coffSymClassStatic,
				aux:    [][]byte{makeSecAux(24, rowRelN, textSecNum, coffComdatAssoc)},
			})
			c.addSym(coffSymEntry{
				name:   fmt.Sprintf(".Lmkfn_%d", i),
				secNum: rowSecNum,
				class:  coffSymClassStatic,
			})
		}
		if fn.HasFrame {
			pdata := make([]byte, 12)
			binary.LittleEndian.PutUint32(pdata[4:], uint32(len(fn.Code)))
			pdataSec = &coffSection{
				name:  ".pdata",
				data:  pdata,
				flags: coffScnCntInitData | coffScnMemRead | coffScnLnkComdat | coffAlignFlag(4),
			}
			c.secs = append(c.secs, pdataSec)
			pSecNum := int16(len(c.secs))
			c.addSym(coffSymEntry{
				name:   ".pdata",
				secNum: pSecNum,
				class:  coffSymClassStatic,
				aux:    [][]byte{makeSecAux(12, 3, textSecNum, coffComdatAssoc)},
			})
			c.addSym(coffSymEntry{
				name:   fmt.Sprintf(".Lpdata_%d", i),
				secNum: pSecNum,
				class:  coffSymClassStatic,
			})
		}
		fnSecs = append(fnSecs, fnSecInfo{fn: fn, sec: sec, secNum: textSecNum, symIdx: fnSymIdx, rowSec: rowSec, pdata: pdataSec})
	}
	cvFns := make([]cvFunc, len(fnSecs))
	for i, info := range fnSecs {
		cvFns[i] = cvFunc{fn: info.fn, textSec: info.secNum, sym: info.symIdx}
	}
	c.addCodeView(cvFns) // codeview.go
	if len(c.secs) > coffMaxSections {
		// A symbol's section number is a signed 16-bit field.
		return nil, fmt.Errorf("pack needs %d COFF sections, over %d", len(c.secs), coffMaxSections)
	}

	// Resolve relocations across data, code, rows, and pdata.
	addDataRelocs := func(sec *coffSection, rs []Reloc) {
		for _, r := range rs {
			if r.Kind != RelocAbs64 {
				continue
			}
			sec.relocs = append(sec.relocs, coffReloc{off: r.Off, sym: c.ensureExtern(r.Sym), typ: coffRelAddr64})
		}
	}
	if roSecNum != 0 {
		addDataRelocs(c.secs[roSecNum-1], roRelocs)
	}
	if rwSecNum != 0 {
		addDataRelocs(c.secs[rwSecNum-1], rwRelocs)
	}
	for _, info := range fnSecs {
		for _, r := range info.fn.Relocs {
			sym := c.ensureExtern(r.Sym)
			typ := coffRelRel32
			if r.Kind == RelocAbs64 {
				typ = coffRelAddr64
			}
			info.sec.relocs = append(info.sec.relocs, coffReloc{off: r.Off, sym: sym, typ: typ})
		}
		if info.rowSec != nil {
			info.rowSec.relocs = append(info.rowSec.relocs, coffReloc{off: 0, sym: info.symIdx, typ: coffRelAddr64})
			if info.fn.SiteSym != "" {
				info.rowSec.relocs = append(info.rowSec.relocs, coffReloc{off: 8, sym: c.ensureExtern(info.fn.SiteSym), typ: coffRelAddr64})
			}
		}
		if info.pdata != nil {
			info.pdata.relocs = append(info.pdata.relocs,
				coffReloc{off: 0, sym: info.symIdx, typ: coffRelAddr32NB},
				coffReloc{off: 4, sym: info.symIdx, typ: coffRelAddr32NB},
				coffReloc{off: 8, sym: xdataSym, typ: coffRelAddr32NB},
			)
		}
	}
	// Ensure any explicit externs not yet referenced exist deterministically.
	var extNames []string
	for name := range mod.Externs {
		extNames = append(extNames, name)
	}
	sort.Strings(extNames)
	for _, name := range extNames {
		c.ensureExtern(name)
	}

	// Build section raw offsets, relocation offsets, and string table.
	hdrSize := uint32(20 + 40*len(c.secs))
	cur := hdrSize
	for _, sec := range c.secs {
		if sec.bssSize != 0 || len(sec.data) == 0 {
			sec.rawPtr = 0
		} else {
			cur = alignUp32(cur, 4)
			sec.rawPtr = cur
			cur += uint32(len(sec.data))
		}
		if len(sec.relocs) > 0 {
			if len(sec.relocs) >= 0xFFFF {
				sec.flags |= coffScnLnkNRelOvfl
			}
			cur = alignUp32(cur, 4)
			sec.relPtr = cur
			n := len(sec.relocs)
			if n >= 0xFFFF {
				n++
			}
			cur += uint32(n * 10)
		}
	}
	symTableOff := alignUp32(cur, 4)

	// Populate long section names and symbol names into COFF string table.
	type secHdr struct {
		name [8]byte
		size uint32
	}
	secHdrs := make([]secHdr, len(c.secs))
	for i, sec := range c.secs {
		if len(sec.name) <= 8 {
			copy(secHdrs[i].name[:], sec.name)
		} else {
			off := c.addString(sec.name)
			tag := "/" + strconv.FormatUint(uint64(off), 10)
			copy(secHdrs[i].name[:], tag)
		}
		if sec.bssSize != 0 {
			secHdrs[i].size = sec.bssSize
		} else {
			secHdrs[i].size = uint32(len(sec.data))
		}
	}
	symBytes := make([]byte, 0, len(c.syms)*18)
	for _, sy := range c.syms {
		if sy.class == 255 {
			continue
		}
		rec := make([]byte, 18)
		if len(sy.name) <= 8 {
			copy(rec[:8], sy.name)
		} else {
			off := c.addString(sy.name)
			binary.LittleEndian.PutUint32(rec[4:], off)
		}
		binary.LittleEndian.PutUint32(rec[8:], sy.val)
		binary.LittleEndian.PutUint16(rec[12:], uint16(sy.secNum))
		binary.LittleEndian.PutUint16(rec[14:], sy.typ)
		rec[16] = sy.class
		rec[17] = byte(len(sy.aux))
		symBytes = append(symBytes, rec...)
		for _, ax := range sy.aux {
			symBytes = append(symBytes, ax...)
		}
	}
	binary.LittleEndian.PutUint32(c.str[:4], uint32(len(c.str)))

	// Serialize the full COFF byte slice.
	total := int(symTableOff) + len(symBytes) + len(c.str)
	out := make([]byte, 0, total)
	fh := make([]byte, 20)
	binary.LittleEndian.PutUint16(fh[0:], coffMachineAMD64)
	binary.LittleEndian.PutUint16(fh[2:], uint16(len(c.secs)))
	binary.LittleEndian.PutUint32(fh[8:], symTableOff)
	binary.LittleEndian.PutUint32(fh[12:], uint32(len(c.syms)))
	out = append(out, fh...)

	for i, sec := range c.secs {
		sh := make([]byte, 40)
		copy(sh[0:8], secHdrs[i].name[:])
		binary.LittleEndian.PutUint32(sh[16:], secHdrs[i].size)
		binary.LittleEndian.PutUint32(sh[20:], sec.rawPtr)
		binary.LittleEndian.PutUint32(sh[24:], sec.relPtr)
		nrel := uint16(len(sec.relocs))
		if len(sec.relocs) >= 0xFFFF {
			nrel = 0xFFFF
		}
		binary.LittleEndian.PutUint16(sh[32:], nrel)
		binary.LittleEndian.PutUint32(sh[36:], sec.flags)
		out = append(out, sh...)
	}

	for _, sec := range c.secs {
		if sec.rawPtr != 0 {
			out = padZeroTo(out, int(sec.rawPtr))
			out = append(out, sec.data...)
		}
		if sec.relPtr != 0 {
			out = padZeroTo(out, int(sec.relPtr))
			if len(sec.relocs) >= 0xFFFF {
				var ov [10]byte
				binary.LittleEndian.PutUint32(ov[0:], uint32(len(sec.relocs)+1))
				out = append(out, ov[:]...)
			}
			for _, r := range sec.relocs {
				var rr [10]byte
				binary.LittleEndian.PutUint32(rr[0:], r.off)
				binary.LittleEndian.PutUint32(rr[4:], r.sym)
				binary.LittleEndian.PutUint16(rr[8:], r.typ)
				out = append(out, rr[:]...)
			}
		}
	}
	out = padZeroTo(out, int(symTableOff))
	out = append(out, symBytes...)
	out = append(out, c.str...)
	return out, nil
}

func alignUp32(v, align uint32) uint32 {
	if align <= 1 {
		return v
	}
	m := align - 1
	return (v + m) &^ m
}

func padZeroTo(b []byte, n int) []byte {
	if len(b) >= n {
		return b
	}
	return append(b, make([]byte, n-len(b))...)
}
