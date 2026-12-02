// Why: a function's ABI is chosen separately by every pack, native or LLVM,
// so the native set of functions some pack uses as values (valueFns) must
// read exactly the places the LLVM backend's walk (codegen
// walkPackConstsRefs) reads: one place more or less gives a function the
// internal ABI in one pack and the C ABI in another.
//
// What: TestNativeValueFnsEveryPlace.
//
// How: one row per place walkPackConstsRefs reads a const or a function
// reference (statement operands A and B, RvFnRef, RvConstRef and
// RvGlobalRef of a valued const, a switch's On, a panic's Msg, a value
// callee, an aggregate's operand pool, a call's argument pool, asm in,
// const and sym operands, var and section const values, a const reached
// through a data relocation), each naming PredShared (whose body is Pred)
// or Pred from a body or global in pack 1 while Pred is called directly
// from pack 0; plus rows for places the walk does not read (a plain const
// global, a var global no Unit.Globals entry lists, a const with no value,
// a const whose relocations reach no function, a direct call). Each row
// checks Pred's internal ABI from both packs, with and without
// Unit.Lookup, for Windows and Linux, and that pack 0 still emits.

package native

import (
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// valuePlace adds one reference to the unit: body (when set) is a pack-1
// body's reference, global (when set) a Unit.Globals entry in pack 1.
type valuePlace struct {
	name     string
	body     func(s *sharedUnit, f *fnb)
	global   func(s *sharedUnit) Global
	internal bool // Pred keeps the internal ABI
}

// namedConst is a const item of the fn type naming PredShared, without a
// value when !valued.
func (s *sharedUnit) namedConst(name string, valued bool) types.ItemID {
	d := &types.ConstDecl{Type: s.fnT}
	if valued {
		d.Value, d.HasValue = s.fnConst(), true
	}
	return s.e.item(name, types.KindConst, d)
}

// viaData is a const whose one word is a data relocation to a [1]fn const
// naming PredShared, or to a plain integer const when !toFn.
func (s *sharedUnit) viaData(toFn bool) types.ConstID {
	inner := s.e.intConst(types.I64, 9)
	if toFn {
		inner = s.fnConst()
	}
	return s.e.consts.Intern(types.ConstValue{Type: s.e.tt.RawPtr(s.fnT), Align: 8, Bytes: make([]byte, 8),
		Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocData, Data: inner}}})
}

func (s *sharedUnit) asmOperand(op mir.AsmOperand) func(*sharedUnit, *fnb) {
	return func(_ *sharedUnit, f *fnb) {
		f.b.Asms = append(f.b.Asms, mir.Asm{Operands: []mir.AsmOperand{op}})
		f.b.Blocks[f.cur].Stmts = append(f.b.Blocks[f.cur].Stmts,
			mir.Statement{Kind: mir.StAsm, Asm: mir.AsmID(len(f.b.Asms) - 1), Span: f.at(12, 1)})
	}
}

func valuePlaces() []valuePlace {
	return []valuePlace{
		{name: "statement operand A", internal: false, body: (*sharedUnit).scalarConst},
		{name: "statement operand B", internal: false, body: func(s *sharedUnit, f *fnb) {
			a := f.local(s.fnT)
			f.assign(place(a), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: s.pred}}, f.at(13, 1))
			l := f.local(types.Bool)
			f.assign(place(l), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(a)),
				B: mir.Const(s.fnT, s.fnConst())}, f.at(13, 2))
		}},
		{name: "fn value", internal: false, body: (*sharedUnit).fnValue},
		{name: "const read by value", internal: false, body: func(s *sharedUnit, f *fnb) {
			l := f.local(s.fnT)
			f.assign(place(l), mir.Rvalue{Kind: mir.RvConstRef, Item: s.namedConst("Hook", true)}, f.at(14, 1))
		}},
		{name: "const read by address", internal: false, body: func(s *sharedUnit, f *fnb) {
			l := f.local(s.e.tt.Ref(s.fnT))
			f.assign(place(l), mir.Rvalue{Kind: mir.RvGlobalRef, Item: s.namedConst("Hook", true)}, f.at(15, 1))
		}},
		{name: "switch operand", internal: false, body: func(s *sharedUnit, f *fnb) {
			next := f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Const(s.fnT, s.fnConst()), Default: next, Span: f.at(16, 1)})
			f.cur = next
		}},
		{name: "panic message", internal: false, body: func(s *sharedUnit, f *fnb) {
			next := f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermPanic, HasMsg: true, Msg: mir.Const(s.fnT, s.fnConst()), Span: f.at(17, 1)})
			f.cur = next
		}},
		{name: "value callee", internal: false, body: func(s *sharedUnit, f *fnb) {
			l := f.local(s.trio)
			after := f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
				Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Const(s.fnT, s.fnConst())},
				Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(1))}),
				Dest:   place(l), Target: after, Span: f.at(18, 1)})
			f.cur = after
		}},
		{name: "aggregate operand pool", internal: false, body: (*sharedUnit).aggregateOperand},
		{name: "call argument pool", internal: false, body: func(s *sharedUnit, f *fnb) {
			keep := s.e.fn("Keep", []types.TypeID{s.fnT}, types.Void, 0)
			s.callArgument(keep)(f)
		}},
		{name: "asm in operand", internal: false, body: (*sharedUnit).asmInput},
		{name: "asm const operand", internal: false, body: func(s *sharedUnit, f *fnb) {
			s.asmOperand(mir.AsmOperand{Kind: mir.AsmConst, Const: s.fnConst(), Type: s.fnT})(s, f)
		}},
		{name: "asm sym operand", internal: false, body: func(s *sharedUnit, f *fnb) {
			s.asmOperand(mir.AsmOperand{Kind: mir.AsmSym, Sym: s.pred})(s, f)
		}},
		{name: "const through a data relocation", internal: false, body: func(s *sharedUnit, f *fnb) {
			c := s.viaData(true)
			l := f.local(s.e.tt.RawPtr(s.fnT))
			f.assign(place(l), use(mir.Const(s.e.tt.RawPtr(s.fnT), c)), f.at(19, 1))
		}},
		{name: "var global value", internal: false, global: func(s *sharedUnit) Global {
			g := s.e.item("Hook", types.KindGlobal, &types.GlobalDecl{Type: s.fnT, Value: s.fnConst(), HasValue: true})
			return Global{Item: g, Pack: 1, Define: true}
		}},
		{name: "var global value through a data relocation", internal: false, global: func(s *sharedUnit) Global {
			pt := s.e.tt.RawPtr(s.fnT)
			g := s.e.item("Hook", types.KindGlobal, &types.GlobalDecl{Type: pt, Value: s.viaData(true), HasValue: true})
			return Global{Item: g, Pack: 1, Define: true}
		}},
		{name: "section const value", internal: false, global: func(s *sharedUnit) Global {
			return Global{Item: s.sectionConst("Tab", s.shared, ".mktab"), Pack: 1, Define: true}
		}},

		{name: "plain const global", internal: true, global: func(s *sharedUnit) Global {
			return Global{Item: s.sectionConst("Tab", s.shared, ""), Pack: 1, Define: true}
		}},
		{name: "var global read by address, not in Unit.Globals", internal: true, body: func(s *sharedUnit, f *fnb) {
			g := s.e.item("Hook", types.KindGlobal, &types.GlobalDecl{Type: s.fnT, Value: s.fnConst(), HasValue: true})
			l := f.local(s.e.tt.Ref(s.fnT))
			f.assign(place(l), mir.Rvalue{Kind: mir.RvGlobalRef, Item: g}, f.at(20, 1))
		}},
		{name: "const without a value", internal: true, body: func(s *sharedUnit, f *fnb) {
			l := f.local(s.fnT)
			f.assign(place(l), mir.Rvalue{Kind: mir.RvConstRef, Item: s.namedConst("Hook", false)}, f.at(21, 1))
		}},
		{name: "data relocation reaching no function", internal: true, body: func(s *sharedUnit, f *fnb) {
			c := s.viaData(false)
			l := f.local(s.e.tt.RawPtr(s.fnT))
			f.assign(place(l), use(mir.Const(s.e.tt.RawPtr(s.fnT), c)), f.at(22, 1))
		}},
		{name: "direct call from the other pack", internal: true, body: (*sharedUnit).directCall},
	}
}

func TestNativeValueFnsEveryPlace(t *testing.T) {
	t.Parallel()
	for _, c := range valuePlaces() {
		for _, lookup := range []bool{true, false} {
			for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
				s := newSharedUnit()
				bodies := []*mir.Body{s.user("Caller", func(f *fnb) { s.directCall(f) })}
				packs := []int{0}
				if c.body != nil {
					bodies = append(bodies, s.user("Taker", func(f *fnb) { c.body(s, f) }))
					packs = append(packs, 1)
				}
				u := s.build(0, bodies, packs, lookup)
				for len(u.Packs) < 2 {
					u.Packs = append(u.Packs, nil)
				}
				if c.global != nil {
					u.Globals = append(u.Globals, c.global(s))
				}
				cfg := Config{Target: target, Profile: types.Dev}
				for p := range 2 {
					if got := newPackEmit(u, p, s.e, cfg).internalABI(0); got != c.internal {
						t.Errorf("%s (lookup %v) %s: pack %d: internalABI(Pred) = %v, want %v", c.name, lookup, target.Name, p, got, c.internal)
					}
				}
				if res, err := EmitPack(u, 0, s.e, cfg); err != nil || res.FallbackReason != "" {
					t.Errorf("%s (lookup %v) %s: pack 0: err %v, fallback %q", c.name, lookup, target.Name, err, res.FallbackReason)
				}
			}
		}
	}
}
