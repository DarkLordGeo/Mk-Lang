// Why: direct native lowering must agree byte for byte with codegen and
// types.Layout on every scalar representation, aggregate offset, ABI slot,
// constant datum relocation, and panic/function site descriptor.
//
// What: packEmit state, scalar/aggregate repr classification (repr, reprOf),
// lowered signature mapping (nativeSig, abiParamLocs, abiRetLocs), const/string
// deduplication (constSym, bytesSym, strLitSym), var global definitions, and
// panic Site / FuncTable FnSite data emitters.
//
// How: memoizes type layouts, signatures, string/const literals, and global
// symbols inside one pack, assigns physical x86-64 Win64/SysV registers and
// stack displacements per abi.Sig, and emits DataSym records into ObjModule.

package native

import (
	"encoding/binary"
	"strconv"
	"strings"

	"mk/internal/abi"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

type reprKind uint8

const (
	rZero reprKind = iota
	rScalar
	rAgg
)

type scalarClass uint8

const (
	sInt scalarClass = iota
	sFloat
	sBool
	sChar
	sTag
	sPtr // &T, mut T: nonnull
	sRaw // *T, fn, ?&T, ?mut T, ?fn
)

type repr struct {
	kind    reprKind
	class   scalarClass
	bytes   int // 1, 2, 4, 8 for scalars
	signed  bool
	size    uint64
	align   uint32
	pointee types.TypeID
	discrs  []uint64
}

type paramLoc struct {
	slot      abi.Slot
	partInReg [4]bool
	gpRegs    [4]Reg
	xmmReg    [4]XMM
	isXMM     [4]bool
	bytes     [4]int
	stkOff    [4]int32 // offset from outgoing RSP at call site, or [rbp+16+stkOff] in callee
	byval     bool
	bvOff     int32 // SysV byval stack offset
}

type nativeSig struct {
	s       abi.Sig
	params  []types.TypeID
	result  types.TypeID
	sret    bool
	sretReg Reg
	pLocs   []paramLoc
	outSize int32 // outgoing stack arg + shadow space required (16-aligned on call)
}

type packEmit struct {
	unit   *Unit
	p      int
	env    Env
	cfg    Config
	tt     *types.Table
	items  *types.Items
	consts *types.ConstTable

	symIdx  map[string]int
	tails   map[types.ItemID]bool
	vals    map[int]bool
	reprs   map[types.TypeID]*repr
	sigs    map[string]*nativeSig
	fnsigs  map[int]*nativeSig
	globals map[types.ItemID]string
	constsM map[types.ConstID]string
	bytesM  map[string]string
	sites   map[siteKey]string
	lazyM   map[string]string

	defSyms map[string]bool
	extSyms map[string]bool
	funcs   []*FuncSym
	data    []*DataSym
	nconst  int

	// varNeed memoizes varNeeds and mutHold holdsMutWord (vardata.go).
	varNeed map[types.ConstID]bool
	mutHold map[types.TypeID]bool
}

type siteKey struct {
	path      string
	line, col uint32
}

func newPackEmit(u *Unit, p int, env Env, cfg Config) *packEmit {
	pe := &packEmit{
		unit:    u,
		p:       p,
		env:     env,
		cfg:     cfg,
		tt:      env.Table(),
		items:   env.Items(),
		consts:  env.Consts(),
		reprs:   map[types.TypeID]*repr{},
		sigs:    map[string]*nativeSig{},
		fnsigs:  map[int]*nativeSig{},
		globals: map[types.ItemID]string{},
		constsM: map[types.ConstID]string{},
		bytesM:  map[string]string{},
		sites:   map[siteKey]string{},
		lazyM:   map[string]string{},
		defSyms: map[string]bool{},
		extSyms: map[string]bool{},
	}
	if u.Lookup == nil {
		pe.symIdx = make(map[string]int, len(u.Funcs))
		for i := range u.Funcs {
			f := &u.Funcs[i]
			if keyCPU(f.Key) != "" {
				continue
			}
			pe.symIdx[argsKey(f.Item, f.Args)] = i
		}
	}
	return pe
}

// findFunc is the Funcs index of item's instance with args, following an
// instance that shares another's body to that body.
func (pe *packEmit) findFunc(item types.ItemID, args []types.GenericArg) (int, bool) {
	var i int
	var ok bool
	if pe.unit.Lookup != nil {
		i, ok = pe.unit.Lookup(item, args)
	} else {
		i, ok = pe.symIdx[argsKey(item, args)]
	}
	if ok && pe.unit.Funcs[i].Alias > 0 {
		i = pe.unit.Funcs[i].Alias - 1
	}
	return i, ok
}

func (pe *packEmit) funcIndex(item types.ItemID, args []types.GenericArg) int {
	if fi, ok := pe.findFunc(item, args); ok {
		return fi
	}
	source.ICEf(source.Span{}, "native: no instance of %s (%d args)", pe.items.Get(item).Key, len(args))
	return -1
}

func (pe *packEmit) layout(t types.TypeID) *types.Layout {
	l := pe.env.Layout(t)
	if l == nil {
		source.ICEf(source.Span{}, "native: no layout for %s", pe.tt.TypeString(t, nil))
	}
	return l
}

func (pe *packEmit) sizeAlign(t types.TypeID) (uint64, uint32) {
	r := pe.reprOf(t)
	return r.size, r.align
}

func (pe *packEmit) reprOf(t types.TypeID) *repr {
	if r, ok := pe.reprs[t]; ok {
		return r
	}
	r := pe.computeRepr(t)
	pe.reprs[t] = r
	return r
}

func (pe *packEmit) computeRepr(t types.TypeID) *repr {
	ty := pe.tt.Get(t)
	sc := func(c scalarClass, bytes int, signed bool) *repr {
		return &repr{kind: rScalar, class: c, bytes: bytes, signed: signed, size: uint64(bytes), align: uint32(bytes)}
	}
	switch ty.Kind {
	case types.KVoid, types.KNever:
		return &repr{kind: rZero, size: 0, align: 1}
	case types.KBool:
		return sc(sBool, 1, false)
	case types.KChar:
		return sc(sChar, 4, false)
	case types.KInt:
		return sc(sInt, int(ty.Bits)/8, ty.Signed)
	case types.KIntPtr:
		return sc(sInt, 8, ty.Signed)
	case types.KFloat:
		if ty.Bits == 32 {
			return sc(sFloat, 4, true)
		}
		return sc(sFloat, 8, true)
	case types.KRef, types.KMut:
		r := sc(sPtr, 8, false)
		r.pointee = ty.Elem
		return r
	case types.KRawPtr, types.KFn:
		return sc(sRaw, 8, false)
	case types.KOptional:
		if types.NicheWord(pe.tt.Kind(ty.Elem)) {
			return sc(sRaw, 8, false)
		}
	case types.KStr, types.KSlice, types.KMutSlice:
		return &repr{kind: rAgg, size: 16, align: 8}
	case types.KParam, types.KSelf, types.KInfer, types.KPoison, types.KNone:
		source.ICEf(source.Span{}, "native: type %s is not concrete", pe.tt.TypeString(t, nil))
	}
	l := pe.layout(t)
	if l.Shape.Size == 0 {
		return &repr{kind: rZero, size: 0, align: max(l.Shape.Align, 1)}
	}
	if ty.Kind == types.KNamed && l.HasTag && l.Tag.Niche && l.Shape.Size == 8 {
		return sc(sRaw, 8, false)
	}
	if ty.Kind == types.KNamed && l.HasTag && !l.Tag.Niche && l.Tag.Offset == 0 &&
		uint64(l.Tag.Size) == l.Shape.Size && len(l.Fields) == 0 {
		if d, ok := pe.items.Get(ty.Item).Decl.(*types.EnumDecl); ok && noPayload(l) {
			signed := d.Tag != types.NoType && pe.tt.Get(d.Tag).Signed
			r := sc(sTag, int(l.Shape.Size), signed)
			r.align = max(l.Shape.Align, 1)
			r.discrs = make([]uint64, len(l.Variants))
			for i, v := range l.Variants {
				r.discrs[i] = v.Discr
			}
			return r
		}
	}
	return &repr{kind: rAgg, size: l.Shape.Size, align: max(l.Shape.Align, 1)}
}

func noPayload(l *types.Layout) bool {
	for _, v := range l.Variants {
		if len(v.Fields) > 0 {
			return false
		}
	}
	return true
}

func (pe *packEmit) fieldsOf(t types.TypeID) []types.FieldLayout {
	l := pe.layout(t)
	if len(l.Fields) == 0 && pe.tt.Kind(t) == types.KErrorSet && len(l.Variants) == 1 {
		return l.Variants[0].Fields
	}
	return l.Fields
}

func (pe *packEmit) fieldNames(t types.TypeID) []string {
	var out []string
	switch ty := pe.tt.Get(t); ty.Kind {
	case types.KRecord:
		for _, f := range ty.Fields {
			out = append(out, pe.tt.Interner().Str(f.Name))
		}
	case types.KNamed:
		if sd, ok := pe.items.Get(ty.Item).Decl.(*types.StructDecl); ok {
			for _, f := range sd.Fields {
				out = append(out, pe.tt.Interner().Str(f.Name))
			}
		}
	}
	return out
}

func (pe *packEmit) errorCode(item types.ItemID) uint32 {
	it := pe.items.Get(item)
	if ed, ok := it.Decl.(*types.ErrorDecl); ok && ed.Code != 0 {
		return ed.Code
	}
	return types.ErrorCode(it.Key)
}

func (pe *packEmit) hookModule() string {
	if pe.cfg.Target.OS == types.OSFreestanding {
		return "std.free"
	}
	return "std.rt"
}

func (pe *packEmit) funcSigOf(fi int) *nativeSig {
	if s, ok := pe.fnsigs[fi]; ok {
		return s
	}
	f := &pe.unit.Funcs[fi]
	var params []types.TypeID
	var result types.TypeID
	fixed, variadic := 0, false
	if f.Body != nil {
		for i := 0; i < int(f.Body.ParamCount); i++ {
			params = append(params, f.Body.Locals[i+1].Type)
		}
		result = f.Body.Locals[mir.ReturnLocal].Type
		fixed = len(params)
	} else {
		fd := pe.items.Get(f.Item).Decl.(*types.FuncDecl)
		for _, p := range fd.Sig.Params {
			params = append(params, p.Type)
		}
		result = fd.Sig.ReturnType(pe.tt)
		fixed, variadic = len(params), fd.Sig.Variadic
	}
	var ns *nativeSig
	if pe.internalABI(fi) {
		ns = pe.lowerSigInternal(params, result)
	} else {
		ns = pe.lowerSig(params, fixed, variadic, result)
	}
	pe.fnsigs[fi] = ns
	return ns
}

func (pe *packEmit) lowerSig(params []types.TypeID, fixed int, variadic bool, result types.TypeID) *nativeSig {
	k := sigKey(params, fixed, variadic, result)
	if s, ok := pe.sigs[k]; ok {
		return s
	}
	s := abi.Lower(pe.tt, pe.env.Layout, pe.cfg.Target, params, fixed, variadic, result)
	ns := pe.layoutABI(s, params, result)
	pe.sigs[k] = ns
	return ns
}

func (pe *packEmit) lowerSigInternal(params []types.TypeID, result types.TypeID) *nativeSig {
	k := "i" + sigKey(params, len(params), false, result)
	if s, ok := pe.sigs[k]; ok {
		return s
	}
	s := abi.LowerInternal(pe.tt, pe.env.Layout, pe.cfg.Target, params, result)
	ns := pe.layoutABI(s, params, result)
	pe.sigs[k] = ns
	return ns
}

func sigKey(params []types.TypeID, fixed int, variadic bool, result types.TypeID) string {
	var b strings.Builder
	b.Grow(16 + len(params)*4)
	for _, p := range params {
		b.WriteString(strconv.FormatUint(uint64(p), 10))
		b.WriteByte(',')
	}
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(fixed))
	if variadic {
		b.WriteByte('v')
	}
	b.WriteByte('=')
	b.WriteString(strconv.FormatUint(uint64(result), 10))
	return b.String()
}

var (
	winGPRegs  = [4]Reg{RCX, RDX, R8, R9}
	winXMMRegs = [4]XMM{XMM0, XMM1, XMM2, XMM3}
	sysvGPRegs = [6]Reg{RDI, RSI, RDX, RCX, R8, R9}
)

func (pe *packEmit) layoutABI(s abi.Sig, params []types.TypeID, result types.TypeID) *nativeSig {
	ns := &nativeSig{s: s, params: params, result: result, pLocs: make([]paramLoc, len(s.Params))}
	win := pe.cfg.Target.OS == types.OSWindows
	if win {
		pos := 0
		if s.Ret.Kind == abi.Indirect {
			ns.sret = true
			ns.sretReg = winGPRegs[0]
			pos = 1
		}
		stkOff := int32(32)
		for i, sl := range s.Params {
			loc := paramLoc{slot: sl}
			switch sl.Kind {
			case abi.Ignore:
			case abi.Indirect:
				if pos < 4 {
					loc.partInReg[0] = true
					loc.gpRegs[0] = winGPRegs[pos]
				} else {
					loc.stkOff[0] = stkOff
					stkOff += 8
				}
				loc.bytes[0] = 8
				pos++
			case abi.Direct:
				for pi, part := range sl.Parts {
					isFP := part.Class == types.RegFloat || part.Class == types.RegVector
					loc.isXMM[pi] = isFP
					loc.bytes[pi] = int(part.Bytes)
					if pos < 4 {
						loc.partInReg[pi] = true
						if isFP {
							loc.xmmReg[pi] = winXMMRegs[pos]
						} else {
							loc.gpRegs[pi] = winGPRegs[pos]
						}
					} else {
						loc.stkOff[pi] = stkOff
						stkOff += 8
					}
					pos++
				}
			}
			ns.pLocs[i] = loc
		}
		ns.outSize = alignUp32Signed(stkOff, 16)
		return ns
	}
	// System V AMD64 ABI.
	gp, sse := 0, 0
	if s.Ret.Kind == abi.Indirect {
		ns.sret = true
		ns.sretReg = sysvGPRegs[0]
		gp = 1
	}
	stkOff := int32(0)
	for i, sl := range s.Params {
		loc := paramLoc{slot: sl}
		switch sl.Kind {
		case abi.Ignore:
		case abi.Indirect:
			if sl.Byval {
				al := int32(max(sl.Align, 8))
				stkOff = alignUp32Signed(stkOff, al)
				loc.byval = true
				loc.bvOff = stkOff
				stkOff += alignUp32Signed(int32(max(sl.Size, 1)), 8)
			} else {
				loc.bytes[0] = 8
				if gp < 6 {
					loc.partInReg[0] = true
					loc.gpRegs[0] = sysvGPRegs[gp]
					gp++
				} else {
					loc.stkOff[0] = stkOff
					stkOff += 8
				}
			}
		case abi.Direct:
			needGP, needSSE := 0, 0
			for _, part := range sl.Parts {
				if part.Class == types.RegFloat || part.Class == types.RegVector {
					needSSE++
				} else {
					needGP++
				}
			}
			if gp+needGP <= 6 && sse+needSSE <= 8 {
				for pi, part := range sl.Parts {
					loc.partInReg[pi] = true
					loc.bytes[pi] = int(part.Bytes)
					if part.Class == types.RegFloat || part.Class == types.RegVector {
						loc.isXMM[pi] = true
						loc.xmmReg[pi] = XMM(sse)
						sse++
					} else {
						loc.gpRegs[pi] = sysvGPRegs[gp]
						gp++
					}
				}
			} else {
				for pi, part := range sl.Parts {
					loc.bytes[pi] = int(part.Bytes)
					if part.Class == types.RegFloat || part.Class == types.RegVector {
						loc.isXMM[pi] = true
					}
					loc.stkOff[pi] = stkOff
					stkOff += 8
				}
			}
		}
		ns.pLocs[i] = loc
	}
	ns.outSize = alignUp32Signed(stkOff, 16)
	return ns
}

func alignUp32Signed(v, a int32) int32 {
	if a <= 1 {
		return v
	}
	m := a - 1
	return (v + m) &^ m
}

func (pe *packEmit) symRelocKind(sym string) RelocKind {
	if pe.defSyms[sym] || pe.cfg.Target.OS == types.OSWindows {
		return RelocPC32
	}
	// On Linux PIE, hidden Mk symbols resolve directly via PC32, while external C
	// symbols may live in shared libraries and use GOT-relative loads.
	if strings.HasPrefix(sym, "mk.") {
		return RelocPC32
	}
	return RelocGOTPCREL
}

func (pe *packEmit) markExtern(sym string) {
	if !pe.defSyms[sym] {
		pe.extSyms[sym] = true
	}
}

func (pe *packEmit) bytesSym(b []byte) string {
	key := string(b)
	if sym, ok := pe.bytesM[key]; ok {
		return sym
	}
	pe.nconst++
	sym := "mk.s." + strconv.Itoa(pe.nconst)
	cp := append([]byte(nil), b...)
	pe.defSyms[sym] = true
	pe.data = append(pe.data, &DataSym{Name: sym, Bytes: cp, Align: 1, Hidden: true})
	pe.bytesM[key] = sym
	return sym
}

func (pe *packEmit) constSym(id types.ConstID) string {
	if sym, ok := pe.constsM[id]; ok {
		return sym
	}
	cv := pe.consts.Get(id)
	pe.nconst++
	sym := "mk.c." + strconv.Itoa(pe.nconst)
	pe.defSyms[sym] = true
	pe.constsM[id] = sym

	raw := make([]byte, max(len(cv.Bytes), 1))
	copy(raw, pe.nonnullBytes(cv))
	var rels []Reloc
	for _, r := range cv.Relocs {
		switch r.Kind {
		case types.RelocData:
			tgt := pe.constSym(r.Data)
			rels = append(rels, Reloc{Off: r.Offset, Sym: tgt, Kind: RelocAbs64})
		case types.RelocFn:
			fi := pe.funcIndex(r.Fn.Item, r.Fn.Args)
			tgt := pe.unit.Funcs[fi].Symbol
			pe.markExtern(tgt)
			rels = append(rels, Reloc{Off: r.Offset, Sym: tgt, Kind: RelocAbs64})
		}
	}
	pe.data = append(pe.data, &DataSym{Name: sym, Bytes: raw, Relocs: rels, Align: max(cv.Align, 1), Hidden: true})
	return sym
}

func (pe *packEmit) strLitSym(s string) string {
	bSym := pe.bytesSym([]byte(s))
	pe.nconst++
	sym := "mk.c.s" + strconv.Itoa(pe.nconst)
	buf := make([]byte, 16)
	binary.LittleEndian.PutUint64(buf[8:], uint64(len(s)))
	pe.defSyms[sym] = true
	pe.data = append(pe.data, &DataSym{
		Name:   sym,
		Bytes:  buf,
		Relocs: []Reloc{{Off: 0, Sym: bSym, Kind: RelocAbs64}},
		Align:  8,
		Hidden: true,
	})
	return sym
}

func (pe *packEmit) siteRowSym(sp source.Span, fallbackName string) (sym string) {
	k := siteKey{}
	if sp.File.IsValid() {
		k.path = pe.env.Path(sp.File)
		lc := pe.env.LineCol(source.Pos{File: sp.File, Off: sp.Start})
		k.line, k.col = lc.Line, lc.Col
	}
	if s, ok := pe.sites[k]; ok {
		return s
	}
	pSym := pe.bytesSym([]byte(k.path))
	buf := make([]byte, 24)
	binary.LittleEndian.PutUint64(buf[8:], uint64(len(k.path)))
	binary.LittleEndian.PutUint32(buf[16:], k.line)
	binary.LittleEndian.PutUint32(buf[20:], k.col)
	pe.defSyms[fallbackName] = true
	pe.sites[k] = fallbackName
	pe.data = append(pe.data, &DataSym{
		Name:   fallbackName,
		Bytes:  buf,
		Relocs: []Reloc{{Off: 0, Sym: pSym, Kind: RelocAbs64}},
		Align:  8,
		Hidden: true,
	})
	return fallbackName
}

func (pe *packEmit) fnSiteSym(sp source.Span, name, sym string) string {
	path := pe.env.Path(sp.File)
	lc := pe.env.LineCol(source.Pos{File: sp.File, Off: sp.Start})
	pSym := pe.bytesSym([]byte(path))
	buf := make([]byte, 28+len(name))
	binary.LittleEndian.PutUint64(buf[8:], uint64(len(path)))
	binary.LittleEndian.PutUint32(buf[16:], lc.Line)
	binary.LittleEndian.PutUint32(buf[20:], lc.Col)
	binary.LittleEndian.PutUint32(buf[24:], uint32(len(name)))
	copy(buf[28:], name)
	pe.defSyms[sym] = true
	pe.data = append(pe.data, &DataSym{
		Name:   sym,
		Bytes:  buf,
		Relocs: []Reloc{{Off: 0, Sym: pSym, Kind: RelocAbs64}},
		Align:  8,
		Hidden: true,
	})
	return sym
}

func (pe *packEmit) globalSym(item types.ItemID) string {
	if s, ok := pe.globals[item]; ok {
		return s
	}
	it := pe.items.Get(item)
	switch d := it.Decl.(type) {
	case *types.ConstDecl:
		s := pe.constSym(d.Value)
		pe.globals[item] = s
		return s
	case *types.GlobalDecl:
		if d.Extern {
			name := externSymbolName(it.Key)
			pe.extSyms[name] = true
			pe.globals[item] = name
			return name
		}
		sym := "mk." + it.Key.String()
		for _, gl := range pe.unit.Globals {
			if gl.Item != item {
				continue
			}
			if gl.Pack == pe.p {
				pe.defineVarGlobal(sym, d)
			} else {
				pe.extSyms[sym] = true
			}
			pe.globals[item] = sym
			return sym
		}
	}
	source.ICEf(it.Span, "native: %s is not a global", it.Key)
	return ""
}

func (pe *packEmit) defineVarGlobal(sym string, d *types.GlobalDecl) {
	pe.defSyms[sym] = true
	r := pe.reprOf(d.Type)
	sz := max(r.size, 1)
	if !d.HasValue {
		pe.data = append(pe.data, &DataSym{Name: sym, Align: r.align, Writable: true, Hidden: true, BSS: true, BSSSize: sz})
		return
	}
	cv := pe.consts.Get(d.Value)
	raw := make([]byte, sz)
	copy(raw, pe.nonnullBytes(cv))
	var rels []Reloc
	muts := pe.mutWords(cv)
	for _, rl := range cv.Relocs {
		switch rl.Kind {
		case types.RelocData: // a pointee that may be written gets a copy (vardata.go)
			rels = append(rels, Reloc{Off: rl.Offset, Sym: pe.varRelocSym(rl, muts), Kind: RelocAbs64})
		case types.RelocFn:
			fi := pe.funcIndex(rl.Fn.Item, rl.Fn.Args)
			tgt := pe.unit.Funcs[fi].Symbol
			pe.markExtern(tgt)
			rels = append(rels, Reloc{Off: rl.Offset, Sym: tgt, Kind: RelocAbs64})
		}
	}
	pe.data = append(pe.data, &DataSym{Name: sym, Bytes: raw, Relocs: rels, Align: r.align, Writable: true, Hidden: true})
}

func externSymbolName(k types.Key) string {
	s := k.String()
	if i := strings.LastIndexAny(s, ".:"); i >= 0 {
		return s[i+1:]
	}
	return s
}
