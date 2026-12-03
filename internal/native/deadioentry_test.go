// Why: mono collects a std.core.IoTable entry's function only when some
// body reads that field, so a const IoTable may name functions the unit
// holds no instance of. LLVM codegen emits each such entry as a pointer to
// a pack-private trap stub; the direct backend must do the same instead of
// stopping the build with an internal error, and the stub must not clash
// when several packs each hold one.
//
// What: TestNativeDeadIoEntryObject (COFF and ELF: the table relocates its
// live entry to the function and its dead entries to a trap stub the
// object defines; no undefined reference to a dead function),
// TestNativeDeadIoEntryFallback (an IoTable entry naming an inline
// intrinsic, or a function value with no instance that is not a dead
// IoTable entry, falls back), TestNativeFnConstWithoutInstanceFallback (a
// fn const naming an inline intrinsic falls back), TestNativeDeadIoEntryWindows
// (linked with lld-link and run: the live entry answers, a dead entry
// traps) and TestNativeDeadIoEntryELFLink (two packs' stubs link with
// ld.lld). TestNativeDeadIoEntryObject, TestNativeDeadIoEntryWindows and
// TestNativeDeadIoEntryELFLink each run the table as a const operand, as a
// var global's value, and as the pointee a var global's *IoTable gets a
// writable copy of (vardata.go).
//
// How: buildDeadIoUnitVia makes IoTable{fa, fb, fc: fn(i64): i64} with fa
// = IoLive (p + 1) and fb, fc functions without an instance, and one
// exported IoCall<k>(sel) per pack that calls fa (sel 0) or fb (else)
// with 41, reading the table as a const operand, through var global IoVar
// holding it, or through var global IoPtr pointing at it.

package native

import (
	"bytes"
	"debug/elf"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

const deadStubPrefix = "mk.dead.ioentry"

// deadIoVia is how each IoCall reaches the table.
type deadIoVia int

const (
	ioViaConst  deadIoVia = iota // a const operand of the body
	ioViaVar                     // var global IoVar, whose value is the table
	ioViaVarPtr                  // var global IoPtr: *IoTable, its pointee a copy of the table
)

// deadIoVias are the three ways, by subtest name.
var deadIoVias = []struct {
	name string
	via  deadIoVia
}{{"const", ioViaConst}, {"var", ioViaVar}, {"var-ptr", ioViaVarPtr}}

// buildDeadIoUnit is buildDeadIoUnitVia through var global IoVar (viaVar)
// or a const operand.
func buildDeadIoUnit(packs int, viaVar bool, tableKey types.Key, fc func(e *testEnv) types.ItemID) (*testEnv, *Unit) {
	if viaVar {
		return buildDeadIoUnitVia(packs, ioViaVar, tableKey, fc)
	}
	return buildDeadIoUnitVia(packs, ioViaConst, tableKey, fc)
}

// buildDeadIoUnitVia returns a unit of packs packs; pack k holds IoCall<k>,
// pack 0 also IoLive and the var global via names. tableKey names the
// table's type.
func buildDeadIoUnitVia(packs int, via deadIoVia, tableKey types.Key, fc func(e *testEnv) types.ItemID) (*testEnv, *Unit) {
	e := newTestEnv()
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64}}, Result: types.I64})
	tableDecl := &types.StructDecl{}
	for _, n := range []string{"fa", "fb", "fc"} {
		tableDecl.Fields = append(tableDecl.Fields, types.FieldDecl{Name: e.in.Intern(n), Type: fnT})
	}
	parts := strings.Split(tableKey.String(), ".")
	mod, name := strings.Join(parts[:len(parts)-1], "."), parts[len(parts)-1]
	tableT := e.tt.Named(e.itemIn(mod, tableKey, name, types.KindStruct, tableDecl), nil)

	liveID := e.fn("IoLive", []types.TypeID{types.I64}, types.I64, 0)
	live := e.body(liveID)
	live.assign(place(0), bin(mir.Add, mir.Copy(place(1)), mir.Imm(types.I64, 1)), live.at(1, 1))
	live.ret(live.at(1, 1))
	deadB := e.fn("IoDeadB", []types.TypeID{types.I64}, types.I64, 0)
	deadC := e.fn("IoDeadC", []types.TypeID{types.I64}, types.I64, 0)
	if fc != nil {
		deadC = fc(e)
	}
	table := e.consts.Intern(types.ConstValue{Type: tableT, Align: 8, Bytes: make([]byte, 24), Relocs: []types.Reloc{
		{Offset: 0, Kind: types.RelocFn, Fn: types.FnRef{Item: liveID}},
		{Offset: 8, Kind: types.RelocFn, Fn: types.FnRef{Item: deadB}},
		{Offset: 16, Kind: types.RelocFn, Fn: types.FnRef{Item: deadC}},
	}})
	ptrT := e.tt.RawPtr(tableT)
	var gVar types.ItemID
	switch via {
	case ioViaVar:
		gVar = e.item("IoVar", types.KindGlobal, &types.GlobalDecl{Type: tableT, Value: table, HasValue: true})
	case ioViaVarPtr:
		ptr := e.consts.Intern(types.ConstValue{Type: ptrT, Align: 8, Bytes: make([]byte, 8),
			Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocData, Data: table}}})
		gVar = e.item("IoPtr", types.KindGlobal, &types.GlobalDecl{Type: ptrT, Value: ptr, HasValue: true})
	}

	u := &Unit{Packs: make([][]int, packs)}
	byItem := map[types.ItemID]int{}
	add := func(b *mir.Body, pack int, sym string) {
		idx := len(u.Funcs)
		u.Packs[pack] = append(u.Packs[pack], idx)
		it := e.items.Get(b.Item)
		u.Funcs = append(u.Funcs, Func{Symbol: sym, Key: it.Key.String(), Item: b.Item, Body: b, Pack: pack})
		byItem[b.Item] = idx
	}
	add(live.b, 0, "mk.main.IoLive")
	for k := range packs {
		name := "IoCall" + strconv.Itoa(k)
		id := e.fn(name, []types.TypeID{types.I64}, types.I64, 0)
		e.items.Get(id).Decl.(*types.FuncDecl).Sig.Extern = true
		f := e.body(id)
		sp := f.at(2, 1)
		var field func(i uint32) mir.Place
		switch via {
		case ioViaVar:
			r := f.local(e.tt.Ref(tableT))
			f.assign(place(r), mir.Rvalue{Kind: mir.RvGlobalRef, Item: gVar}, sp)
			field = func(i uint32) mir.Place {
				return f.b.Place(r, mir.Projection{Kind: mir.ProjDeref, Type: tableT}, mir.Projection{Kind: mir.ProjField, A: i, Type: fnT})
			}
		case ioViaVarPtr:
			r := f.local(e.tt.Ref(ptrT))
			f.assign(place(r), mir.Rvalue{Kind: mir.RvGlobalRef, Item: gVar}, sp)
			field = func(i uint32) mir.Place {
				return f.b.Place(r, mir.Projection{Kind: mir.ProjDeref, Type: ptrT}, mir.Projection{Kind: mir.ProjDeref, Type: tableT},
					mir.Projection{Kind: mir.ProjField, A: i, Type: fnT})
			}
		default:
			tl := f.local(tableT)
			f.assign(place(tl), use(mir.Const(tableT, table)), sp)
			field = func(i uint32) mir.Place {
				return f.b.Place(tl, mir.Projection{Kind: mir.ProjField, A: i, Type: fnT})
			}
		}
		fp := f.local(fnT)
		bA, bB, join, done := f.newBlock(), f.newBlock(), f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(1)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 0, Target: bA}), Default: bB, Span: sp})
		for i, blk := range []mir.BlockID{bA, bB} {
			f.cur = blk
			f.assign(place(fp), use(mir.Copy(field(uint32(i)))), sp)
			f.term(mir.Terminator{Kind: mir.TermGoto, Target: join, Span: sp})
		}
		f.cur = join
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(fp))},
			Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 41)}),
			Dest:   place(0), Target: done, Span: sp})
		f.cur = done
		f.ret(sp)
		add(f.b, k, name)
	}
	u.Lookup = func(item types.ItemID, _ []types.GenericArg) (int, bool) {
		i, ok := byItem[item]
		return i, ok
	}
	if via != ioViaConst {
		u.Globals = append(u.Globals, Global{Item: gVar, Pack: 0})
	}
	return e, u
}

var keyIoTableTest = types.ItemKey("std.core", "IoTable")

// emitDeadIoPack emits pack p, failing on an error or a fallback.
func emitDeadIoPack(t *testing.T, e *testEnv, u *Unit, p int, target types.Target) []byte {
	t.Helper()
	validateUnit(t, e, u)
	res, err := EmitPack(u, p, e, Config{Target: target, Profile: types.Dev})
	if err != nil {
		t.Fatalf("EmitPack(%d) %s: %v", p, target.Name, err)
	}
	if res.FallbackReason != "" {
		t.Fatalf("EmitPack(%d) %s: unexpected FallbackReason %q", p, target.Name, res.FallbackReason)
	}
	return res.Object
}

// varCopyPrefix names a var global's private copy of a pointee.
const varCopyPrefix = "mk.v."

func TestNativeDeadIoEntryObject(t *testing.T) {
	t.Parallel()
	for _, mode := range deadIoVias {
		name, via := mode.name, mode.via
		t.Run("COFF/"+name, func(t *testing.T) {
			e, u := buildDeadIoUnitVia(1, via, keyIoTableTest, nil)
			f, err := pe.NewFile(bytes.NewReader(emitDeadIoPack(t, e, u, 0, types.X86_64Windows)))
			if err != nil {
				t.Fatalf("pe.NewFile: %v", err)
			}
			names := make([]string, len(f.COFFSymbols))
			stub, copied := "", false
			for i := 0; i < len(f.COFFSymbols); i++ {
				s := &f.COFFSymbols[i]
				n, err := s.FullName(f.StringTable)
				if err != nil {
					t.Fatal(err)
				}
				names[i] = n
				if strings.HasPrefix(n, varCopyPrefix) && s.SectionNumber > 0 && f.Sections[s.SectionNumber-1].Name == ".data" {
					copied = true
				}
				if strings.HasPrefix(n, deadStubPrefix) {
					if s.SectionNumber <= 0 {
						t.Fatalf("stub %s is not defined (section %d)", n, s.SectionNumber)
					}
					stub = n
					code, err := f.Sections[s.SectionNumber-1].Data()
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.HasSuffix(code, []byte{0x0F, 0x0B}) {
						t.Errorf("stub %s code % x does not end in ud2", n, code)
					}
				}
				if strings.Contains(n, "IoDead") {
					t.Errorf("object names %s, a function with no instance", n)
				}
				i += int(s.NumberOfAuxSymbols)
			}
			if stub == "" {
				t.Fatalf("no %s* stub defined; symbols %v", deadStubPrefix, names)
			}
			counts := map[string]int{}
			for _, s := range f.Sections {
				if s.Name != ".rdata" && s.Name != ".data" {
					continue
				}
				for _, r := range s.Relocs {
					if r.Type == coffRelAddr64 {
						counts[names[r.SymbolTableIndex]]++
					}
				}
			}
			if counts["mk.main.IoLive"] != 1 || counts[stub] != 2 {
				t.Fatalf("data relocations %v: want IoLive once and %s twice", counts, stub)
			}
			if via == ioViaVarPtr && !copied {
				t.Fatalf("no %s* copy of the table in .data; symbols %v", varCopyPrefix, names)
			}
		})
		t.Run("ELF/"+name, func(t *testing.T) {
			e, u := buildDeadIoUnitVia(1, via, keyIoTableTest, nil)
			f, err := elf.NewFile(bytes.NewReader(emitDeadIoPack(t, e, u, 0, types.X86_64Linux)))
			if err != nil {
				t.Fatalf("elf.NewFile: %v", err)
			}
			syms, err := f.Symbols()
			if err != nil {
				t.Fatal(err)
			}
			stub, copied := "", false
			for _, s := range syms {
				if strings.HasPrefix(s.Name, varCopyPrefix) && s.Section != elf.SHN_UNDEF && s.Section < elf.SHN_LORESERVE &&
					f.Sections[s.Section].Flags&elf.SHF_WRITE != 0 {
					copied = true
				}
				if strings.HasPrefix(s.Name, deadStubPrefix) {
					if s.Section == elf.SHN_UNDEF || elf.ST_TYPE(s.Info) != elf.STT_FUNC {
						t.Fatalf("stub %s: section %v type %v, want a defined function", s.Name, s.Section, elf.ST_TYPE(s.Info))
					}
					stub = s.Name
					code, err := f.Sections[s.Section].Data()
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.HasSuffix(code[s.Value:s.Value+s.Size], []byte{0x0F, 0x0B}) {
						t.Errorf("stub %s code does not end in ud2", s.Name)
					}
				}
				if strings.Contains(s.Name, "IoDead") {
					t.Errorf("object names %s, a function with no instance", s.Name)
				}
			}
			if stub == "" {
				t.Fatalf("no %s* stub defined", deadStubPrefix)
			}
			counts := map[string]int{}
			for _, s := range f.Sections {
				if s.Type != elf.SHT_RELA || strings.HasPrefix(s.Name, ".rela.text") || s.Name == ".rela.eh_frame" || s.Name == ".relamk_funcs" {
					continue
				}
				data, err := s.Data()
				if err != nil {
					t.Fatal(err)
				}
				for off := 0; off+24 <= len(data); off += 24 {
					info := binary.LittleEndian.Uint64(data[off+8:])
					if elf.R_X86_64(info&0xffffffff) != elf.R_X86_64_64 {
						continue
					}
					if si := int(info >> 32); si > 0 && si <= len(syms) {
						counts[syms[si-1].Name]++
					}
				}
			}
			if counts["mk.main.IoLive"] != 1 || counts[stub] != 2 {
				t.Fatalf("data relocations %v: want mk.main.IoLive once and %s twice", counts, stub)
			}
			if via == ioViaVarPtr && !copied {
				t.Fatalf("no %s* copy of the table in a writable section", varCopyPrefix)
			}
		})
	}
}

// TestNativeDeadIoEntryFallback: an IoTable entry naming an inline
// intrinsic (LLVM wraps it), or a function value with no instance in a
// table of another type, cannot be emitted, so the pack falls back to LLVM
// instead of raising an internal error.
func TestNativeDeadIoEntryFallback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		key  types.Key
		fc   func(e *testEnv) types.ItemID
		want string
	}{
		{"intrinsic-entry", keyIoTableTest, func(e *testEnv) types.ItemID {
			return e.fnIn("std.raw", "", "Clz64", []types.TypeID{types.U64}, types.U64, true)
		}, "inline intrinsic function value"},
		{"other-table-type", types.ItemKey("main", "IoTable"), nil, "without an instance"},
	} {
		for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
			t.Run(tc.name+"/"+target.Name, func(t *testing.T) {
				e, u := buildDeadIoUnit(1, false, tc.key, tc.fc)
				validateUnit(t, e, u)
				res, err := EmitPack(u, 0, e, Config{Target: target, Profile: types.Dev})
				if err != nil {
					t.Fatalf("EmitPack: %v", err)
				}
				if !strings.Contains(res.FallbackReason, tc.want) {
					t.Fatalf("FallbackReason %q (object of %d bytes), want %q", res.FallbackReason, len(res.Object), tc.want)
				}
			})
		}
	}
}

// TestNativeFnConstWithoutInstanceFallback: a fn-typed const naming an
// inline intrinsic (LLVM wraps it; the unit holds no instance), stored to a
// local or called through, falls back instead of raising an internal error.
func TestNativeFnConstWithoutInstanceFallback(t *testing.T) {
	t.Parallel()
	for _, call := range []bool{false, true} {
		for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
			name := "store/"
			if call {
				name = "call-value/"
			}
			t.Run(name+target.Name, func(t *testing.T) {
				e := newTestEnv()
				fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.U64}}, Result: types.U64})
				clz := e.fnIn("std.raw", "", "Clz64", []types.TypeID{types.U64}, types.U64, true)
				fc := e.consts.Intern(types.ConstValue{Type: fnT, Align: 8, Bytes: make([]byte, 8),
					Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocFn, Fn: types.FnRef{Item: clz}}}})
				id := e.fn("UseFn", nil, types.U64, 0)
				f := e.body(id)
				sp := f.at(1, 1)
				if call {
					done := f.newBlock()
					f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
						Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Const(fnT, fc)},
						Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U64, 8)}),
						Dest:   place(0), Target: done, Span: sp})
					f.cur = done
				} else {
					l := f.local(fnT)
					f.assign(place(l), use(mir.Const(fnT, fc)), sp)
					f.assign(place(0), use(mir.Imm(types.U64, 0)), sp)
				}
				f.ret(sp)
				u := unitOf(e, []*mir.Body{f.b})
				validateUnit(t, e, u)
				res, err := EmitPack(u, 0, e, Config{Target: target, Profile: types.Dev})
				if err != nil {
					t.Fatalf("EmitPack: %v", err)
				}
				if !strings.Contains(res.FallbackReason, "inline intrinsic function value") {
					t.Fatalf("FallbackReason %q (object of %d bytes), want an inline intrinsic function value", res.FallbackReason, len(res.Object))
				}
			})
		}
	}
}

func TestNativeDeadIoEntryWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	tl := needLLVM(t)
	for _, mode := range deadIoVias {
		via := mode.via
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			e, u := buildDeadIoUnitVia(2, via, keyIoTableTest, nil)
			dir := t.TempDir()
			var objs []string
			for p := range 2 {
				obj := filepath.Join(dir, "p"+strconv.Itoa(p)+".o")
				if err := os.WriteFile(obj, emitDeadIoPack(t, e, u, p, types.X86_64Windows), 0o644); err != nil {
					t.Fatal(err)
				}
				objs = append(objs, obj)
			}
			klib := makeKernel32Lib(t, tl, dir)
			for _, run := range []struct {
				name, call string
				out        string
				code       int
			}{
				{"live0", "IoCall0(i64 0)", "42\n", 0},
				{"live1", "IoCall1(i64 0)", "42\n", 0},
				{"dead0", "IoCall0(i64 1)", "", 0xC000001D},
				{"dead1", "IoCall1(i64 1)", "", 0xC000001D},
			} {
				src := nativeHarnessLL + `
declare i64 @IoCall0(i64)
declare i64 @IoCall1(i64)
define void @mk_start() noreturn nounwind {
  %r = call i64 @` + run.call + `
  call void @h_num(i64 %r)
  call void @h_write(ptr @s.nl, i64 1)
  call void @ExitProcess(i32 0)
  unreachable
}
`
				hobj := compileClang(t, tl, types.X86_64Windows, dir, "io_"+run.name, ".ll", src, "-O0")
				exe := filepath.Join(dir, run.name+".exe")
				args := []string{tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:" + exe}
				args = append(args, objs...)
				runTool(t, append(args, hobj, klib)...)
				out, code := runExeExit(t, exe)
				if out != run.out || code != run.code {
					t.Errorf("%s: exit %#x, output %q; want %#x, %q", run.name, code, out, run.code, run.out)
				}
			}
		})
	}
}

// TestNativeDeadIoEntryELFLink links two x86_64-linux packs that each hold
// a dead-entry table statically with ld.lld: each pack's stub is its own.
func TestNativeDeadIoEntryELFLink(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	if tl.LDLLD == "" && tl.LLD == "" {
		t.Skip("ld.lld not found")
	}
	for _, mode := range deadIoVias {
		e, u := buildDeadIoUnitVia(2, mode.via, keyIoTableTest, nil)
		dir := t.TempDir()
		var objs []string
		for p := range 2 {
			obj := filepath.Join(dir, "p"+strconv.Itoa(p)+".o")
			if err := os.WriteFile(obj, emitDeadIoPack(t, e, u, p, types.X86_64Linux), 0o644); err != nil {
				t.Fatal(err)
			}
			objs = append(objs, obj)
		}
		hobj := compileClang(t, tl, types.X86_64Linux, dir, "io_eh", ".ll", `
declare i64 @IoCall0(i64)
declare i64 @IoCall1(i64)
define ptr @memcpy(ptr %d, ptr %s, i64 %n) nounwind { ret ptr %d }
define ptr @memmove(ptr %d, ptr %s, i64 %n) nounwind { ret ptr %d }
define ptr @memset(ptr %d, i32 %c, i64 %n) nounwind { ret ptr %d }
define i32 @memcmp(ptr %a, ptr %b, i64 %n) nounwind { ret i32 0 }
define void @"mk.std.rt.PanicAt"(i32 %c, ptr %s) noreturn nounwind { unreachable }
define void @_start() noreturn nounwind {
  %a = call i64 @IoCall0(i64 0)
  %b = call i64 @IoCall1(i64 0)
  unreachable
}
`, "-O0")
		args := []string{tl.LDLLD}
		if tl.LDLLD == "" {
			args = []string{tl.LLD, "-flavor", "gnu"}
		}
		args = append(args, "-static", "-e", "_start", "-o", filepath.Join(dir, "io.elf"))
		runTool(t, append(append(args, objs...), hobj)...)
	}
}
