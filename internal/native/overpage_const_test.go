// Why: lld-link places an x86_64 Windows image section at a multiple of its
// section alignment only (4096 unless the link asks for more), and COFF
// section flags stop at 8192, so LLVM codegen moves every static datum
// aligned over a page into its own section and raises the image's
// alignment. The direct backend writes plain .rdata/.data, so a pack that
// can emit such a const, however the pack reaches it, must fall back.
//
// What: TestNativeOverPageConstFallback (every way a pack reaches a const:
// operands at any depth of data relocation, const and global items, call
// arguments, aggregate operands, a panic message, a var global's value, a
// const item the pack owns), TestNativeOverPageConstBoundary (a page-aligned
// const stays native on Windows; Linux keeps the over-page alignment in
// the ELF section as LLVM does), and TestCOFFRefusesOverPageDatum.
//
// How: each case builds a one-pack unit whose only path to an 8192-aligned
// datum is the one under test and checks EmitPack's FallbackReason; the
// boundary cases read the object's section alignment with debug/pe and
// debug/elf.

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

// overPageChain is a datum aligned align and the pointer consts that reach
// it through one, two and three data relocations.
type overPageChain struct {
	big              types.ConstID // u8 bytes, aligned align
	p1, p2, p3       types.ConstID // &u8, &&u8, &&&u8
	ref1, ref2, ref3 types.TypeID
	strBig           types.ConstID // a str whose data pointer is big
}

func newOverPageChain(e *testEnv, align uint32) overPageChain {
	const text = "page"
	var c overPageChain
	c.big = e.consts.Intern(types.ConstValue{Type: types.U8, Align: align, Bytes: []byte(text)})
	c.ref1 = e.tt.Ref(types.U8)
	c.ref2 = e.tt.Ref(c.ref1)
	c.ref3 = e.tt.Ref(c.ref2)
	ptr := func(t types.TypeID, to types.ConstID) types.ConstID {
		return e.consts.Intern(types.ConstValue{Type: t, Align: 8, Bytes: make([]byte, 8),
			Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocData, Data: to}}})
	}
	c.p1 = ptr(c.ref1, c.big)
	c.p2 = ptr(c.ref2, c.p1)
	c.p3 = ptr(c.ref3, c.p2)
	buf := make([]byte, 16)
	types.StoreUint(buf[8:], 8, uint64(len(text)))
	c.strBig = e.consts.Intern(types.ConstValue{Type: types.Str, Align: 8, Bytes: buf,
		Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocData, Data: c.big}}})
	return c
}

// overPageUnit builds UseC(): i64, which returns 0 after build adds the
// path under test, as a one-pack unit.
func overPageUnit(e *testEnv, build func(f *fnb, u *Unit, sp mir.SpanID)) *Unit {
	id := e.fn("UseC", nil, types.I64, 0)
	f := e.body(id)
	sp := f.at(1, 1)
	u := &Unit{}
	build(f, u, sp)
	f.assign(place(0), use(mir.Imm(types.I64, 0)), sp)
	f.ret(sp)
	nu := unitOf(e, []*mir.Body{f.b})
	nu.Globals = u.Globals
	return nu
}

// overPageCases is every path a pack can take to the chain's datum.
func overPageCases() []struct {
	name  string
	build func(e *testEnv, c overPageChain) *Unit
} {
	type tc = struct {
		name  string
		build func(e *testEnv, c overPageChain) *Unit
	}
	useConst := func(t func(c overPageChain) types.TypeID, id func(c overPageChain) types.ConstID) func(e *testEnv, c overPageChain) *Unit {
		return func(e *testEnv, c overPageChain) *Unit {
			return overPageUnit(e, func(f *fnb, _ *Unit, sp mir.SpanID) {
				l := f.local(t(c))
				f.assign(place(l), use(mir.Const(t(c), id(c))), sp)
			})
		}
	}
	return []tc{
		{"operand/depth1", useConst(func(c overPageChain) types.TypeID { return c.ref1 }, func(c overPageChain) types.ConstID { return c.p1 })},
		{"operand/depth2", useConst(func(c overPageChain) types.TypeID { return c.ref2 }, func(c overPageChain) types.ConstID { return c.p2 })},
		{"operand/depth3", useConst(func(c overPageChain) types.TypeID { return c.ref3 }, func(c overPageChain) types.ConstID { return c.p3 })},
		{"operand/str-data", useConst(func(overPageChain) types.TypeID { return types.Str }, func(c overPageChain) types.ConstID { return c.strBig })},
		{"const-item/depth2", func(e *testEnv, c overPageChain) *Unit {
			ci := e.item("CRef2", types.KindConst, &types.ConstDecl{Type: c.ref2, Value: c.p2, HasValue: true})
			return overPageUnit(e, func(f *fnb, _ *Unit, sp mir.SpanID) {
				l := f.local(c.ref2)
				f.assign(place(l), mir.Rvalue{Kind: mir.RvConstRef, Item: ci}, sp)
			})
		}},
		{"global-ref-of-const/depth0", func(e *testEnv, c overPageChain) *Unit {
			ci := e.item("CBig", types.KindConst, &types.ConstDecl{Type: types.U8, Value: c.big, HasValue: true})
			return overPageUnit(e, func(f *fnb, _ *Unit, sp mir.SpanID) {
				l := f.local(c.ref1)
				f.assign(place(l), mir.Rvalue{Kind: mir.RvGlobalRef, Item: ci}, sp)
			})
		}},
		{"call-arg/depth2", func(e *testEnv, c overPageChain) *Unit {
			sink := e.fn("Sink", []types.TypeID{c.ref2}, types.Void, 0)
			id := e.fn("UseC", nil, types.I64, 0)
			f := e.body(id)
			sp := f.at(1, 1)
			v := f.local(types.Void)
			cont := f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
				Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: sink}},
				Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Const(c.ref2, c.p2)}),
				Dest:   place(v), Target: cont, Span: sp})
			f.cur = cont
			f.assign(place(0), use(mir.Imm(types.I64, 0)), sp)
			f.ret(sp)
			return unitOf(e, []*mir.Body{f.b}, sink)
		}},
		{"aggregate-operand/depth2", func(e *testEnv, c overPageChain) *Unit {
			holder := e.structT("Holder", c.ref2)
			return overPageUnit(e, func(f *fnb, _ *Unit, sp mir.SpanID) {
				l := f.local(holder)
				f.assign(place(l), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(holder).Item,
					Ops: f.b.AddOperands(mir.Const(c.ref2, c.p2))}, sp)
			})
		}},
		{"panic-message/depth1", func(e *testEnv, c overPageChain) *Unit {
			id := e.fn("UseC", nil, types.I64, 0)
			f := e.body(id)
			sp := f.at(1, 1)
			f.term(mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicAssert, HasMsg: true,
				Msg: mir.Const(types.Str, c.strBig), Span: sp})
			return unitOf(e, []*mir.Body{f.b})
		}},
		{"var-global-value/depth2", func(e *testEnv, c overPageChain) *Unit {
			g := e.item("GRef2", types.KindGlobal, &types.GlobalDecl{Type: c.ref2, Value: c.p2, HasValue: true})
			return overPageUnit(e, func(_ *fnb, u *Unit, _ mir.SpanID) {
				u.Globals = append(u.Globals, Global{Item: g, Pack: 0})
			})
		}},
		{"const-item-in-pack/depth0", func(e *testEnv, c overPageChain) *Unit {
			ci := e.item("CPack", types.KindConst, &types.ConstDecl{Type: types.U8, Value: c.big, HasValue: true})
			return overPageUnit(e, func(_ *fnb, u *Unit, _ mir.SpanID) {
				u.Globals = append(u.Globals, Global{Item: ci, Pack: 0})
			})
		}},
	}
}

func TestNativeOverPageConstFallback(t *testing.T) {
	t.Parallel()
	for _, tc := range overPageCases() {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv()
			u := tc.build(e, newOverPageChain(e, 8192))
			validateUnit(t, e, u)
			res, err := EmitPack(u, 0, e, Config{Target: types.X86_64Windows, Profile: types.Dev})
			if err != nil {
				t.Fatalf("EmitPack: %v", err)
			}
			if !strings.Contains(res.FallbackReason, "over-page Windows") {
				t.Fatalf("FallbackReason %q, want an over-page Windows fallback (object of %d bytes)", res.FallbackReason, len(res.Object))
			}
		})
	}
}

func TestNativeOverPageConstBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range overPageCases() {
		t.Run("windows-4096/"+tc.name, func(t *testing.T) {
			e := newTestEnv()
			u := tc.build(e, newOverPageChain(e, 4096))
			validateUnit(t, e, u)
			obj := emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev})
			f, err := pe.NewFile(bytes.NewReader(obj))
			if err != nil {
				t.Fatalf("pe.NewFile: %v", err)
			}
			if !coffHasAlign(f, 4096) {
				t.Fatalf("no COFF data section aligned 4096")
			}
		})
		t.Run("linux-8192/"+tc.name, func(t *testing.T) {
			e := newTestEnv()
			u := tc.build(e, newOverPageChain(e, 8192))
			validateUnit(t, e, u)
			obj := emitPackObj(t, e, u, Config{Target: types.X86_64Linux, Profile: types.Dev})
			f, err := elf.NewFile(bytes.NewReader(obj))
			if err != nil {
				t.Fatalf("elf.NewFile: %v", err)
			}
			found := false
			for _, s := range f.Sections {
				if s.Flags&elf.SHF_ALLOC != 0 && s.Flags&elf.SHF_EXECINSTR == 0 && s.Addralign >= 8192 {
					found = true
				}
			}
			if !found {
				t.Fatalf("no ELF data section aligned 8192")
			}
		})
	}
}

// coffHasAlign reports whether some non-code section of f is aligned to
// exactly align (the IMAGE_SCN_ALIGN_* field).
func coffHasAlign(f *pe.File, align uint32) bool {
	for _, s := range f.Sections {
		if s.Characteristics&coffScnCntCode != 0 {
			continue
		}
		if s.Characteristics&0x00F00000 == coffAlignFlag(align) {
			return true
		}
	}
	return false
}

// TestCOFFRefusesOverPageDatum: the COFF writer cannot place a datum
// aligned over a page, read-only, writable or zero-initialized, so it
// returns an error (EmitPack's fallback) instead of writing it at 4096.
func TestCOFFRefusesOverPageDatum(t *testing.T) {
	t.Parallel()
	for _, ds := range []DataSym{
		{Name: "mk.c.1", Bytes: []byte("page"), Align: 8192, Hidden: true},
		{Name: "mk.main.W", Bytes: []byte("page"), Align: 8192, Writable: true, Hidden: true},
		{Name: "mk.main.Z", Align: 65536, Writable: true, Hidden: true, BSS: true, BSSSize: 8},
	} {
		t.Run(ds.Name, func(t *testing.T) {
			d := ds
			_, err := buildCOFF(&ObjModule{Data: []*DataSym{&d}, Externs: map[string]bool{}})
			if err == nil || !strings.Contains(err.Error(), "over-page Windows") {
				t.Fatalf("buildCOFF of a datum aligned %d: err %v, want an over-page Windows error", d.Align, err)
			}
		})
	}
	d := DataSym{Name: "mk.c.1", Bytes: []byte("page"), Align: 4096, Hidden: true}
	if _, err := buildCOFF(&ObjModule{Data: []*DataSym{&d}, Externs: map[string]bool{}}); err != nil {
		t.Fatalf("buildCOFF of a page-aligned datum: %v", err)
	}
}

// validateUnit validates every test body of u.
func validateUnit(t *testing.T, e *testEnv, u *Unit) {
	t.Helper()
	for _, f := range u.Funcs {
		if f.Body == nil {
			continue
		}
		if err := f.Body.Validate(&mir.Env{Types: e.tt}); err != nil {
			t.Fatalf("%s: invalid test MIR: %v", f.Symbol, err)
		}
	}
}
