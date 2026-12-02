// Why: a function's ABI is computed separately by every pack that defines or
// calls it, native and LLVM alike, so the native set of functions whose
// address some pack takes must be the LLVM backend's set exactly: a section
// const names its functions whether or not any body reads it, and a const
// may reach a function through an aggregate's operand, a call argument or an
// asm input as well as through a statement's own operands. A section const
// must also keep its section, which the native object writer does not emit.
//
// What: TestNativeValueFnsConsts and TestNativeSectionConstFallsBack.
//
// How: builds sharedUnit units where Pred is called directly from pack 0 and
// a const naming PredShared (or Pred) sits in one of those places, in pack 0
// or 1, and checks Pred keeps the internal ABI exactly when the LLVM
// backend's walk (codegen walkPackConsts) would not see the address, from
// both packs, with and without Unit.Lookup, for Windows and Linux; then
// checks a pack holding a section const falls back with its reason while a
// pack beside it still emits natively.

package native

import (
	"bytes"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// sectionConst is a const global of the fn type naming item, in section sec
// ("" for none).
func (s *sharedUnit) sectionConst(name string, item types.ItemID, sec string) types.ItemID {
	c := s.e.consts.Intern(types.ConstValue{Type: s.fnT, Align: 8, Bytes: make([]byte, 8),
		Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocFn, Fn: types.FnRef{Item: item}}}})
	return s.e.item(name, types.KindConst, &types.ConstDecl{Type: s.fnT, Value: c, HasValue: true, Section: sec})
}

// aggregateOperand builds a [1]fn array whose one operand (in Body.Operands)
// is a const naming PredShared.
func (s *sharedUnit) aggregateOperand(f *fnb) {
	arr := s.e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: s.e.intConst(types.Int, 1)}, s.fnT)
	l := f.local(arr)
	f.assign(place(l), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggArray, Type: arr,
		Ops: f.b.AddOperands(mir.Const(s.fnT, s.fnConst()))}, f.at(7, 1))
}

// callArgument passes a const naming PredShared to Keep(fn): void.
func (s *sharedUnit) callArgument(keep types.ItemID) func(f *fnb) {
	return func(f *fnb) {
		l := f.local(types.Void)
		after := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: keep}},
			Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgCopy, Operand: mir.Const(s.fnT, s.fnConst())}),
			Dest:   place(l), Target: after, Span: f.at(8, 1)})
		f.cur = after
	}
}

// asmInput feeds a const naming PredShared to an asm in operand.
func (s *sharedUnit) asmInput(f *fnb) {
	f.b.Asms = append(f.b.Asms, mir.Asm{Template: "", Operands: []mir.AsmOperand{
		{Kind: mir.AsmIn, Reg: "reg", In: mir.Const(s.fnT, s.fnConst()), Type: s.fnT}}})
	f.b.Blocks[f.cur].Stmts = append(f.b.Blocks[f.cur].Stmts,
		mir.Statement{Kind: mir.StAsm, Asm: mir.AsmID(len(f.b.Asms) - 1), Span: f.at(10, 1)})
}

// keepBody is Keep(fn): void, which returns.
func (s *sharedUnit) keepBody() (types.ItemID, *mir.Body) {
	k := s.e.fn("Keep", []types.TypeID{s.fnT}, types.Void, 0)
	f := s.e.body(k)
	f.ret(f.at(11, 1))
	return k, f.b
}

func TestNativeValueFnsConsts(t *testing.T) {
	t.Parallel()
	type global struct {
		pack     int
		section  string
		toShared bool // names PredShared, not Pred
	}
	cases := []struct {
		name     string
		ref      string // "", "aggregate", "argument", "asm": a reference in a pack-1 body
		globals  []global
		internal bool    // Pred keeps the internal ABI
		emits    [2]bool // which packs emit natively
	}{
		{"no reference", "", nil, true, [2]bool{true, true}},
		{"section const naming the sharing instance, another pack", "", []global{{1, ".mktab", true}}, false, [2]bool{true, false}},
		{"section const naming the body, another pack", "", []global{{1, ".mktab", false}}, false, [2]bool{true, false}},
		{"section const beside the body", "", []global{{0, ".mktab", true}}, false, [2]bool{false, true}},
		{"plain const global", "", []global{{1, "", true}}, true, [2]bool{true, true}},
		{"aggregate operand", "aggregate", nil, false, [2]bool{true, true}},
		{"call argument", "argument", nil, false, [2]bool{true, true}},
		{"asm input", "asm", nil, false, [2]bool{true, false}},
	}
	for _, c := range cases {
		for _, lookup := range []bool{true, false} {
			for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
				s := newSharedUnit()
				keep, keepB := s.keepBody()
				bodies := []*mir.Body{s.user("Caller", func(f *fnb) { s.directCall(f) }), keepB}
				packs := []int{0, 1}
				switch c.ref {
				case "aggregate":
					bodies = append(bodies, s.user("Taker", s.aggregateOperand))
				case "argument":
					bodies = append(bodies, s.user("Taker", s.callArgument(keep)))
				case "asm":
					bodies = append(bodies, s.user("Taker", s.asmInput))
				}
				for len(packs) < len(bodies) {
					packs = append(packs, 1)
				}
				u := s.build(0, bodies, packs, lookup)
				for i, g := range c.globals {
					item := s.pred
					if g.toShared {
						item = s.shared
					}
					gi := s.sectionConst("Tab"+string(rune('A'+i)), item, g.section)
					u.Globals = append(u.Globals, Global{Item: gi, Pack: g.pack, Define: true})
				}
				cfg := Config{Target: target, Profile: types.Dev}
				for p := range 2 {
					if got := newPackEmit(u, p, s.e, cfg).internalABI(0); got != c.internal {
						t.Errorf("%s (lookup %v) %s: pack %d: internalABI(Pred) = %v, want %v", c.name, lookup, target.Name, p, got, c.internal)
					}
				}
				for p := range 2 {
					res, err := EmitPack(u, p, s.e, cfg)
					switch {
					case err != nil:
						t.Errorf("%s (lookup %v) %s: pack %d: %v", c.name, lookup, target.Name, p, err)
					case (res.FallbackReason == "") != c.emits[p]:
						t.Errorf("%s (lookup %v) %s: pack %d: fallback %q, want native %v", c.name, lookup, target.Name, p, res.FallbackReason, c.emits[p])
					case bytes.Contains(res.Object, []byte("PredShared")):
						t.Errorf("%s (lookup %v) %s: pack %d names mk.main.PredShared", c.name, lookup, target.Name, p)
					}
				}
			}
		}
	}
}

func TestNativeSectionConstFallsBack(t *testing.T) {
	t.Parallel()
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		s := newSharedUnit()
		u := s.build(0, []*mir.Body{s.user("Caller", func(f *fnb) { s.directCall(f) })}, []int{1}, true)
		cfg := Config{Target: target, Profile: types.Dev}
		u.Globals = []Global{{Item: s.sectionConst("Tab", s.shared, ".mktab"), Pack: 0, Define: true}}
		res, err := EmitPack(u, 0, s.e, cfg)
		if err != nil {
			t.Fatalf("%s: %v", target.Name, err)
		}
		if res.FallbackReason != "custom section const" {
			t.Errorf("%s: pack holding a section const: fallback %q, want %q", target.Name, res.FallbackReason, "custom section const")
		}
		// The caller's pack does not hold the const and still emits natively.
		res, err = EmitPack(u, 1, s.e, cfg)
		if err != nil || res.FallbackReason != "" {
			t.Errorf("%s: caller pack: err %v, fallback %q", target.Name, err, res.FallbackReason)
		}
		// A const without a section is ordinary read-only data.
		u.Globals = []Global{{Item: s.sectionConst("Plain", s.shared, ""), Pack: 0, Define: true}}
		if res, err := EmitPack(u, 0, s.e, cfg); err != nil || res.FallbackReason != "" {
			t.Errorf("%s: pack holding a plain const: err %v, fallback %q", target.Name, err, res.FallbackReason)
		}
	}
}
