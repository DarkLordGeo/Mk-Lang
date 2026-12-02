// Why: a pack emits every const its bodies and globals reach, through
// operands, const and global items and the data relocations between
// consts, and each must be one the object can hold as LLVM codegen holds
// it. On x86_64 Windows a datum aligned over a page needs a section and an
// image alignment of its own (codegen bigStatic), which plain .rdata cannot
// give. A const std.core.IoTable may name functions mono never collected
// (internal/mono/deadio.go); codegen points each such entry at a trap stub
// (deadIoEntry) instead of a function the unit does not hold.
//
// An inline intrinsic has no body: codegen wraps it when it is a value
// (codegen/wrapper.go), so such a pack goes to LLVM too.
//
// What: packEmit.constsReason (the pack-level check over every const the
// pack can emit), fnRefReason (the same check for an RvFnRef),
// inlineIntrinsic, isIoTable, deadIoEntry, constRelocs (the data relocations
// of a const or a var global's value) and deadEntrySym (the pack's stub).
//
// How: constsReason walks the roots codegen's unitConsts walks, restricted
// to the pack, and follows data relocations on an explicit stack; an
// over-page alignment on Windows, a function value naming an inline
// intrinsic (whether or not mono holds a bodiless instance of it), or a
// function value with no instance that is not a dead IoTable entry, sends
// the pack to LLVM. The stub is
// created on first use, so a pack without dead entries is unchanged; its
// name carries the pack's first symbol because the object writers make
// every function linker-global, and it has the standard prologue so the
// shared unwind records describe it.

package native

import (
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// pageBytes is the largest static alignment a COFF image section gets
// without a raised image section alignment.
const pageBytes = 4096

var keyIoTable = types.ItemKey("std.core", "IoTable")

// constsReason is a fallback reason when some const pack p can emit cannot
// be written by this backend, else "".
func (pe *packEmit) constsReason() string {
	seen := map[types.ConstID]bool{}
	var stack []types.ConstID
	push := func(id types.ConstID) {
		if id != types.NoConst && !seen[id] {
			seen[id] = true
			stack = append(stack, id)
		}
	}
	op := func(o *mir.Operand) {
		if o.Kind == mir.OpConst {
			push(o.Const)
		}
	}
	constItem := func(item types.ItemID) {
		if d, ok := pe.items.Get(item).Decl.(*types.ConstDecl); ok && d.HasValue {
			push(d.Value)
		}
	}
	for _, gl := range pe.unit.Globals {
		if gl.Pack != pe.p {
			continue
		}
		switch d := pe.items.Get(gl.Item).Decl.(type) {
		case *types.GlobalDecl:
			if d.HasValue && !d.Extern {
				push(d.Value)
			}
		case *types.ConstDecl:
			if d.HasValue {
				push(d.Value)
			}
		}
	}
	for _, fi := range pe.unit.Packs[pe.p] {
		b := pe.unit.Funcs[fi].Body
		if b == nil {
			continue
		}
		for i := range b.Operands {
			op(&b.Operands[i])
		}
		for i := range b.Args {
			op(&b.Args[i].Operand)
		}
		for bi := range b.Blocks {
			blk := &b.Blocks[bi]
			for si := range blk.Stmts {
				rv := &blk.Stmts[si].Rvalue
				op(&rv.A)
				op(&rv.B)
				if rv.Kind == mir.RvConstRef || rv.Kind == mir.RvGlobalRef {
					constItem(rv.Item)
				}
			}
			t := &blk.Term
			op(&t.On)
			op(&t.Msg)
			op(&t.Callee.Value)
		}
	}
	win := pe.cfg.Target.OS == types.OSWindows
	for len(stack) > 0 {
		cv := pe.consts.Get(stack[len(stack)-1])
		stack = stack[:len(stack)-1]
		if cv == nil {
			continue
		}
		if win && cv.Align > pageBytes {
			return "over-page Windows const alignment"
		}
		io := pe.isIoTable(cv.Type)
		for _, rl := range cv.Relocs {
			switch rl.Kind {
			case types.RelocData:
				push(rl.Data)
			case types.RelocFn:
				if pe.inlineIntrinsic(rl.Fn.Item) {
					return reasonIntrinsicValue
				}
				if _, ok := pe.findFunc(rl.Fn.Item, rl.Fn.Args); !ok && !(io && pe.deadIoEntry(rl)) {
					return "function value without an instance"
				}
			}
		}
	}
	return ""
}

// fnRefReason is a fallback reason when RvFnRef rv of body b names a
// function this backend cannot take the address of, else "".
func (pe *packEmit) fnRefReason(b *mir.Body, rv *mir.Rvalue) string {
	if pe.inlineIntrinsic(rv.Fn.Item) {
		return reasonIntrinsicValue
	}
	if _, ok := pe.findFunc(rv.Fn.Item, b.GenericArgs[rv.Fn.Args.Start:rv.Fn.Args.End()]); !ok {
		return "function value without an instance"
	}
	return ""
}

// isIoTable reports whether t is the named type std.core.IoTable.
func (pe *packEmit) isIoTable(t types.TypeID) bool {
	ty := pe.tt.Get(t)
	return ty.Kind == types.KNamed && pe.items.Get(ty.Item).Key == keyIoTable
}

// reasonIntrinsicValue is the fallback reason of a pack naming an inline
// intrinsic as a fn value.
const reasonIntrinsicValue = "inline intrinsic function value"

// inlineIntrinsic reports whether item is a std intrinsic lowered inline at
// each call (every intrinsic but the support-pack bodies). It has no body,
// and the instance mono may hold of it defines no symbol, so a fn value
// naming it needs LLVM's pack-local wrapper.
func (pe *packEmit) inlineIntrinsic(item types.ItemID) bool {
	it := pe.items.Get(item)
	fd, ok := it.Decl.(*types.FuncDecl)
	return ok && fd.Intrinsic && !supportBodies[it.Key.String()]
}

// deadIoEntry reports whether rl, a relocation of a const IoTable, names a
// function the unit holds no instance of: an entry no instance reads. An
// inline intrinsic is not one (LLVM gives it a wrapper).
func (pe *packEmit) deadIoEntry(rl types.Reloc) bool {
	if rl.Kind != types.RelocFn || pe.inlineIntrinsic(rl.Fn.Item) {
		return false
	}
	_, ok := pe.findFunc(rl.Fn.Item, rl.Fn.Args)
	return !ok
}

// constRelocs is the data relocations of cv's bytes: each data relocation
// to its const's symbol (or to dataSym's, when it is not nil: a var
// global's writable copies, vardata.go), each function relocation to its
// instance, and a dead IoTable entry to the pack's trap stub.
func (pe *packEmit) constRelocs(cv *types.ConstValue, dataSym func(types.Reloc) string) []Reloc {
	io := pe.isIoTable(cv.Type)
	var rels []Reloc
	for _, rl := range cv.Relocs {
		var sym string
		switch {
		case rl.Kind == types.RelocData && dataSym != nil:
			sym = dataSym(rl)
		case rl.Kind == types.RelocData:
			sym = pe.constSym(rl.Data)
		case rl.Kind == types.RelocFn && io && pe.deadIoEntry(rl):
			sym = pe.deadEntrySym()
		case rl.Kind == types.RelocFn:
			sym = pe.unit.Funcs[pe.funcIndex(rl.Fn.Item, rl.Fn.Args)].Symbol
			pe.markExtern(sym)
		default:
			source.ICEf(source.Span{}, "native: relocation kind %d", rl.Kind)
		}
		rels = append(rels, Reloc{Off: rl.Offset, Sym: sym, Kind: RelocAbs64})
	}
	return rels
}

// deadEntrySym is the pack's trap stub, the address of every dead IoTable
// entry: the target's standard prologue, then ud2.
func (pe *packEmit) deadEntrySym() string {
	if pe.deadStub != nil {
		return pe.deadStub.Name
	}
	a := newX64Asm()
	if pe.cfg.Target.OS == types.OSWindows {
		emitWin64Prologue(a)
	} else {
		a.push(RBP)
		a.movRR(RBP, RSP)
	}
	prolog := uint8(a.off())
	a.ud2()
	code, relocs := a.bytes()
	name := "mk.dead.ioentry." + packLabel(pe.unit, pe.p)
	pe.defSyms[name] = true
	pe.deadStub = &FuncSym{Name: name, Code: code, Relocs: relocs, Align: 16, Hidden: true, PrologLen: prolog, HasFrame: true}
	return name
}
