// Why: a var global is defined by exactly one pack and referenced by any other
// pack of the program, so its symbol must be visible to the linker across
// object files on every target the direct backend writes (LLVM's dev
// backend makes it an external, hidden or default-visibility, definition).
//
// What: TestNativeVarGlobalSymbolsCrossPack (the COFF and ELF symbol
// binding of every kind of var global, in the owning and in the referencing
// pack) and TestNativeVarGlobalCrossPackWindows (two native objects linked
// with lld-link and run: the referencing pack reads and writes the owner's
// globals and the owner sees the writes).
//
// How: one unit of two packs holds four var globals (an initialized i64, a
// zero-initialized i64 in .bss, an initialized struct, and a str whose value
// relocates to its bytes). Each table row picks the owning pack; the other
// pack's exported GvMain writes through &global, calls the owner's GvOwner,
// and folds every value it reads into one number the harness checks.

package native

import (
	"bytes"
	"debug/elf"
	"debug/pe"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// varGlobalNames are the symbols of the four globals, owner order.
var varGlobalNames = []string{"mk.main.GvCount", "mk.main.GvZero", "mk.main.GvPair", "mk.main.GvName"}

// varGlobalWant is GvMain's result: see buildVarGlobalUnit.
const varGlobalWant = 16120716

// buildVarGlobalUnit returns a two-pack unit whose globals pack owner
// defines. GvOwner (in pack owner) adds 1 to GvCount and returns
// GvCount + GvZero*100 + GvPair.fb*10000; GvMain (in the other pack) adds 10
// to GvCount (5), stores 7 in GvZero (zero-initialized), stores GvPair.fa+1
// in GvPair.fb (fa is 11), calls GvOwner and returns its result plus
// GvCount*1000000 read after the call: 120716 + 16000000.
func buildVarGlobalUnit(owner int) (*testEnv, *Unit) {
	e := newTestEnv()
	pair := e.structT("GvPairT", types.I64, types.I64)
	pairBytes := make([]byte, 16)
	types.StoreUint(pairBytes[0:], 8, 11)
	types.StoreUint(pairBytes[8:], 8, 0)
	pairVal := e.consts.Intern(types.ConstValue{Type: pair, Align: 8, Bytes: pairBytes})
	gCount := e.item("GvCount", types.KindGlobal, &types.GlobalDecl{Type: types.I64, Value: e.intConst(types.I64, 5), HasValue: true})
	gZero := e.item("GvZero", types.KindGlobal, &types.GlobalDecl{Type: types.I64})
	gPair := e.item("GvPair", types.KindGlobal, &types.GlobalDecl{Type: pair, Value: pairVal, HasValue: true})
	gName := e.item("GvName", types.KindGlobal, &types.GlobalDecl{Type: types.Str, Value: e.strConst("gv-native"), HasValue: true})

	deref := func(f *fnb, l mir.LocalID, t types.TypeID) mir.Place {
		return f.b.Place(l, mir.Projection{Kind: mir.ProjDeref, Type: t})
	}
	ref := func(f *fnb, item types.ItemID, t types.TypeID, sp mir.SpanID) mir.LocalID {
		l := f.local(e.tt.Ref(t))
		f.assign(place(l), mir.Rvalue{Kind: mir.RvGlobalRef, Item: item}, sp)
		return l
	}
	pairB := func(f *fnb, l mir.LocalID, field uint32) mir.Place {
		return f.b.Place(l, mir.Projection{Kind: mir.ProjDeref, Type: pair}, mir.Projection{Kind: mir.ProjField, A: field, Type: types.I64})
	}

	ownerID := e.fn("GvOwner", nil, types.I64, 0)
	o := e.body(ownerID)
	sp := o.at(1, 1)
	oc := ref(o, gCount, types.I64, sp)
	oz := ref(o, gZero, types.I64, sp)
	op := ref(o, gPair, pair, sp)
	ref(o, gName, types.Str, sp) // the owner defines the relocated str
	o.assign(deref(o, oc, types.I64), bin(mir.Add, mir.Copy(deref(o, oc, types.I64)), mir.Imm(types.I64, 1)), sp)
	z100 := o.local(types.I64)
	o.assign(place(z100), bin(mir.Mul, mir.Copy(deref(o, oz, types.I64)), mir.Imm(types.I64, 100)), sp)
	fb := o.local(types.I64)
	o.assign(place(fb), bin(mir.Mul, mir.Copy(pairB(o, op, 1)), mir.Imm(types.I64, 10000)), sp)
	sum := o.local(types.I64)
	o.assign(place(sum), bin(mir.Add, mir.Copy(deref(o, oc, types.I64)), mir.Copy(place(z100))), sp)
	o.assign(place(0), bin(mir.Add, mir.Copy(place(sum)), mir.Copy(place(fb))), sp)
	o.ret(sp)

	mainID := e.fn("GvMain", nil, types.I64, 0)
	e.items.Get(mainID).Decl.(*types.FuncDecl).Sig.Extern = true
	m := e.body(mainID)
	sp = m.at(2, 1)
	mc := ref(m, gCount, types.I64, sp)
	mz := ref(m, gZero, types.I64, sp)
	mp := ref(m, gPair, pair, sp)
	ref(m, gName, types.Str, sp)
	m.assign(deref(m, mc, types.I64), bin(mir.Add, mir.Copy(deref(m, mc, types.I64)), mir.Imm(types.I64, 10)), sp)
	m.assign(deref(m, mz, types.I64), use(mir.Imm(types.I64, 7)), sp)
	m.assign(pairB(m, mp, 1), bin(mir.Add, mir.Copy(pairB(m, mp, 0)), mir.Imm(types.I64, 1)), sp)
	r := m.local(types.I64)
	after := m.newBlock()
	m.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: ownerID}},
		Dest:   place(r), Target: after, Span: sp})
	m.cur = after
	big := m.local(types.I64)
	m.assign(place(big), bin(mir.Mul, mir.Copy(deref(m, mc, types.I64)), mir.Imm(types.I64, 1000000)), sp)
	m.assign(place(0), bin(mir.Add, mir.Copy(place(r)), mir.Copy(place(big))), sp)
	m.ret(sp)

	other := 1 - owner
	u := &Unit{Packs: [][]int{nil, nil}}
	byItem := map[types.ItemID]int{}
	for _, fp := range []struct {
		f    *fnb
		pack int
		sym  string
	}{{o, owner, "mk.main.GvOwner"}, {m, other, "GvMain"}} {
		idx := len(u.Funcs)
		u.Packs[fp.pack] = append(u.Packs[fp.pack], idx)
		it := e.items.Get(fp.f.b.Item)
		u.Funcs = append(u.Funcs, Func{Symbol: fp.sym, Key: it.Key.String(), Item: fp.f.b.Item, Body: fp.f.b, Pack: fp.pack})
		byItem[fp.f.b.Item] = idx
	}
	u.Lookup = func(item types.ItemID, args []types.GenericArg) (int, bool) {
		i, ok := byItem[item]
		return i, ok
	}
	for _, g := range []types.ItemID{gCount, gZero, gPair, gName} {
		u.Globals = append(u.Globals, Global{Item: g, Pack: owner})
	}
	return e, u
}

// emitVarGlobalPack emits pack p of u for target.
func emitVarGlobalPack(t *testing.T, e *testEnv, u *Unit, p int, target types.Target) []byte {
	t.Helper()
	for _, f := range u.Funcs {
		if err := f.Body.Validate(&mir.Env{Types: e.tt}); err != nil {
			t.Fatalf("%s: invalid test MIR: %v", f.Symbol, err)
		}
	}
	res, err := EmitPack(u, p, e, Config{Target: target, Profile: types.Dev})
	if err != nil {
		t.Fatalf("EmitPack(%d): %v", p, err)
	}
	if res.FallbackReason != "" {
		t.Fatalf("EmitPack(%d): unexpected FallbackReason %q", p, res.FallbackReason)
	}
	return res.Object
}

func TestNativeVarGlobalSymbolsCrossPack(t *testing.T) {
	t.Parallel()
	for _, owner := range []int{0, 1} {
		e, u := buildVarGlobalUnit(owner)
		other := 1 - owner
		t.Run("COFF/owner"+strconv.Itoa(owner), func(t *testing.T) {
			def := coffSymbolsByName(t, emitVarGlobalPack(t, e, u, owner, types.X86_64Windows))
			ref := coffSymbolsByName(t, emitVarGlobalPack(t, e, u, other, types.X86_64Windows))
			for _, name := range varGlobalNames {
				d, ok := def[name]
				if !ok {
					t.Errorf("owner pack: no symbol %s", name)
					continue
				}
				if d.StorageClass != coffSymClassExternal || d.SectionNumber <= 0 {
					t.Errorf("owner pack: %s has storage class %d, section %d; want EXTERNAL (2), defined", name, d.StorageClass, d.SectionNumber)
				}
				r, ok := ref[name]
				if !ok {
					t.Errorf("referencing pack: no symbol %s", name)
					continue
				}
				if r.StorageClass != coffSymClassExternal || r.SectionNumber != 0 {
					t.Errorf("referencing pack: %s has storage class %d, section %d; want EXTERNAL (2), undefined", name, r.StorageClass, r.SectionNumber)
				}
			}
		})
		t.Run("ELF/owner"+strconv.Itoa(owner), func(t *testing.T) {
			def := elfSymbolsByName(t, emitVarGlobalPack(t, e, u, owner, types.X86_64Linux))
			ref := elfSymbolsByName(t, emitVarGlobalPack(t, e, u, other, types.X86_64Linux))
			for _, name := range varGlobalNames {
				d, ok := def[name]
				if !ok {
					t.Errorf("owner pack: no symbol %s", name)
					continue
				}
				if elf.ST_BIND(d.Info) != elf.STB_GLOBAL || d.Section == elf.SHN_UNDEF || elf.ST_VISIBILITY(d.Other) != elf.STV_HIDDEN {
					t.Errorf("owner pack: %s is %v %v in section %v; want GLOBAL HIDDEN, defined", name, elf.ST_BIND(d.Info), elf.ST_VISIBILITY(d.Other), d.Section)
				}
				r, ok := ref[name]
				if !ok {
					t.Errorf("referencing pack: no symbol %s", name)
					continue
				}
				if elf.ST_BIND(r.Info) != elf.STB_GLOBAL || r.Section != elf.SHN_UNDEF {
					t.Errorf("referencing pack: %s is %v in section %v; want GLOBAL, undefined", name, elf.ST_BIND(r.Info), r.Section)
				}
			}
		})
	}
}

func coffSymbolsByName(t *testing.T, obj []byte) map[string]*pe.COFFSymbol {
	t.Helper()
	f, err := pe.NewFile(bytes.NewReader(obj))
	if err != nil {
		t.Fatalf("pe.NewFile: %v", err)
	}
	out := map[string]*pe.COFFSymbol{}
	for i := 0; i < len(f.COFFSymbols); i++ {
		s := &f.COFFSymbols[i]
		name, err := s.FullName(f.StringTable)
		if err != nil {
			t.Fatalf("symbol %d name: %v", i, err)
		}
		if _, dup := out[name]; !dup {
			out[name] = s
		}
		i += int(s.NumberOfAuxSymbols)
	}
	return out
}

func elfSymbolsByName(t *testing.T, obj []byte) map[string]elf.Symbol {
	t.Helper()
	f, err := elf.NewFile(bytes.NewReader(obj))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}
	syms, err := f.Symbols()
	if err != nil {
		t.Fatalf("elf symbols: %v", err)
	}
	out := map[string]elf.Symbol{}
	for _, s := range syms {
		out[s.Name] = s
	}
	return out
}

func TestNativeVarGlobalCrossPackWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	tl := needLLVM(t)
	for _, owner := range []int{0, 1} {
		t.Run("owner"+strconv.Itoa(owner), func(t *testing.T) {
			t.Parallel()
			e, u := buildVarGlobalUnit(owner)
			dir := t.TempDir()
			var objs []string
			for p := range 2 {
				obj := filepath.Join(dir, "p"+strconv.Itoa(p)+".o")
				if err := os.WriteFile(obj, emitVarGlobalPack(t, e, u, p, types.X86_64Windows), 0o644); err != nil {
					t.Fatal(err)
				}
				objs = append(objs, obj)
			}
			klib := makeKernel32Lib(t, tl, dir)
			src := nativeHarnessLL + `
declare i64 @GvMain()
define void @mk_start() noreturn nounwind {
  %r = call i64 @GvMain()
  call void @h_num(i64 %r)
  call void @h_write(ptr @s.nl, i64 1)
  %ok = icmp eq i64 %r, ` + strconv.Itoa(varGlobalWant) + `
  %code = select i1 %ok, i32 0, i32 3
  call void @ExitProcess(i32 %code)
  unreachable
}
`
			hobj := compileClang(t, tl, types.X86_64Windows, dir, "gv_h", ".ll", src, "-O0")
			exe := filepath.Join(dir, "gv.exe")
			args := []string{tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:" + exe}
			args = append(args, objs...)
			runTool(t, append(args, hobj, klib)...)
			out, code := runExeExit(t, exe)
			if code != 0 || out != strconv.Itoa(varGlobalWant)+"\n" {
				t.Fatalf("GvMain: exit %d, output %q; want 0, %q", code, out, strconv.Itoa(varGlobalWant)+"\n")
			}
		})
	}
}

// TestNativeVarGlobalCrossPackELFLink links the two x86_64-linux packs
// statically with ld.lld: the referencing pack's relocations against the
// owner's hidden globals must resolve.
func TestNativeVarGlobalCrossPackELFLink(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	if tl.LDLLD == "" && tl.LLD == "" {
		t.Skip("ld.lld not found")
	}
	for _, owner := range []int{0, 1} {
		e, u := buildVarGlobalUnit(owner)
		dir := t.TempDir()
		var objs []string
		for p := range 2 {
			obj := filepath.Join(dir, "p"+strconv.Itoa(p)+".o")
			if err := os.WriteFile(obj, emitVarGlobalPack(t, e, u, p, types.X86_64Linux), 0o644); err != nil {
				t.Fatal(err)
			}
			objs = append(objs, obj)
		}
		hobj := compileClang(t, tl, types.X86_64Linux, dir, "gv_eh", ".ll", `
declare i64 @GvMain()
define ptr @memcpy(ptr %d, ptr %s, i64 %n) nounwind { ret ptr %d }
define ptr @memmove(ptr %d, ptr %s, i64 %n) nounwind { ret ptr %d }
define ptr @memset(ptr %d, i32 %c, i64 %n) nounwind { ret ptr %d }
define i32 @memcmp(ptr %a, ptr %b, i64 %n) nounwind { ret i32 0 }
define void @"mk.std.rt.PanicAt"(i32 %c, ptr %s) noreturn nounwind { unreachable }
define void @_start() noreturn nounwind {
  %r = call i64 @GvMain()
  unreachable
}
`, "-O0")
		args := []string{tl.LDLLD}
		if tl.LDLLD == "" {
			args = []string{tl.LLD, "-flavor", "gnu"}
		}
		args = append(args, "-static", "-e", "_start", "-o", filepath.Join(dir, "gv.elf"))
		runTool(t, append(append(args, objs...), hobj)...)
	}
}
