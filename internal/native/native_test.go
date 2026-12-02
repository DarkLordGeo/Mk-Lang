// Why: the direct x86-64 dev backend must enforce pack-level fallback rules
// and emit structurally valid PE/COFF (Windows) and ELF64 (Linux) object
// files with accurate COMDATs, FuncRow descriptors, and unwind metadata.
//
// What: MIR test environment helpers, fallback predicate tests
// (TestCanEmitPackFallbacks), debug/pe + debug/elf + llvm-objdump/llvm-readobj
// object tests (TestCOFFAndELFStructure), and encoder/COFF-overflow unit tests.
//
// How: constructs small valid MIR units without importing lower/check/codegen,
// invokes EmitPack for Win64 and Linux x86-64, parses objects with Go stdlib
// debug/pe and debug/elf, and verifies disassembly and unwind info via LLVM.

package native

import (
	"bytes"
	"context"
	"debug/elf"
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

type testEnv struct {
	in      *source.Interner
	tt      *types.Table
	items   *types.Items
	consts  *types.ConstTable
	mod     types.ModuleID
	mu      sync.Mutex
	layouts map[types.TypeID]*types.Layout
	mods    map[string]types.ModuleID
}

func newTestEnv() *testEnv {
	in := source.NewInterner()
	items := types.NewItems()
	consts := types.NewConstTable()
	e := &testEnv{
		in:      in,
		items:   items,
		consts:  consts,
		tt:      types.NewTable(in, items, consts),
		layouts: make(map[types.TypeID]*types.Layout),
		mods:    make(map[string]types.ModuleID),
	}
	e.mod = items.AddModule(&types.Module{Path: "main"})
	e.mods["main"] = e.mod
	return e
}

func (e *testEnv) Table() *types.Table       { return e.tt }
func (e *testEnv) Items() *types.Items       { return e.items }
func (e *testEnv) Consts() *types.ConstTable { return e.consts }
func (e *testEnv) Path(source.FileID) string { return "main/t.mk" }
func (e *testEnv) LineCol(p source.Pos) source.LineCol {
	return source.LineCol{Line: p.Off/100 + 1, Col: p.Off%100 + 1}
}
func (e *testEnv) Facts(types.TypeID) types.Facts {
	return types.Facts{Freeze: true}
}

func alignUpTest(n uint64, a uint32) uint64 {
	if a <= 1 {
		return n
	}
	return (n + uint64(a) - 1) / uint64(a) * uint64(a)
}

func (e *testEnv) sa(t types.TypeID) (uint64, uint32) {
	ty := e.tt.Get(t)
	switch ty.Kind {
	case types.KVoid, types.KNever:
		return 0, 1
	case types.KBool:
		return 1, 1
	case types.KChar:
		return 4, 4
	case types.KInt, types.KFloat:
		return uint64(ty.Bits) / 8, uint32(ty.Bits) / 8
	case types.KIntPtr, types.KRef, types.KMut, types.KRawPtr, types.KFn:
		return 8, 8
	case types.KStr, types.KSlice, types.KMutSlice:
		return 16, 8
	}
	l := e.Layout(t)
	return l.Shape.Size, l.Shape.Align
}

func (e *testEnv) Layout(t types.TypeID) *types.Layout {
	e.mu.Lock()
	l, ok := e.layouts[t]
	e.mu.Unlock()
	if ok {
		return l
	}
	l = e.compute(t)
	e.mu.Lock()
	e.layouts[t] = l
	e.mu.Unlock()
	return l
}

func (e *testEnv) structOf(ts []types.TypeID, pack uint32) *types.Layout {
	l := &types.Layout{}
	off, align := uint64(0), uint32(1)
	for _, ft := range ts {
		s, a := e.sa(ft)
		if pack != 0 {
			a = min(a, pack)
		}
		off = alignUpTest(off, a)
		l.Fields = append(l.Fields, types.FieldLayout{Offset: off, Type: ft})
		off += s
		align = max(align, a)
	}
	l.Shape = types.Shape{Size: alignUpTest(off, align), Align: align}
	return l
}

func (e *testEnv) tagged(tagSize uint8, own bool, discrs []uint64, variants [][]types.TypeID) *types.Layout {
	pa := uint32(1)
	for _, v := range variants {
		for _, ft := range v {
			_, a := e.sa(ft)
			pa = max(pa, a)
		}
	}
	start := alignUpTest(uint64(tagSize), pa)
	l := &types.Layout{HasTag: true, Tag: types.TagLayout{Offset: 0, Size: tagSize}}
	end := uint64(tagSize)
	for i, v := range variants {
		vl := types.VariantLayout{Discr: discrs[i]}
		off := start
		if own {
			va := uint32(1)
			for _, ft := range v {
				_, a := e.sa(ft)
				va = max(va, a)
			}
			off = alignUpTest(uint64(tagSize), va)
		}
		for _, ft := range v {
			s, a := e.sa(ft)
			off = alignUpTest(off, a)
			vl.Fields = append(vl.Fields, types.FieldLayout{Offset: off, Type: ft})
			off += s
		}
		end = max(end, off)
		l.Variants = append(l.Variants, vl)
	}
	align := max(pa, uint32(tagSize))
	l.Shape = types.Shape{Size: alignUpTest(end, align), Align: align}
	return l
}

func (e *testEnv) compute(t types.TypeID) *types.Layout {
	ty := e.tt.Get(t)
	switch ty.Kind {
	case types.KNamed:
		it := e.items.Get(ty.Item)
		switch d := it.Decl.(type) {
		case *types.StructDecl:
			var ts []types.TypeID
			for _, f := range d.Fields {
				ts = append(ts, f.Type)
			}
			l := e.structOf(ts, d.Packed)
			if d.Align > l.Shape.Align {
				l.Shape.Align = d.Align
				l.Shape.Size = alignUpTest(l.Shape.Size, d.Align)
			}
			return l
		case *types.EnumDecl:
			var discrs []uint64
			var vs [][]types.TypeID
			for _, v := range d.Variants {
				discrs = append(discrs, v.Discr)
				var fs []types.TypeID
				for _, f := range v.Fields {
					fs = append(fs, f.Type)
				}
				vs = append(vs, fs)
			}
			size := types.EnumTagBytes(discrs)
			if d.Tag != types.NoType {
				s, _ := e.sa(d.Tag)
				size = uint8(s)
			}
			return e.tagged(size, false, discrs, vs)
		}
	case types.KRecord:
		var ts []types.TypeID
		for _, f := range ty.Fields {
			ts = append(ts, f.Type)
		}
		return e.structOf(ts, 0)
	case types.KArray:
		s, a := e.sa(ty.Elem)
		cv := e.consts.Get(ty.Len.Value)
		n := types.LoadUint(cv.Bytes, len(cv.Bytes))
		return &types.Layout{Shape: types.Shape{Size: s * n, Align: a}}
	case types.KOptional:
		if types.NicheOptional(e.tt.Kind(ty.Elem)) {
			s, a := e.sa(ty.Elem)
			return &types.Layout{
				Shape:    types.Shape{Size: s, Align: a},
				HasTag:   true,
				Tag:      types.TagLayout{Offset: 0, Size: 8, Niche: true},
				Variants: []types.VariantLayout{{Discr: 0}, {Discr: 1, Fields: []types.FieldLayout{{Offset: 0, Type: ty.Elem}}}},
			}
		}
		return e.tagged(1, false, []uint64{0, 1}, [][]types.TypeID{nil, {ty.Elem}})
	case types.KErrorUnion, types.KErrorSet:
		var discrs []uint64
		var vs [][]types.TypeID
		if ty.Kind == types.KErrorUnion {
			discrs = append(discrs, 0)
			if ty.Elem == types.Void {
				vs = append(vs, nil)
			} else {
				vs = append(vs, []types.TypeID{ty.Elem})
			}
		}
		for _, mem := range e.tt.Members(ty.Errors) {
			ed := e.items.Get(mem.Item).Decl.(*types.ErrorDecl)
			discrs = append(discrs, uint64(ed.Code))
			var fs []types.TypeID
			for _, f := range ed.Fields {
				fs = append(fs, f.Type)
			}
			vs = append(vs, fs)
		}
		return e.tagged(4, true, discrs, vs)
	}
	panic("testEnv: no layout for " + e.tt.TypeString(t, nil))
}

func (e *testEnv) item(name string, kind types.ItemKind, d types.Decl) types.ItemID {
	return e.items.AddItem(&types.Item{Module: e.mod, Name: e.in.Intern(name), Kind: kind,
		Key: types.ItemKey("main", name), Decl: d})
}

func (e *testEnv) itemIn(mod string, key types.Key, name string, kind types.ItemKind, d types.Decl) types.ItemID {
	id, ok := e.mods[mod]
	if !ok {
		id = e.items.AddModule(&types.Module{Path: mod})
		e.mods[mod] = id
	}
	return e.items.AddItem(&types.Item{Module: id, Name: e.in.Intern(name), Kind: kind, Key: key, Decl: d})
}

func (e *testEnv) fn(name string, params []types.TypeID, result types.TypeID, errs types.ErrorSetID) types.ItemID {
	sig := types.Signature{Name: e.in.Intern(name), Result: result, Errors: errs}
	for i, p := range params {
		sig.Params = append(sig.Params, types.Param{Name: e.in.Intern("p" + string(rune('a'+i))), Type: p})
	}
	id := e.item(name, types.KindFunc, &types.FuncDecl{Sig: sig})
	e.items.Get(id).Decl.(*types.FuncDecl).Sig.Item = id
	return id
}

func (e *testEnv) fnIn(mod, owner, name string, params []types.TypeID, result types.TypeID, intrinsic bool) types.ItemID {
	sig := types.Signature{Name: e.in.Intern(name), Result: result}
	for i, p := range params {
		sig.Params = append(sig.Params, types.Param{Name: e.in.Intern("p" + string(rune('a'+i))), Type: p})
	}
	key := types.ItemKey(mod, name)
	if owner != "" {
		key = types.MemberKey(mod, owner, name)
	}
	id := e.itemIn(mod, key, name, types.KindFunc, &types.FuncDecl{Sig: sig, Bodiless: true, Intrinsic: intrinsic})
	e.items.Get(id).Decl.(*types.FuncDecl).Sig.Item = id
	return id
}

func (e *testEnv) errItem(name string, fields ...types.TypeID) types.ItemID {
	d := &types.ErrorDecl{Code: types.ErrorCode(types.ItemKey("main", name))}
	for i, f := range fields {
		d.Fields = append(d.Fields, types.FieldDecl{Name: e.in.Intern("f" + string(rune('a'+i))), Type: f})
	}
	return e.item(name, types.KindError, d)
}

func (e *testEnv) structT(name string, fields ...types.TypeID) types.TypeID {
	d := &types.StructDecl{}
	for i, f := range fields {
		d.Fields = append(d.Fields, types.FieldDecl{Name: e.in.Intern("f" + string(rune('a'+i))), Type: f})
	}
	return e.tt.Named(e.item(name, types.KindStruct, d), nil)
}

func (e *testEnv) enumT(name string, tag types.TypeID, discrs []uint64, payloads ...[]types.TypeID) types.TypeID {
	d := &types.EnumDecl{Tag: tag}
	for i, ds := range discrs {
		v := types.VariantDecl{Name: e.in.Intern("V" + string(rune('A'+i))), Discr: ds}
		if i < len(payloads) {
			for _, f := range payloads[i] {
				v.Fields = append(v.Fields, types.FieldDecl{Type: f})
			}
		}
		d.Variants = append(d.Variants, v)
	}
	return e.tt.Named(e.item(name, types.KindEnum, d), nil)
}

func (e *testEnv) intConst(t types.TypeID, n uint64) types.ConstID {
	s, a := e.sa(t)
	b := make([]byte, s)
	types.StoreUint(b, int(s), n)
	return e.consts.Intern(types.ConstValue{Type: t, Align: a, Bytes: b})
}

func (e *testEnv) strConst(s string) types.ConstID {
	data := e.consts.Intern(types.ConstValue{Type: types.U8, Align: 1, Bytes: append([]byte(s), 0)})
	buf := make([]byte, 16)
	types.StoreUint(buf[8:], 8, uint64(len(s)))
	return e.consts.Intern(types.ConstValue{
		Type:   types.Str,
		Align:  8,
		Bytes:  buf,
		Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocData, Data: data}},
	})
}

type fnb struct {
	e    *testEnv
	item types.ItemID
	b    *mir.Body
	cur  mir.BlockID
}

func (e *testEnv) body(item types.ItemID) *fnb {
	sig := &e.items.Get(item).Decl.(*types.FuncDecl).Sig
	b := mir.NewBody(item, source.Span{File: 1, Start: 0, End: 1}, sig.ReturnType(e.tt))
	for _, p := range sig.Params {
		b.AddParam(p.Type, p.Name, 0)
	}
	f := &fnb{e: e, item: item, b: b}
	f.cur = b.AddBlock(mir.OriginBody, mir.NoDefer)
	return f
}

func (f *fnb) at(ln, col uint32) mir.SpanID {
	return f.b.AddSpan(source.Span{File: 1, Start: (ln-1)*100 + col - 1, End: (ln-1)*100 + col})
}

func (f *fnb) local(t types.TypeID) mir.LocalID {
	return f.b.AddLocal(mir.Local{Type: t, Kind: mir.LocalTemp, Loop: mir.NoLoop})
}

func (f *fnb) assign(p mir.Place, rv mir.Rvalue, sp mir.SpanID) {
	blk := &f.b.Blocks[f.cur]
	blk.Stmts = append(blk.Stmts, mir.Statement{Kind: mir.StAssign, Place: p, Rvalue: rv, Span: sp})
}

func (f *fnb) newBlock() mir.BlockID { return f.b.AddBlock(mir.OriginBody, mir.NoDefer) }
func (f *fnb) term(t mir.Terminator) { f.b.Blocks[f.cur].Term = t }
func (f *fnb) ret(sp mir.SpanID)     { f.term(mir.Terminator{Kind: mir.TermReturn, Span: sp}) }
func place(l mir.LocalID) mir.Place  { return mir.LocalPlace(l) }
func use(o mir.Operand) mir.Rvalue   { return mir.Rvalue{Kind: mir.RvUse, A: o} }
func bin(op mir.BinOp, a, b mir.Operand) mir.Rvalue {
	return mir.Rvalue{Kind: mir.RvBinary, Bin: op, A: a, B: b}
}

func unitOf(e *testEnv, bodies []*mir.Body, bodiless ...types.ItemID) *Unit {
	u := &Unit{Packs: [][]int{nil}}
	byItem := map[types.ItemID]int{}
	for _, b := range bodies {
		idx := len(u.Funcs)
		u.Packs[0] = append(u.Packs[0], idx)
		it := e.items.Get(b.Item)
		u.Funcs = append(u.Funcs, Func{Symbol: "mk." + it.Key.String(), Key: it.Key.String(), Item: b.Item, Body: b})
		byItem[b.Item] = idx
	}
	for _, id := range bodiless {
		idx := len(u.Funcs)
		it := e.items.Get(id)
		sym := "mk." + it.Key.String()
		if it.Decl.(*types.FuncDecl).Sig.Extern {
			sym = e.in.Str(it.Name)
		}
		u.Funcs = append(u.Funcs, Func{Symbol: sym, Key: it.Key.String(), Item: id, Pack: -1})
		byItem[id] = idx
	}
	u.Lookup = func(item types.ItemID, args []types.GenericArg) (int, bool) {
		i, ok := byItem[item]
		return i, ok
	}
	return u
}

func emitPackObj(t *testing.T, e *testEnv, u *Unit, cfg Config) []byte {
	t.Helper()
	for _, f := range u.Funcs {
		if f.Body != nil {
			if err := f.Body.Validate(&mir.Env{Types: e.tt}); err != nil {
				t.Fatalf("%s: invalid test MIR: %v", f.Symbol, err)
			}
		}
	}
	res, err := EmitPack(u, 0, e, cfg)
	if err != nil {
		if ie, ok := err.(*InternalError); ok {
			t.Fatalf("EmitPack: %v\n%s", err, ie.IE.Stack)
		}
		t.Fatalf("EmitPack: %v", err)
	}
	if res.FallbackReason != "" {
		t.Fatalf("unexpected FallbackReason: %s", res.FallbackReason)
	}
	return res.Object
}

func needLLVM(t *testing.T) *toolchain.Tools {
	t.Helper()
	tl, err := toolchain.Discover(toolchain.Options{})
	if err != nil {
		t.Skipf("LLVM toolchain not found: %v", err)
	}
	return tl
}

func runTool(t *testing.T, argv ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%q: %v\n%s", argv, err, out)
	}
	return string(out)
}

func TestCanEmitPackFallbacks(t *testing.T) {
	t.Parallel()
	simpleUnit := func(fnName string, customize func(e *testEnv, fd *types.FuncDecl, f *fnb, u *Unit)) (*testEnv, *Unit) {
		e := newTestEnv()
		fnID := e.fn(fnName, []types.TypeID{types.I64}, types.I64, 0)
		f := e.body(fnID)
		f.assign(place(0), use(mir.Copy(place(1))), f.at(1, 1))
		f.ret(f.at(1, 1))
		u := unitOf(e, []*mir.Body{f.b})
		fd := e.items.Get(fnID).Decl.(*types.FuncDecl)
		if customize != nil {
			customize(e, fd, f, u)
		}
		return e, u
	}

	mustFallback := func(name string, e *testEnv, u *Unit, cfg Config, wantSub string) {
		t.Run(name, func(t *testing.T) {
			res, err := EmitPack(u, 0, e, cfg)
			if err != nil {
				t.Fatalf("EmitPack error: %v", err)
			}
			if res.FallbackReason == "" {
				t.Fatalf("expected fallback (%q), got object (%d bytes)", wantSub, len(res.Object))
			}
			if !strings.Contains(res.FallbackReason, wantSub) {
				t.Fatalf("FallbackReason = %q, want substring %q", res.FallbackReason, wantSub)
			}
		})
	}

	e0, u0 := simpleUnit("Ok", nil)
	base := Config{Target: types.X86_64Windows, Profile: types.Dev}
	mustFallback("arm64-target", e0, u0, Config{Target: types.Aarch64Linux, Profile: types.Dev}, "non-x86-64")
	mustFallback("macos-target", e0, u0, Config{Target: types.X86_64Macos, Profile: types.Dev}, "unsupported target OS")
	mustFallback("release-profile", e0, u0, Config{Target: types.X86_64Windows, Profile: types.Release}, "optimized profile")
	mustFallback("debug", e0, u0, Config{Target: types.X86_64Windows, Profile: types.Dev, Debug: true}, "debug info")
	mustFallback("cover", e0, u0, Config{Target: types.X86_64Windows, Profile: types.Dev, Cover: true}, "coverage")
	mustFallback("pgo-gen", e0, u0, Config{Target: types.X86_64Windows, Profile: types.Dev, PGOGen: true}, "PGO")
	mustFallback("pgo-use", e0, u0, Config{Target: types.X86_64Windows, Profile: types.Dev, HasPGO: true}, "PGO")
	mustFallback("general-regs", e0, u0, Config{Target: types.X86_64Windows, Profile: types.Dev, GeneralRegsOnly: true}, "general-regs-only")
	mustFallback("library", e0, u0, Config{Target: types.X86_64Windows, Profile: types.Dev, Library: true}, "library")
	mustFallback("trap-form", e0, u0, Config{Target: types.X86_64Windows, Profile: types.Dev, TrapForm: true}, "trap-form")

	eNaked, uNaked := simpleUnit("NakedFn", func(_ *testEnv, fd *types.FuncDecl, _ *fnb, _ *Unit) { fd.Naked = true })
	mustFallback("naked-fn", eNaked, uNaked, base, "inline asm")

	eAsm, uAsm := simpleUnit("AsmFn", func(_ *testEnv, _ *types.FuncDecl, f *fnb, _ *Unit) {
		f.b.Blocks[0].Stmts = append([]mir.Statement{{Kind: mir.StAsm}}, f.b.Blocks[0].Stmts...)
	})
	mustFallback("inline-asm", eAsm, uAsm, base, "inline asm")

	eSec, uSec := simpleUnit("SecFn", func(_ *testEnv, fd *types.FuncDecl, _ *fnb, _ *Unit) { fd.Section = ".custom" })
	mustFallback("custom-section", eSec, uSec, base, "custom section")

	eCPU, uCPU := simpleUnit("CpuFn", func(_ *testEnv, fd *types.FuncDecl, _ *fnb, _ *Unit) { fd.Sig.CPU = []string{"avx2"} })
	mustFallback("cpu-attr", eCPU, uCPU, base, "cpu function")

	eSimdT, uSimdT := simpleUnit("SimdT", func(e *testEnv, _ *types.FuncDecl, f *fnb, _ *Unit) {
		simdID := e.itemIn("std.simd", types.ItemKey("std.simd", "Vec4"), "Vec4", types.KindStruct, &types.StructDecl{Fields: []types.FieldDecl{{Type: types.F32}}})
		f.local(e.tt.Named(simdID, nil))
	})
	mustFallback("simd-type", eSimdT, uSimdT, base, "simd type")

	eSimdI, uSimdI := simpleUnit("SimdI", func(e *testEnv, _ *types.FuncDecl, f *fnb, _ *Unit) {
		simdFn := e.fnIn("std.simd", "", "AddF32x4", nil, types.Void, true)
		cont := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: simdFn}}, Target: cont})
		f.cur = cont
		f.ret(f.at(1, 1))
	})
	mustFallback("simd-intrinsic", eSimdI, uSimdI, base, "simd intrinsic")

	eSpawn, uSpawn := simpleUnit("SpawnFn", func(e *testEnv, _ *types.FuncDecl, f *fnb, _ *Unit) {
		cal := e.fnIn("main", "", "Worker", nil, types.Void, false)
		cont := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.LocalID(1), Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: cal}}, Target: cont})
		f.cur = cont
		f.ret(f.at(1, 1))
	})
	mustFallback("task-spawn", eSpawn, uSpawn, base, "task spawn")

	eJoin, uJoin := simpleUnit("JoinFn", func(_ *testEnv, _ *types.FuncDecl, f *fnb, _ *Unit) {
		f.b.Blocks[0].Stmts = append([]mir.Statement{{Kind: mir.StJoin}}, f.b.Blocks[0].Stmts...)
	})
	mustFallback("join-stmt", eJoin, uJoin, base, "structured concurrency")

	eBodiless, uBodiless := simpleUnit("BodilessFn", func(_ *testEnv, _ *types.FuncDecl, _ *fnb, u *Unit) {
		u.Funcs[0].Body = nil
	})
	mustFallback("bodiless-in-pack", eBodiless, uBodiless, base, "bodiless")

	eGSec, uGSec := simpleUnit("GSecFn", func(e *testEnv, _ *types.FuncDecl, _ *fnb, u *Unit) {
		gid := e.item("SecG", types.KindGlobal, &types.GlobalDecl{Type: types.I64, Section: ".rocustom"})
		u.Globals = append(u.Globals, Global{Item: gid, Pack: 0, Define: true})
	})
	mustFallback("custom-global-section", eGSec, uGSec, base, "custom section global")

	eAlign, uAlign := simpleUnit("BigAlign", func(e *testEnv, _ *types.FuncDecl, f *fnb, _ *Unit) {
		al := e.item("Al32", types.KindStruct, &types.StructDecl{Align: 32, Fields: []types.FieldDecl{{Type: types.I64}}})
		f.local(e.tt.Named(al, nil))
	})
	mustFallback("over-16B-align", eAlign, uAlign, base, "alignment")

	eTail, uTail := simpleUnit("TailFn", func(_ *testEnv, _ *types.FuncDecl, f *fnb, _ *Unit) {
		f.term(mir.Terminator{Kind: mir.TermTailCall})
	})
	mustFallback("tail-call", eTail, uTail, base, "tail call")
}

func TestCOFFAndELFStructure(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	initConst := e.intConst(types.I64, 77)
	gInit := e.item("Counter", types.KindGlobal, &types.GlobalDecl{Type: types.I64, Value: initConst, HasValue: true})
	gBss := e.item("ZeroBuf", types.KindGlobal, &types.GlobalDecl{Type: types.I64})

	addID := e.fn("Add", []types.TypeID{types.I64, types.I64}, types.I64, 0)
	add := e.body(addID)
	add.assign(place(0), bin(mir.Add, mir.Copy(place(1)), mir.Copy(place(2))), add.at(2, 3))
	add.ret(add.at(2, 3))

	useID := e.fn("UseAll", []types.TypeID{types.I64}, types.I64, 0)
	uFn := e.body(useID)
	strL := uFn.local(types.Str)
	uFn.assign(place(strL), use(mir.Const(types.Str, e.strConst("hello-native"))), uFn.at(4, 3))
	gPtr := uFn.local(e.tt.Ref(types.I64))
	uFn.assign(place(gPtr), mir.Rvalue{Kind: mir.RvGlobalRef, Item: gInit}, uFn.at(5, 3))
	bPtr := uFn.local(e.tt.Ref(types.I64))
	uFn.assign(place(bPtr), mir.Rvalue{Kind: mir.RvGlobalRef, Item: gBss}, uFn.at(6, 3))
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64}, {Type: types.I64}}, Result: types.I64})
	fp := uFn.local(fnT)
	uFn.assign(place(fp), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: addID}}, uFn.at(7, 3))
	res := uFn.local(types.I64)
	done := uFn.newBlock()
	args := uFn.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(1))}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 5)})
	uFn.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(fp))}, Args: args, Dest: place(res), Target: done, Span: uFn.at(8, 3)})
	uFn.cur = done
	uFn.assign(place(0), use(mir.Copy(place(res))), uFn.at(9, 3))
	uFn.ret(uFn.at(9, 3))

	u := unitOf(e, []*mir.Body{add.b, uFn.b})
	u.Globals = []Global{
		{Item: gInit, Pack: 0, Define: true},
		{Item: gBss, Pack: 0, Define: true},
	}

	tl := needLLVM(t)
	objdump := filepath.Join(tl.Dir, "llvm-objdump"+filepath.Ext(tl.Clang))
	readobj := filepath.Join(tl.Dir, "llvm-readobj"+filepath.Ext(tl.Clang))

	t.Run("COFF", func(t *testing.T) {
		obj := emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev})
		pf, err := pe.NewFile(bytes.NewReader(obj))
		if err != nil {
			t.Fatalf("pe.NewFile: %v", err)
		}
		if pf.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
			t.Fatalf("Machine = %#x, want AMD64", pf.Machine)
		}
		counts := map[string]int{}
		for _, s := range pf.Sections {
			counts[s.Name]++
		}
		for _, req := range []string{".text", ".mkfn$M", ".pdata", ".xdata", ".rdata", ".data", ".bss"} {
			if counts[req] == 0 {
				t.Fatalf("missing COFF section %q in %v", req, counts)
			}
		}
		if counts[".xdata"] != 1 {
			t.Fatalf(".xdata count = %d, want 1 shared unwind record", counts[".xdata"])
		}
		p := filepath.Join(t.TempDir(), "pack_win.o")
		if err := os.WriteFile(p, obj, 0o644); err != nil {
			t.Fatal(err)
		}
		dis := runTool(t, objdump, "-d", "-r", p)
		if !strings.Contains(dis, "mk.main.Add") || !strings.Contains(dis, "mk.main.UseAll") {
			t.Fatalf("objdump missing expected symbols:\n%s", dis)
		}
		unwind := runTool(t, readobj, "--unwind", p)
		if !strings.Contains(unwind, "ExceptionHandling") && !strings.Contains(unwind, "UnwindInformation") {
			t.Fatalf("unexpected llvm-readobj --unwind output:\n%s", unwind)
		}
	})

	t.Run("ELF", func(t *testing.T) {
		obj := emitPackObj(t, e, u, Config{Target: types.X86_64Linux, Profile: types.Dev})
		ef, err := elf.NewFile(bytes.NewReader(obj))
		if err != nil {
			t.Fatalf("elf.NewFile: %v", err)
		}
		if ef.Machine != elf.EM_X86_64 || ef.Type != elf.ET_REL {
			t.Fatalf("ELF header = (%v, %v), want (EM_X86_64, ET_REL)", ef.Machine, ef.Type)
		}
		hasSec := func(name string) *elf.Section {
			for _, s := range ef.Sections {
				if s.Name == name {
					return s
				}
			}
			return nil
		}
		for _, req := range []string{".text.mk.main.Add", ".text.mk.main.UseAll", "mk_funcs", ".eh_frame", ".note.GNU-stack", ".rodata", ".data.rel.ro", ".data", ".bss"} {
			if hasSec(req) == nil {
				t.Fatalf("missing ELF section %q", req)
			}
		}
		if gn := hasSec(".note.GNU-stack"); gn.Flags != 0 || gn.Type != elf.SHT_PROGBITS {
			t.Fatalf(".note.GNU-stack flags=%v type=%v", gn.Flags, gn.Type)
		}
		p := filepath.Join(t.TempDir(), "pack_linux.o")
		if err := os.WriteFile(p, obj, 0o644); err != nil {
			t.Fatal(err)
		}
		dis := runTool(t, objdump, "-d", "-r", p)
		if !strings.Contains(dis, "mk.main.Add") || !strings.Contains(dis, "mk.main.UseAll") {
			t.Fatalf("objdump missing expected ELF symbols:\n%s", dis)
		}
		if _, err := exec.LookPath(readobj); err == nil {
			_ = runTool(t, readobj, "--sections", "--relocs", p)
		}
	})
}

func TestCOFFRelocOverflow(t *testing.T) {
	t.Parallel()
	// Verify > 65535 relocations in a single section encode IMAGE_SCN_LNK_NRELOC_OVFL + Sentinel entry.
	const n = 65540
	a := newX64Asm()
	relocs := make([]Reloc, n)
	for range relocs {
		a.callSym("ext.Target")
	}
	code, relocs := a.bytes()
	mod := &ObjModule{
		Funcs: []*FuncSym{{
			Name:     "mk.main.BigReloc",
			Code:     code,
			Relocs:   relocs,
			Align:    16,
			HasFrame: true,
		}},
		Externs: map[string]bool{"ext.Target": true},
	}
	raw, err := buildCOFF(mod)
	if err != nil {
		t.Fatalf("buildCOFF overflow: %v", err)
	}
	pf, err := pe.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("pe.NewFile: %v", err)
	}
	var text *pe.Section
	for _, s := range pf.Sections {
		if s.Name == ".text" {
			text = s
			break
		}
	}
	if text == nil {
		t.Fatal("missing .text section")
	}
	const lnkNRelocOvfl = 0x01000000
	if text.Characteristics&lnkNRelocOvfl == 0 {
		t.Fatalf("Characteristics = %#x, missing IMAGE_SCN_LNK_NRELOC_OVFL", text.Characteristics)
	}
	if text.NumberOfRelocations != 0xFFFF {
		t.Fatalf("NumberOfRelocations = %d, want 65535", text.NumberOfRelocations)
	}
}
