// Why: a const with a section clause is a global of its own in its
// owning pack: LLVM codegen (sectionConst) defines "mk.<key>" in the named
// section, kept whether or not a body reads it. The direct backend has no
// custom sections, so an owning pack must fall back instead of dropping
// the section and leaving the value in .rdata. Another pack reads the
// const's value as a plain const, in both backends, and stays native.
//
// What: TestNativeSectionConstFallback.
//
// How: one const Boot section ".mkboot" listed in Unit.Globals; pack 0
// holds UseBoot, which reads Boot or not; Boot is owned by pack 0 or by
// pack 1 (Other), and a const without a section is the control.

package native

import (
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestNativeSectionConstFallback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		section string
		owner   int
		read    bool
		want    string
	}{
		{"owner-unread", ".mkboot", 0, false, "custom section global"},
		{"owner-read", ".mkboot", 0, true, "custom section global"},
		{"owner-other-name", "mkdata", 0, true, "custom section global"},
		{"other-pack-reads", ".mkboot", 1, true, ""},
		{"no-section", "", 0, true, ""},
	} {
		for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
			t.Run(tc.name+"/"+target.Name, func(t *testing.T) {
				e := newTestEnv()
				boot := e.item("Boot", types.KindConst, &types.ConstDecl{Type: types.U64,
					Value: e.intConst(types.U64, 0x1BADB002), HasValue: true, Section: tc.section})
				id := e.fn("UseBoot", nil, types.U64, 0)
				e.items.Get(id).Decl.(*types.FuncDecl).Sig.Extern = true
				f := e.body(id)
				if tc.read {
					r := f.local(e.tt.Ref(types.U64))
					f.assign(place(r), mir.Rvalue{Kind: mir.RvGlobalRef, Item: boot}, f.at(1, 1))
					f.assign(place(0), mir.Rvalue{Kind: mir.RvConstRef, Item: boot, Type: types.U64}, f.at(1, 1))
				} else {
					f.assign(place(0), use(mir.Imm(types.U64, 1)), f.at(1, 1))
				}
				f.ret(f.at(2, 1))
				oid := e.fn("Other", nil, types.U64, 0)
				e.items.Get(oid).Decl.(*types.FuncDecl).Sig.Extern = true
				o := e.body(oid)
				o.assign(place(0), use(mir.Imm(types.U64, 2)), o.at(1, 1))
				o.ret(o.at(1, 1))
				u := unitOf(e, []*mir.Body{f.b, o.b})
				u.Packs = [][]int{{0}, {1}}
				u.Funcs[1].Pack = 1
				u.Globals = []Global{{Item: boot, Pack: tc.owner}}
				validateUnit(t, e, u)
				res, err := EmitPack(u, 0, e, Config{Target: target, Profile: types.Dev})
				if err != nil {
					t.Fatalf("EmitPack: %v", err)
				}
				if tc.want == "" {
					if res.FallbackReason != "" || len(res.Object) == 0 {
						t.Fatalf("FallbackReason %q, object of %d bytes: want a native object", res.FallbackReason, len(res.Object))
					}
					return
				}
				if !strings.Contains(res.FallbackReason, tc.want) {
					t.Fatalf("FallbackReason %q (object of %d bytes), want %q", res.FallbackReason, len(res.Object), tc.want)
				}
			})
		}
	}
}
