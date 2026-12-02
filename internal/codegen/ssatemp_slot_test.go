// Why: direct stack-slot consumers must report a bad SSA classification.
// What: TestSSATempEmission_DirectSlotGuards covers the paths that bypass placeAddr.
// How: give each consumer a normal emitter with its requested slot omitted.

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
	for _, test := range []string{"lifetime start", "lifetime end", "edge lifetime start", "debug declaration", "call error", "scope record", "scope reference"} {
		t.Run(test, func(t *testing.T) {
			e := newTestEnv()
			bad := e.errItem("Bad", types.I32)
			errs := e.tt.ErrorSet([]types.ErrorMember{{Item: bad}})
			callee := e.fn("MayFail", nil, types.Void, errs)
			f := e.body(e.fn("Caller", nil, types.Void, 0))
			errLocal := f.local(e.tt.ErrorSetType(errs))
			ty := types.I32
			if test == "scope record" {
				ty = e.structT("Scope", types.I32)
			} else if test == "scope reference" {
				ty = e.tt.Ref(e.structT("Scope", types.I32))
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
				}
			})
			want := fmt.Sprintf("codegen: local _%d has no stack slot or address", local)
			if ie == nil || ie.Runtime || ie.What != want {
				t.Fatalf("raised %v, want typed ICE %q", ie, want)
			}
		})
	}
}
