// Why: a stack slot can be omitted only when every use of the temporary
// can take the value directly from its definition.
// What: tests for scalar temporary eligibility and its failure boundaries.
// How: build small MIR bodies and check the exact set of eligible locals.

package codegen

import (
	"testing"

	"mk/internal/llvm"
	"mk/internal/mir"
	"mk/internal/types"
)

func checkSSATemps(t *testing.T, f *fnb, cfg Config, want ...mir.LocalID) {
	t.Helper()
	u := unitOf(f.e, []*mir.Body{f.b})
	m := llvm.NewModule("temps", cfg.Target.LLVMTriple, "")
	fg := fnGen{g: newPackGen(u, 0, f.e, &cfg, m), b: f.b}
	got := fg.ssaTemps()
	if len(got) != 0 && len(got) != len(f.b.Locals) {
		t.Fatalf("eligibility table has %d entries for %d locals", len(got), len(f.b.Locals))
	}
	wants := make([]bool, len(f.b.Locals))
	for _, l := range want {
		wants[l] = true
	}
	for l, w := range wants {
		if g := len(got) != 0 && got[l]; g != w {
			t.Errorf("local _%d eligible = %t, want %t", l, g, w)
		}
	}
}

func TestSSATemps_Eligible(t *testing.T) {
	for _, target := range types.AllTargets() {
		if !target.Built {
			continue
		}
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			t.Run(target.Name+"/"+prof.String(), func(t *testing.T) {
				e := newTestEnv()
				tag := e.enumT("Tag", types.U8, []uint64{0, 1})
				ptr, mut := e.tt.RawPtr(types.I32), e.tt.Mut(types.I32)
				f := e.body(e.fn("Temps", []types.TypeID{types.I32, types.F64, tag, ptr, mut}, types.Void, 0))
				a := f.local(types.I32)
				f.assign(place(a), use(mir.Copy(place(1))), 0)
				b := f.local(types.I32)
				f.assign(place(b), mir.Rvalue{Kind: mir.RvUnary, Un: mir.Neg, A: mir.Copy(place(a))}, 0)
				c := f.local(types.I32)
				f.assign(place(c), bin(mir.Add, mir.Copy(place(b)), mir.Imm(types.I32, 1)), 0)
				d := f.local(types.U8)
				f.assign(place(d), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastChecked, A: mir.Copy(place(c)), Type: types.U8}, 0)
				// Both same-block and later scope-end markers are lifetime-only.
				f.b.Blocks[0].Stmts = append(f.b.Blocks[0].Stmts, mir.Statement{Kind: mir.StScopeEnd, Local: a})
				yes, no := f.newBlock(), f.newBlock()
				f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(d)), Default: no,
					Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: yes})})
				f.cur = yes
				f.b.Blocks[yes].Stmts = append(f.b.Blocks[yes].Stmts, mir.Statement{Kind: mir.StScopeEnd, Local: d})
				cond := f.local(types.Bool)
				f.assign(place(cond), bin(mir.Lt, mir.Copy(place(1)), mir.Imm(types.I32, 0)), 0)
				f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)), Default: no,
					Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: no})})
				f.cur = no
				want := []mir.LocalID{a, b, c, d, cond}
				for pi, ty := range []types.TypeID{types.F64, tag, ptr, mut} {
					l := f.local(ty)
					op := mir.Copy(place(mir.LocalID(pi + 2)))
					if ty == mut {
						op = mir.Move(op.Place)
					}
					f.assign(place(l), use(op), 0)
					op.Place = place(l)
					f.assign(place(f.local(ty)), use(op), 0)
					want = append(want, l)
				}
				f.ret(0)
				checkSSATemps(t, f, Config{Target: target, Profile: prof}, want...)
			})
		}
	}
}

// ssaTempPair builds two independent candidates. Mutations can disqualify
// the first without disqualifying the second.
func ssaTempPair() (f *fnb, candidate, witness mir.LocalID) {
	e := newTestEnv()
	f = e.body(e.fn("Temps", []types.TypeID{types.I32}, types.I32, 0))
	candidate, witness = f.local(types.I32), f.local(types.I32)
	f.assign(place(candidate), use(mir.Imm(types.I32, 42)), 0)
	f.assign(place(f.local(types.I32)), use(mir.Copy(place(candidate))), 0)
	f.assign(place(witness), use(mir.Imm(types.I32, 7)), 0)
	f.assign(place(mir.ReturnLocal), use(mir.Copy(place(witness))), 0)
	f.ret(0)
	return f, candidate, witness
}

func TestSSATemps_Disqualifiers(t *testing.T) {
	cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
	for _, tc := range []struct {
		name string
		edit func(*fnb, mir.LocalID)
	}{
		{"named", func(f *fnb, l mir.LocalID) { f.b.Locals[l].Kind = mir.LocalUser }},
		{"aggregate", func(f *fnb, l mir.LocalID) {
			ty := f.e.structT("Nested", f.e.structT("Leaf", types.I32))
			f.b.Locals[l].Type = ty
			f.b.Locals[1].Type = ty
			f.b.Blocks[0].Stmts[0].Rvalue.A = mir.Copy(place(1))
		}},
		{"zero sized", func(f *fnb, l mir.LocalID) { f.b.Locals[l].Type = types.Void }},
		{"no definition", func(f *fnb, _ mir.LocalID) { f.b.Blocks[0].Stmts[0].Kind = mir.StNop }},
		{"no read", func(f *fnb, _ mir.LocalID) { f.b.Blocks[0].Stmts[1].Kind = mir.StNop }},
		{"two definitions", func(f *fnb, l mir.LocalID) { f.assign(place(l), use(mir.Imm(types.I32, 42)), 0) }},
		{"definition in another block", func(f *fnb, l mir.LocalID) {
			f.cur = f.newBlock()
			f.assign(place(l), use(mir.Imm(types.I32, 42)), 0)
			f.ret(0)
		}},
		{"two reads in one statement", func(f *fnb, l mir.LocalID) {
			f.b.Blocks[0].Stmts[1].Rvalue = bin(mir.Add, mir.Copy(place(l)), mir.Copy(place(l)))
		}},
		{"read before definition", func(f *fnb, _ mir.LocalID) {
			ss := f.b.Blocks[0].Stmts
			ss[0], ss[1] = ss[1], ss[0]
		}},
		{"self read", func(f *fnb, l mir.LocalID) {
			f.b.Blocks[0].Stmts[0].Rvalue.A = mir.Copy(place(l))
			f.b.Blocks[0].Stmts[1].Kind = mir.StNop
		}},
		{"other block", func(f *fnb, _ mir.LocalID) {
			s := f.b.Blocks[0].Stmts[1]
			f.b.Blocks[0].Stmts[1].Kind = mir.StNop
			f.cur = f.newBlock()
			f.b.Blocks[f.cur].Stmts = append(f.b.Blocks[f.cur].Stmts, s)
			f.ret(0)
			f.b.Blocks[0].Term = mir.Terminator{Kind: mir.TermGoto, Target: f.cur}
		}},
		{"switch in other block", func(f *fnb, l mir.LocalID) {
			f.b.Blocks[0].Stmts[1].Kind = mir.StNop
			next, done := f.newBlock(), f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermGoto, Target: next})
			f.cur = next
			f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(l)), Default: done})
			f.cur = done
			f.ret(0)
		}},
		{"projected write", func(f *fnb, l mir.LocalID) {
			f.assign(f.b.Place(l, mir.Projection{Kind: mir.ProjDeref, Type: types.I32}), use(mir.Imm(types.I32, 1)), 0)
		}},
		{"projected definition", func(f *fnb, l mir.LocalID) {
			f.b.Blocks[0].Stmts[0].Place = f.b.Place(l, mir.Projection{Kind: mir.ProjDeref, Type: types.I32})
		}},
		{"projected read", func(f *fnb, l mir.LocalID) {
			p := f.b.Place(l, mir.Projection{Kind: mir.ProjDeref, Type: types.I32})
			f.b.Blocks[0].Stmts[1].Rvalue.A = mir.Copy(p)
		}},
		{"only a projected switch read", func(f *fnb, l mir.LocalID) {
			p := f.b.Place(l, mir.Projection{Kind: mir.ProjDeref, Type: types.I32})
			f.b.Blocks[0].Stmts[1].Kind = mir.StNop
			f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(p), Default: 0})
		}},
		{"projected index in destination", func(f *fnb, l mir.LocalID) {
			p := f.b.Place(1, mir.Projection{Kind: mir.ProjIndex, A: uint32(l), Type: types.I32})
			f.assign(p, use(mir.Imm(types.I32, 1)), 0)
		}},
		{"projected index in operand", func(f *fnb, l mir.LocalID) {
			p := f.b.Place(1, mir.Projection{Kind: mir.ProjIndex, A: uint32(l), Type: types.I32})
			f.assign(place(f.local(types.I32)), use(mir.Copy(p)), 0)
		}},
		{"shared borrow", func(f *fnb, l mir.LocalID) {
			f.assign(place(f.local(f.e.tt.Ref(types.I32))), mir.Rvalue{Kind: mir.RvRef, Place: place(l)}, 0)
		}},
		{"exclusive borrow", func(f *fnb, l mir.LocalID) {
			f.assign(place(f.local(f.e.tt.Mut(types.I32))), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Exclusive, Place: place(l)}, 0)
		}},
		{"discriminant definition", func(f *fnb, _ mir.LocalID) {
			f.b.Blocks[0].Stmts[0].Rvalue = mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(1)}
		}},
		{"discriminant place", func(f *fnb, l mir.LocalID) {
			f.assign(place(f.local(types.U64)), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(l)}, 0)
		}},
		{"length place", func(f *fnb, l mir.LocalID) {
			f.assign(place(f.local(types.Int)), mir.Rvalue{Kind: mir.RvLen, Place: place(l)}, 0)
		}},
		{"memory cast definition", func(f *fnb, _ mir.LocalID) {
			f.b.Blocks[0].Stmts[0].Rvalue = mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastWidenErrors, A: mir.Copy(place(1))}
		}},
		{"join", func(f *fnb, l mir.LocalID) {
			f.b.Blocks[0].Stmts = append(f.b.Blocks[0].Stmts, mir.Statement{Kind: mir.StJoin, Local: l})
		}},
		{"consume", func(f *fnb, l mir.LocalID) {
			f.b.Blocks[0].Stmts = append(f.b.Blocks[0].Stmts, mir.Statement{Kind: mir.StConsume, Place: place(l)})
		}},
		{"aggregate operand", func(f *fnb, l mir.LocalID) {
			ty := f.e.structT("Holder", types.I32)
			f.assign(place(f.local(ty)), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct,
				Ops: f.b.AddOperands(mir.Copy(place(l)))}, 0)
		}},
		{"repeat operand", func(f *fnb, l mir.LocalID) {
			n := types.ConstArg{Kind: types.CAValue, Value: f.e.intConst(types.Int, 2)}
			f.assign(place(f.local(f.e.tt.Array(n, types.I32))), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Copy(place(l)), Len: n}, 0)
		}},
		{"slice place", func(f *fnb, l mir.LocalID) {
			f.assign(place(f.local(f.e.tt.Slice(types.I32))), mir.Rvalue{Kind: mir.RvSlice, Place: place(l)}, 0)
		}},
		{"another switch read", func(f *fnb, l mir.LocalID) {
			f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(l)), Default: 0})
		}},
		{"panic message", func(f *fnb, l mir.LocalID) {
			f.term(mir.Terminator{Kind: mir.TermPanic, HasMsg: true, Msg: mir.Copy(place(l))})
		}},
		{"onerr guard", func(f *fnb, l mir.LocalID) {
			f.term(mir.Terminator{Kind: mir.TermOnerrGuard, Value: l})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, l, witness := ssaTempPair()
			tc.edit(f, l)
			checkSSATemps(t, f, cfg, witness)
		})
	}

	for _, slot := range []struct {
		name string
		id   mir.LocalID
	}{{"return", mir.ReturnLocal}, {"parameter", 1}} {
		// The local's reserved slot also excludes it if the kind is LocalTemp.
		t.Run(slot.name, func(t *testing.T) {
			f, _, witness := ssaTempPair()
			ss := f.b.Blocks[0].Stmts
			ss[0].Place, ss[1].Rvalue.A.Place = place(slot.id), place(slot.id)
			ss[3].Place = place(f.local(types.I32))
			f.term(mir.Terminator{Kind: mir.TermUnreachable})
			checkSSATemps(t, f, cfg, witness)
			f.b.Locals[slot.id].Kind = mir.LocalTemp
			checkSSATemps(t, f, cfg, witness)
		})
	}
}

func TestSSATemps_AdditionalProjectedRead(t *testing.T) {
	cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
	for _, context := range []string{"assignment", "switch"} {
		t.Run(context, func(t *testing.T) {
			e := newTestEnv()
			ptr := e.tt.RawPtr(types.I32)
			f := e.body(e.fn("Temps", []types.TypeID{ptr}, types.I32, 0))
			p, witness := f.local(ptr), f.local(types.I32)
			f.assign(place(p), use(mir.Copy(place(1))), 0)
			f.assign(place(f.local(ptr)), use(mir.Copy(place(p))), 0)
			f.assign(place(witness), use(mir.Imm(types.I32, 7)), 0)
			f.assign(place(mir.ReturnLocal), use(mir.Copy(place(witness))), 0)
			f.ret(0)
			checkSSATemps(t, f, cfg, p, witness)

			read := mir.Copy(f.b.Place(p, mir.Projection{Kind: mir.ProjDeref, Type: types.I32}))
			switch context {
			case "assignment":
				f.assign(place(f.local(types.I32)), use(read), 0)
			case "switch":
				done := f.newBlock()
				f.term(mir.Terminator{Kind: mir.TermSwitch, On: read, Default: done})
				f.cur = done
				f.ret(0)
			}
			if err := f.b.Validate(&mir.Env{Types: e.tt}); err != nil {
				t.Fatal(err)
			}
			checkSSATemps(t, f, cfg, witness)
		})
	}
}

func TestSSATemps_AdditionalSliceBoundRead(t *testing.T) {
	cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
	for _, bound := range []string{"lower", "upper"} {
		t.Run(bound, func(t *testing.T) {
			f, l, witness := ssaTempPair()
			n := types.ConstArg{Kind: types.CAValue, Value: f.e.intConst(types.Int, 64)}
			array := f.local(f.e.tt.Array(n, types.I32))
			f.assign(place(array), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.I32, 0), Len: n}, 0)
			checkSSATemps(t, f, cfg, l, witness)

			rv := mir.Rvalue{Kind: mir.RvSlice, Place: place(array)}
			switch bound {
			case "lower":
				rv.HasLo, rv.A = true, mir.Copy(place(l))
			case "upper":
				rv.HasHi, rv.B = true, mir.Copy(place(l))
			}
			f.assign(place(f.local(f.e.tt.Slice(types.I32))), rv, 0)
			if err := f.b.Validate(&mir.Env{Types: f.e.tt}); err != nil {
				t.Fatal(err)
			}
			checkSSATemps(t, f, cfg, witness)
		})
	}
}

func TestSSATemps_CallAndAsmMentions(t *testing.T) {
	cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
	for _, tc := range []struct {
		name string
		edit func(*fnb, mir.LocalID, *mir.Terminator)
	}{
		{"argument", func(f *fnb, l mir.LocalID, term *mir.Terminator) {
			term.Args = f.b.AddArgs(mir.Arg{Operand: mir.Copy(place(l))})
		}},
		{"reborrow", func(f *fnb, l mir.LocalID, term *mir.Terminator) {
			term.Args = f.b.AddArgs(mir.Arg{Mode: mir.ArgReborrow, Operand: mir.Copy(place(l))})
		}},
		{"callee value", func(_ *fnb, l mir.LocalID, term *mir.Terminator) {
			term.Callee = mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(l))}
		}},
		{"destination", func(_ *fnb, l mir.LocalID, term *mir.Terminator) { term.Dest = place(l) }},
		{"error edge", func(_ *fnb, l mir.LocalID, term *mir.Terminator) {
			term.HasErr, term.Err.Error = true, l
		}},
		{"spawn scope", func(_ *fnb, l mir.LocalID, term *mir.Terminator) { term.Spawn = l }},
		{"tail argument", func(f *fnb, l mir.LocalID, term *mir.Terminator) {
			term.Kind = mir.TermTailCall
			term.Args = f.b.AddArgs(mir.Arg{Operand: mir.Copy(place(l))})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, l, witness := ssaTempPair()
			// No ordinary read: a call operand by itself is not an eligible read.
			f.b.Blocks[0].Stmts[1].Kind = mir.StNop
			term := mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Target: f.newBlock()}
			tc.edit(f, l, &term)
			f.term(term)
			checkSSATemps(t, f, cfg, witness)
			// With an ordinary read the call mention must still disqualify it.
			f.b.Blocks[0].Stmts[1].Kind = mir.StAssign
			checkSSATemps(t, f, cfg, witness)
		})
	}
	for _, tc := range []struct {
		name string
		kind mir.AsmOperandKind
	}{
		{"asm input", mir.AsmIn}, {"asm output", mir.AsmOut}, {"asm late output", mir.AsmLateOut},
		{"asm inout input", mir.AsmInOut}, {"asm inout output", mir.AsmInOut},
		{"asm inlateout input", mir.AsmInLateOut}, {"asm inlateout output", mir.AsmInLateOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, l, witness := ssaTempPair()
			op := mir.AsmOperand{Kind: tc.kind, In: mir.Imm(types.I32, 1), Out: place(mir.NoLocal)}
			switch tc.name {
			case "asm input", "asm inout input", "asm inlateout input":
				op.In = mir.Copy(place(l))
			default:
				op.Out = place(l)
			}
			id := f.b.AddAsm(mir.Asm{Operands: []mir.AsmOperand{op}})
			f.b.Blocks[0].Stmts = append(f.b.Blocks[0].Stmts, mir.Statement{Kind: mir.StAsm, Asm: id})
			checkSSATemps(t, f, cfg, witness)
		})
	}
}

func TestSSATemps_UnknownKindDisablesBody(t *testing.T) {
	const unknown = 255
	for _, tc := range []struct {
		name string
		edit func(*fnb, *mir.Statement, *mir.Terminator)
	}{
		{"statement", func(_ *fnb, s *mir.Statement, _ *mir.Terminator) { s.Kind = unknown }},
		{"terminator", func(_ *fnb, _ *mir.Statement, term *mir.Terminator) { term.Kind = unknown }},
		{"rvalue", func(_ *fnb, s *mir.Statement, _ *mir.Terminator) { s.Rvalue.Kind = unknown }},
		{"operand", func(_ *fnb, s *mir.Statement, _ *mir.Terminator) { s.Rvalue.A.Kind = unknown }},
		{"projection", func(f *fnb, s *mir.Statement, _ *mir.Terminator) {
			s.Place = f.b.Place(1, mir.Projection{Kind: unknown})
		}},
		{"cast", func(_ *fnb, s *mir.Statement, _ *mir.Terminator) {
			s.Rvalue.Kind, s.Rvalue.Cast = mir.RvCast, unknown
		}},
		{"unary", func(_ *fnb, s *mir.Statement, _ *mir.Terminator) {
			s.Rvalue.Kind, s.Rvalue.Un = mir.RvUnary, unknown
		}},
		{"binary", func(_ *fnb, s *mir.Statement, _ *mir.Terminator) {
			s.Rvalue.Kind, s.Rvalue.Bin = mir.RvBinary, unknown
		}},
		{"aggregate", func(_ *fnb, s *mir.Statement, _ *mir.Terminator) {
			s.Rvalue.Kind, s.Rvalue.Agg = mir.RvAggregate, unknown
		}},
		{"callee", func(_ *fnb, _ *mir.Statement, term *mir.Terminator) {
			term.Kind, term.Callee.Kind = mir.TermCall, unknown
		}},
		{"argument", func(f *fnb, _ *mir.Statement, term *mir.Terminator) {
			term.Kind = mir.TermCall
			term.Args = f.b.AddArgs(mir.Arg{Mode: unknown, Operand: mir.Imm(types.I32, 0)})
		}},
		{"asm operand", func(f *fnb, s *mir.Statement, _ *mir.Terminator) {
			s.Kind = mir.StAsm
			s.Asm = f.b.AddAsm(mir.Asm{Operands: []mir.AsmOperand{{Kind: unknown}}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, l, witness := ssaTempPair()
			cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
			checkSSATemps(t, f, cfg, l, witness)
			f.cur = f.newBlock()
			// No candidate is named here and this block cannot be reached.
			f.assign(place(f.local(types.I32)), use(mir.Imm(types.I32, 0)), 0)
			f.ret(0)
			block := &f.b.Blocks[f.cur]
			block.Term.Spawn = mir.NoLocal
			tc.edit(f, &block.Stmts[0], &block.Term)
			checkSSATemps(t, f, cfg)
		})
	}
}

func TestSSATemps_UnknownConstArgKindDisablesBody(t *testing.T) {
	cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
	for _, tc := range []struct {
		name string
		kind mir.RvalueKind
	}{
		{"repeat length", mir.RvRepeat},
		{"const argument", mir.RvConstArg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, l, witness := ssaTempPair()
			f.cur = f.newBlock()
			n := types.ConstArg{Kind: types.CAValue, Value: f.e.intConst(types.Int, 2)}
			rv := mir.Rvalue{Kind: tc.kind, Len: n, Type: types.Int}
			destType := types.Int
			if tc.kind == mir.RvRepeat {
				rv.A = mir.Imm(types.Int, 0)
				destType = f.e.tt.Array(n, types.Int)
			}
			dest := f.local(destType)
			f.assign(place(dest), rv, 0)
			f.term(mir.Terminator{Kind: mir.TermUnreachable})
			if err := f.b.Validate(&mir.Env{Types: f.e.tt}); err != nil {
				t.Fatal(err)
			}
			checkSSATemps(t, f, cfg, l, witness)

			// Keep the repeat's length and destination array type in agreement.
			n.Kind = types.ConstArgKind(255)
			if tc.kind == mir.RvRepeat {
				f.b.Locals[dest].Type = f.e.tt.Array(n, types.Int)
			}
			f.b.Blocks[f.cur].Stmts[0].Rvalue.Len = n
			checkSSATemps(t, f, cfg)
		})
	}
}

func TestSSATemps_DebugDisabled(t *testing.T) {
	for _, prof := range []types.Profile{types.Dev, types.Release} {
		t.Run(prof.String(), func(t *testing.T) {
			f, l, witness := ssaTempPair()
			cfg := Config{Target: types.X86_64Windows, Profile: prof}
			checkSSATemps(t, f, cfg, l, witness)
			cfg.Debug = true
			checkSSATemps(t, f, cfg)
		})
	}
}
