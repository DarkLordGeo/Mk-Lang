// Why: the emitter must diagnose incorrect SSA temporary classifications.
// What: tests for missing slots in lifetime markers, debug declarations, call
// error destinations, task scopes and array indices, and for invalid SSA reads
// and definitions.
// How: simulate an emitter with one wrongly promoted local. A Direct parameter
// store cannot reach the missing-slot guard because parameters are not candidates.

package codegen

import (
	"fmt"
	"testing"

	"mk/internal/llvm"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

func TestSSATempEmission_DirectSlotGuards(t *testing.T) {
	for _, test := range []string{"lifetime start", "lifetime end", "edge lifetime start", "debug declaration", "call error", "scope record", "scope reference", "index"} {
		t.Run(test, func(t *testing.T) {
			e := newTestEnv()
			bad := e.errItem("Bad", types.I32)
			errs := e.tt.ErrorSet([]types.ErrorMember{{Item: bad}})
			callee := e.fn("MayFail", nil, types.Void, errs)
			var params []types.TypeID
			if test == "index" {
				n := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 2), Type: types.Int}
				params = []types.TypeID{e.tt.Array(n, types.I32)}
			}
			f := e.body(e.fn("Caller", params, types.Void, 0))
			errLocal := f.local(e.tt.ErrorSetType(errs))
			ty := types.I32
			switch test {
			case "scope record":
				ty = e.structT("Scope", types.I32)
			case "scope reference":
				ty = e.tt.Ref(e.structT("Scope", types.I32))
			case "index":
				ty = types.Int
			}
			local := f.local(ty)
			ok, fail := f.newBlock(), f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermCall, Callee: direct(callee), Dest: place(mir.ReturnLocal), Target: ok,
				HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: fail, Error: errLocal}, Spawn: mir.NoLocal})
			for _, block := range []mir.BlockID{ok, fail} {
				f.cur = block
				f.ret(0)
			}
			u := unitOf(e, []*mir.Body{f.b}, callee)
			cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
			m := llvm.NewModule("temps", cfg.Target.LLVMTriple, "")
			g := newPackGen(u, 0, e, &cfg, m)
			g.defineHeaders()
			fg := fnGen{g: g, f: &u.Funcs[0], b: f.b, fn: g.defs[0], sig: g.funcSigOf(0)}
			fg.prologue()
			fg.enter(fg.blocks[0])
			if test == "call error" {
				local = errLocal
			}
			// Simulate a prologue that misclassified a local that needs storage.
			fg.ssaLocal = make([]bool, len(f.b.Locals))
			fg.ssaLocal[local] = true
			fg.locals[local], fg.slotSize[local] = addr{}, 0
			ie := source.Guard(test, source.Span{}, func() {
				switch test {
				case "lifetime start", "lifetime end", "edge lifetime start":
					fg.lt = &fnLifetimes{order: []int{0}, bit: make([]int, len(f.b.Locals)),
						locals: []mir.LocalID{local}, in: [][]uint64{{1}}, cur: []uint64{0}}
					switch test {
					case "lifetime start":
						fg.ensureLocalLive(local)
					case "lifetime end":
						fg.lt.setLive(local)
						fg.endLocalLifetime(local)
					case "edge lifetime start":
						fg.emitMissingEdgeStarts(0)
					}
				case "debug declaration":
					f.b.Locals[local].Kind = mir.LocalUser
					f.b.Locals[local].Name = e.in.Intern("missing")
					fg.declareLocals()
				case "call error":
					fg.callTerm(&f.b.Blocks[0].Term)
				case "scope record", "scope reference":
					fg.scopePtr(local)
				case "index":
					fg.placeAddr(f.b.Place(1, mir.Projection{Kind: mir.ProjIndex, A: uint32(local), Type: types.I32}))
				}
			})
			want := fmt.Sprintf("codegen: local _%d has no stack slot or address", local)
			if ie == nil || ie.Runtime || ie.What != want {
				t.Fatalf("raised %v, want typed ICE %q", ie, want)
			}
		})
	}
}

func TestSSATempEmission_InvalidSSAValues(t *testing.T) {
	for _, test := range []struct {
		name string
		want string
	}{
		{"read before definition", "codegen: SSA temporary _%d read before definition"},
		{"duplicate definition", "codegen: invalid definition of SSA temporary _%d"},
		{"aggregate definition", "codegen: invalid definition of SSA temporary _%d"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := newTestEnv()
			pair := e.structT("Pair", types.Int, types.Int)
			f := e.body(e.fn("Assign", []types.TypeID{pair}, types.Void, 0))
			local := f.local(types.Int)
			f.ret(0)
			u := unitOf(e, []*mir.Body{f.b})
			cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
			m := llvm.NewModule("temps", cfg.Target.LLVMTriple, "")
			fg := fnGen{g: newPackGen(u, 0, e, &cfg, m), b: f.b,
				locals: make([]addr, len(f.b.Locals)), ssaLocal: make([]bool, len(f.b.Locals)), ssaVal: make([]llvm.Value, len(f.b.Locals))}
			fg.locals[1] = addr{v: m.ConstIntToPtr(8), align: 8}
			fg.ssaLocal[local] = true
			dst := place(local)
			ie := source.Guard(test.name, source.Span{}, func() {
				switch test.name {
				case "read before definition":
					fg.operand(mir.Copy(dst))
				case "duplicate definition":
					rv := use(mir.Imm(types.Int, 1))
					fg.assign(dst, &rv)
					fg.assign(dst, &rv)
				case "aggregate definition":
					rv := use(mir.Copy(place(1)))
					fg.assign(dst, &rv)
				}
			})
			want := fmt.Sprintf(test.want, local)
			if ie == nil || ie.Runtime || ie.What != want {
				t.Fatalf("raised %v, want typed ICE %q", ie, want)
			}
		})
	}
}
