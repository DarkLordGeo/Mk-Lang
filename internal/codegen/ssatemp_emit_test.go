// Why: eligible scalar temps need neither a stack slot nor a memory round trip.
// What: tests of direct SSA emission and of the stack and debug fallbacks.
// How: emit small MIR functions, inspect just their IR, and verify it with LLVM.

package codegen

import (
	"strings"
	"testing"

	"mk/internal/llvm"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

func TestSSATempEmission_SingleDefRead(t *testing.T) {
	for _, target := range types.AllTargets() {
		if !target.Built {
			continue
		}
		for _, profile := range []types.Profile{types.Dev, types.Release} {
			t.Run(target.Name+"/"+profile.String(), func(t *testing.T) {
				e := newTestEnv()
				f := e.body(e.fn("Sum", []types.TypeID{types.I32, types.I32}, types.I32, 0))
				tmp := f.local(types.I32)
				f.assign(place(tmp), bin(mir.Add, mir.Copy(place(1)), mir.Copy(place(2))), f.at(2, 5))
				f.assign(place(mir.ReturnLocal), use(mir.Copy(place(tmp))), f.at(3, 5))
				addScopeEnd(f, tmp, f.at(3, 5))
				f.ret(f.at(3, 5))
				u := unitOf(e, []*mir.Body{f.b})
				ll := emit(t, e, u, target, profile)
				ir := fnText(ll, u.Funcs[0].Symbol)
				for _, op := range []string{" = alloca ", " = load ", "\n  store "} {
					if n := strings.Count(ir, op); n != 3 {
						t.Errorf("%s count = %d, want 3 (parameter and result slots only)", strings.TrimSpace(op), n)
					}
				}
				if strings.Contains(ir, "@llvm.lifetime.") || !strings.Contains(ir, "@llvm.sadd.with.overflow.i32") {
					t.Errorf("want checked addition but no temp lifetime markers:\n%s", ir)
				}
				if t.Failed() {
					return
				}
				opt := "-O0"
				if profile == types.Release {
					opt = "-O2"
				}
				clangC(t, target, t.TempDir(), "sum", ll, opt)
			})
		}
	}
}

func TestSSATempEmission_ScalarConsumers(t *testing.T) {
	e := newTestEnv()
	f := e.body(e.fn("Choose", []types.TypeID{types.I32}, types.I32, 0))
	a, b, c := f.local(types.I32), f.local(types.I64), f.local(types.Bool)
	f.assign(place(a), mir.Rvalue{Kind: mir.RvUnary, Un: mir.Neg, A: mir.Copy(place(1))}, 0)
	f.assign(place(b), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(a)), Type: types.I64}, 0)
	f.assign(place(c), bin(mir.Lt, mir.Copy(place(b)), mir.Imm(types.I64, 0)), 0)
	yes, no := f.newBlock(), f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)), Default: no,
		Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: yes})})
	for i, block := range []mir.BlockID{no, yes} {
		f.cur = block
		f.assign(place(mir.ReturnLocal), use(mir.Imm(types.I32, uint64(i))), 0)
		f.ret(0)
	}
	bodies := []*mir.Body{f.b}
	for _, tc := range []struct {
		name string
		ty   types.TypeID
	}{
		{"Float", types.F64},
		{"Enum", e.enumT("Tag", types.U8, []uint64{0, 1})},
		{"Pointer", e.tt.RawPtr(types.I32)},
	} {
		g := e.body(e.fn(tc.name, []types.TypeID{tc.ty}, tc.ty, 0))
		tmp := g.local(tc.ty)
		g.assign(place(tmp), use(mir.Copy(place(1))), 0)
		g.assign(place(mir.ReturnLocal), use(mir.Move(place(tmp))), 0)
		g.ret(0)
		bodies = append(bodies, g.b)
	}
	u := unitOf(e, bodies)
	ll := emit(t, e, u, types.X86_64Windows, types.Dev)
	for _, fn := range u.Funcs {
		t.Run(fn.Symbol, func(t *testing.T) {
			ir := fnText(ll, fn.Symbol)
			if n := strings.Count(ir, " = alloca "); n != 2 {
				t.Errorf("allocas = %d, want 2 (parameter and result slots only)", n)
			}
			if fn.Body == f.b && (!strings.Contains(ir, "br i1 ") || strings.Contains(ir, "zext i1 ") || strings.Contains(ir, "trunc i8 ")) {
				t.Errorf("want a direct i1 branch:\n%s", ir)
			}
		})
	}
}

func TestSSATempEmission_StackFallback(t *testing.T) {
	for _, test := range []string{"named", "two uses", "other block", "address taken", "debug"} {
		t.Run(test, func(t *testing.T) {
			e := newTestEnv()
			f := e.body(e.fn("Keep", []types.TypeID{types.I32}, types.I32, 0))
			kept := f.local(types.I32)
			if test == "named" || test == "debug" {
				f.b.Locals[kept].Kind = mir.LocalUser
				f.b.Locals[kept].Name = e.in.Intern("kept")
			}
			f.assign(place(kept), use(mir.Copy(place(1))), f.at(2, 5))
			rv := use(mir.Copy(place(kept)))
			want := 3 // parameter, result, and the ineligible local
			switch test {
			case "two uses":
				rv = bin(mir.AddWrap, mir.Copy(place(kept)), mir.Copy(place(kept)))
			case "other block":
				next := f.newBlock()
				f.term(mir.Terminator{Kind: mir.TermGoto, Target: next})
				f.cur = next
			case "address taken":
				borrow := f.local(e.tt.Ref(types.I32))
				f.assign(place(borrow), mir.Rvalue{Kind: mir.RvRef, Place: place(kept)}, f.at(3, 5))
				rv = use(mir.Copy(f.b.Place(borrow, mir.Projection{Kind: mir.ProjDeref, Type: types.I32})))
				want++ // the projected root also keeps its slot
			case "debug":
				want++ // even the otherwise eligible temporary keeps its slot
			}
			witness := f.local(types.I32)
			f.assign(place(witness), rv, f.at(4, 5))
			f.assign(place(mir.ReturnLocal), use(mir.Copy(place(witness))), f.at(5, 5))
			f.ret(f.at(5, 5))
			u := unitOf(e, []*mir.Body{f.b})
			for _, profile := range []types.Profile{types.Dev, types.Release} {
				t.Run(profile.String(), func(t *testing.T) {
					var ll string
					if test == "debug" {
						ll = emitDebug(t, e, u, types.X86_64Windows, profile)
					} else {
						ll = emit(t, e, u, types.X86_64Windows, profile)
					}
					ir := fnText(ll, u.Funcs[0].Symbol)
					if n := strings.Count(ir, " = alloca "); n != want {
						t.Errorf("allocas = %d, want %d:\n%s", n, want, ir)
					}
					if test == "debug" && !strings.Contains(ll, `name: "kept"`) {
						t.Error("no debug variable for the named binding")
					}
				})
			}
		})
	}
}

func TestSSATempEmission_MissingSlot(t *testing.T) {
	f, _, tmp := ssaTempPair()
	u := unitOf(f.e, []*mir.Body{f.b})
	cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
	m := llvm.NewModule("temps", cfg.Target.LLVMTriple, "")
	g := newPackGen(u, 0, f.e, &cfg, m)
	fg := fnGen{g: g, b: f.b, locals: make([]addr, len(f.b.Locals))}
	// Analyze before introducing a borrow, then simulate the resulting prologue.
	eligible := fg.ssaTemps()
	if len(eligible) == 0 || !eligible[tmp] {
		t.Fatal("expected a promoted witness before introducing the borrow")
	}
	for i, promote := range eligible {
		if !promote {
			fg.locals[i] = addr{v: m.ConstIntToPtr(4), align: 4}
		}
	}
	borrow := mir.Rvalue{Kind: mir.RvRef, Place: place(tmp)}
	ie := source.Guard("borrow", source.Span{}, func() { fg.scalarRvalue(&borrow, f.e.tt.Ref(types.I32)) })
	if ie == nil || ie.Runtime || !strings.Contains(ie.What, "has no stack slot") {
		t.Fatalf("borrow of a temp with an omitted slot raised %v, want a typed missing-slot ICE", ie)
	}
}
