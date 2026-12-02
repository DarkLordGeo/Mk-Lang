// Why: an inline std intrinsic has no body of its own, so LLVM codegen
// gives every fn value naming one (an RvFnRef, or a function relocation of
// any const or var global the pack emits) a pack-local wrapper. mono still
// holds a bodiless instance of the intrinsic, so the direct backend must not
// take that instance's symbol as a definition: nothing defines it and the
// link fails. Such a pack goes to LLVM; ordinary function values and the
// support-pack bodies stay native.
//
// What: TestNativeIntrinsicFnValueFallback (every shape that can name an
// intrinsic as a value, with and without its bodiless instance, on COFF
// and ELF, falls back) and TestNativeFnValueStaysNative (the same shapes
// naming an ordinary function or a support-pack body emit an object that
// relocates to that function).
//
// How: buildFnValueUnit makes one pack holding UseFn plus, for the
// controls, the named function's body; each shape stores or calls the
// value inside UseFn, through a const operand, a const item, a chain of
// data relocations, a var global or a std.core.IoTable const.

package native

import (
	"bytes"
	"debug/elf"
	"debug/pe"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// fnValueShapes are the ways a body or a pack's static data names a fn
// value: each builds UseFn's body around target and returns the unit's
// globals.
var fnValueShapes = []struct {
	name  string
	build func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global
}{
	{"const-store", func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global {
		l := f.local(fnT)
		f.assign(place(l), use(mir.Const(fnT, fnConstOf(e, fnT, target))), f.at(1, 1))
		return nil
	}},
	{"const-call", func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global {
		callValue(f, mir.Const(fnT, fnConstOf(e, fnT, target)))
		return nil
	}},
	{"fnref-store", func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global {
		l := f.local(fnT)
		f.assign(place(l), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: target}, Type: fnT}, f.at(1, 1))
		return nil
	}},
	{"fnref-call", func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global {
		l := f.local(fnT)
		f.assign(place(l), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: target}, Type: fnT}, f.at(1, 1))
		callValue(f, mir.Copy(place(l)))
		return nil
	}},
	{"const-item", func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global {
		c := e.item("FnC", types.KindConst, &types.ConstDecl{Type: fnT, Value: fnConstOf(e, fnT, target), HasValue: true})
		l := f.local(fnT)
		f.assign(place(l), mir.Rvalue{Kind: mir.RvConstRef, Item: c, Type: fnT}, f.at(1, 1))
		return nil
	}},
	{"nested-data", func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global {
		r1, r2 := e.tt.Ref(fnT), e.tt.Ref(e.tt.Ref(fnT))
		c1 := e.consts.Intern(types.ConstValue{Type: r1, Align: 8, Bytes: make([]byte, 8),
			Relocs: []types.Reloc{{Kind: types.RelocData, Data: fnConstOf(e, fnT, target)}}})
		c2 := e.consts.Intern(types.ConstValue{Type: r2, Align: 8, Bytes: make([]byte, 8),
			Relocs: []types.Reloc{{Kind: types.RelocData, Data: c1}}})
		l := f.local(r2)
		f.assign(place(l), use(mir.Const(r2, c2)), f.at(1, 1))
		return nil
	}},
	{"var-global", func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global {
		g := e.item("FnVar", types.KindGlobal, &types.GlobalDecl{Type: fnT, Value: fnConstOf(e, fnT, target), HasValue: true})
		l := f.local(e.tt.Ref(fnT))
		f.assign(place(l), mir.Rvalue{Kind: mir.RvGlobalRef, Item: g}, f.at(1, 1))
		return []Global{{Item: g, Pack: 0}}
	}},
	{"iotable-entry", func(e *testEnv, f *fnb, fnT types.TypeID, target types.ItemID) []Global {
		decl := &types.StructDecl{Fields: []types.FieldDecl{{Name: e.in.Intern("fa"), Type: fnT}}}
		tableT := e.tt.Named(e.itemIn("std.core", keyIoTableTest, "IoTable", types.KindStruct, decl), nil)
		table := e.consts.Intern(types.ConstValue{Type: tableT, Align: 8, Bytes: make([]byte, 8),
			Relocs: []types.Reloc{{Kind: types.RelocFn, Fn: types.FnRef{Item: target}}}})
		l := f.local(tableT)
		f.assign(place(l), use(mir.Const(tableT, table)), f.at(1, 1))
		return nil
	}},
}

// fnConstOf is a fn-typed const naming target.
func fnConstOf(e *testEnv, fnT types.TypeID, target types.ItemID) types.ConstID {
	return e.consts.Intern(types.ConstValue{Type: fnT, Align: 8, Bytes: make([]byte, 8),
		Relocs: []types.Reloc{{Kind: types.RelocFn, Fn: types.FnRef{Item: target}}}})
}

// callValue calls fn value v with 8 into UseFn's result.
func callValue(f *fnb, v mir.Operand) {
	done := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallValue, Value: v},
		Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U64, 8)}),
		Dest:   place(0), Target: done, Span: f.at(2, 1)})
	f.cur = done
}

// buildFnValueUnit returns a one-pack unit whose UseFn names the function
// mk returns through shape; withBody puts that function's body in the pack,
// instance adds it as a bodiless instance (as mono holds an intrinsic).
func buildFnValueUnit(t *testing.T, shape int, mk func(e *testEnv) types.ItemID, withBody, instance bool) (*testEnv, *Unit, string) {
	t.Helper()
	e := newTestEnv()
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.U64}}, Result: types.U64})
	target := mk(e)
	id := e.fn("UseFn", nil, types.U64, 0)
	e.items.Get(id).Decl.(*types.FuncDecl).Sig.Extern = true
	f := e.body(id)
	f.assign(place(0), use(mir.Imm(types.U64, 0)), f.at(1, 1))
	globals := fnValueShapes[shape].build(e, f, fnT, target)
	f.ret(f.at(3, 1))
	bodies := []*mir.Body{f.b}
	if withBody {
		tb := e.body(target)
		tb.assign(place(0), bin(mir.Add, mir.Copy(place(1)), mir.Imm(types.U64, 1)), tb.at(1, 1))
		tb.ret(tb.at(1, 1))
		bodies = append(bodies, tb.b)
	}
	var bodiless []types.ItemID
	if instance {
		bodiless = append(bodiless, target)
	}
	u := unitOf(e, bodies, bodiless...)
	u.Globals = globals
	validateUnit(t, e, u)
	return e, u, "mk." + e.items.Get(target).Key.String()
}

func TestNativeIntrinsicFnValueFallback(t *testing.T) {
	t.Parallel()
	clz := func(e *testEnv) types.ItemID {
		return e.fnIn("std.raw", "", "Clz64", []types.TypeID{types.U64}, types.U64, true)
	}
	for shape := range fnValueShapes {
		for _, instance := range []bool{true, false} {
			for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
				name := fnValueShapes[shape].name + "/no-instance/" + target.Name
				if instance {
					name = fnValueShapes[shape].name + "/instance/" + target.Name
				}
				t.Run(name, func(t *testing.T) {
					e, u, sym := buildFnValueUnit(t, shape, clz, false, instance)
					res, err := EmitPack(u, 0, e, Config{Target: target, Profile: types.Dev})
					if err != nil {
						t.Fatalf("EmitPack: %v", err)
					}
					if !strings.Contains(res.FallbackReason, "intrinsic function value") {
						t.Fatalf("FallbackReason %q (object of %d bytes, names %s: %v), want an intrinsic function value",
							res.FallbackReason, len(res.Object), sym, bytes.Contains(res.Object, []byte(sym)))
					}
				})
			}
		}
	}
}

func TestNativeFnValueStaysNative(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		mk   func(e *testEnv) types.ItemID
	}{
		{"plain", func(e *testEnv) types.ItemID {
			return e.fn("Plain", []types.TypeID{types.U64}, types.U64, 0)
		}},
		{"support-body", func(e *testEnv) types.ItemID {
			id := e.fnIn("std.rt", "", "ErrorName", []types.TypeID{types.U64}, types.U64, true)
			e.items.Get(id).Decl.(*types.FuncDecl).Bodiless = false
			return id
		}},
	} {
		for shape := range fnValueShapes {
			for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
				t.Run(tc.name+"/"+fnValueShapes[shape].name+"/"+target.Name, func(t *testing.T) {
					e, u, sym := buildFnValueUnit(t, shape, tc.mk, true, false)
					res, err := EmitPack(u, 0, e, Config{Target: target, Profile: types.Dev})
					if err != nil {
						t.Fatalf("EmitPack: %v", err)
					}
					if res.FallbackReason != "" {
						t.Fatalf("unexpected FallbackReason %q", res.FallbackReason)
					}
					if !definesSymbol(t, res.Object, target, sym) {
						t.Fatalf("object does not define %s", sym)
					}
				})
			}
		}
	}
}

// definesSymbol reports whether object obj defines symbol sym.
func definesSymbol(t *testing.T, obj []byte, target types.Target, sym string) bool {
	t.Helper()
	if target.OS == types.OSWindows {
		f, err := pe.NewFile(bytes.NewReader(obj))
		if err != nil {
			t.Fatalf("pe.NewFile: %v", err)
		}
		for i := 0; i < len(f.COFFSymbols); i++ {
			s := &f.COFFSymbols[i]
			n, err := s.FullName(f.StringTable)
			if err != nil {
				t.Fatal(err)
			}
			if n == sym && s.SectionNumber > 0 {
				return true
			}
			i += int(s.NumberOfAuxSymbols)
		}
		return false
	}
	f, err := elf.NewFile(bytes.NewReader(obj))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}
	syms, err := f.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range syms {
		if s.Name == sym && s.Section != elf.SHN_UNDEF {
			return true
		}
	}
	return false
}
