// Why: a function that ends in `become`, the callee it jumps to, a spawned
// function and the thunk a pack makes for each spawned callee need line rows
// at their statements, and a backtrace must walk through them to the right
// lines: a tail call leaves no frame behind, and a thunk runs between the
// runtime and the spawned function.
//
// What: buildTailSpawnUnit, TestNativeTailSpawnLinesCOFF,
// TestNativeTailSpawnLinesELF, TestNativeTailSpawnBacktraceWindows and
// TestNativeTailSpawnLinesELFLink, each with the unit in one pack and in two,
// and the Windows harness the epilogue tests share (tsHarnessWin).
//
// How: Walk steps by `become` to itself, then to Leaf; WalkV reaches Leaf
// through a fn value; Leaf's checked multiply traps to PanicAt when its
// argument is large. Spawner and Spawner2 spawn W, so a pack holding one of
// them holds a thunk mk.main.W.go, declared at its first spawn. The objects'
// line tables are read back with llvm-readobj and debug/dwarf. The Windows
// executable prints RtlCaptureStackBackTrace's frames from Leaf, W and
// PanicAt, and llvm-symbolizer maps them through the PDB; the static ELF's
// call and jump sites are symbolized through its DWARF.

package native

import (
	"debug/pe"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// tsUnit is buildTailSpawnUnit's unit and, per pack, every function's line
// table in object order (the pack's members, then its thunk).
type tsUnit struct {
	e    *testEnv
	u    *Unit
	want [][]lineFn
}

// tsBig is Main's argument that makes Leaf's multiply trap.
const tsBig = 4_000_000_000_000_000_000

// buildTailSpawnUnit builds Leaf (t.mk:110), Walk (100), WalkV (120), W
// (130), Main (140), Spawner (150, spawning W at 152) and Spawner2 (160,
// spawning at 162); with twoPacks Spawner2 is alone in pack 1, so each pack
// has its own thunk of W.
func buildTailSpawnUnit(twoPacks bool) tsUnit {
	e := newTestEnv()
	i64T, u8p := types.I64, e.tt.RawPtr(types.U8)
	trace := e.fn("h_trace", nil, types.Void, 0)
	td := e.items.Get(trace).Decl.(*types.FuncDecl)
	td.Sig.Extern, td.Bodiless = true, true
	ioT := e.tt.Named(e.itemIn("std.core", types.ItemKey("std.core", "Io"), "Io", types.KindStruct,
		&types.StructDecl{Fields: []types.FieldDecl{{Type: types.U64}, {Type: types.U64}}}), nil)
	words := make([]types.FieldDecl, 16)
	for i := range words {
		words[i] = types.FieldDecl{Type: types.U64}
	}
	scopeT := e.tt.Named(e.itemIn("std.core", types.ItemKey("std.core", "Scope"), "Scope", types.KindStruct,
		&types.StructDecl{Fields: words}), nil)
	rs := e.tt.Ref(scopeT)
	thunkT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: e.tt.RawPtr(ioT)}, {Type: u8p}, {Type: u8p}}, Result: types.Bool})
	alloc := e.fnIn("std.task", "", "SpawnAlloc", []types.TypeID{rs, i64T, i64T, u8p}, u8p, false)
	spawnEntry := e.fnIn("std.task", "", "Spawn", []types.TypeID{rs, thunkT, u8p}, types.Void, false)

	at := func(f *fnb, ln, col uint32) mir.SpanID { return f.b.AddSpan(lineSpan(lineFileT, ln, col)) }
	decl := func(f *fnb, ln uint32) { f.b.Spans[0] = lineSpan(lineFileT, ln, 1) }
	var bodies []*mir.Body

	// Leaf(n, k): y := k * 3 (traps when k is large), h_trace(), y + n.
	leafID := e.fn("Leaf", []types.TypeID{i64T, i64T}, i64T, 0)
	leaf := e.body(leafID)
	decl(leaf, 110)
	y := leaf.local(i64T)
	leaf.assign(place(y), bin(mir.Mul, cpl(2), i64(3)), at(leaf, 111, 5))
	callTo(leaf, trace, types.Void, at(leaf, 112, 5))
	leaf.assign(place(0), bin(mir.Add, cpl(y), cpl(1)), at(leaf, 113, 9))
	leaf.ret(at(leaf, 113, 2))
	bodies = append(bodies, leaf.b)

	// Walk(n, k): become Leaf(n, k) when n is 0, else become Walk(n-1, k+1).
	walkID := e.fn("Walk", []types.TypeID{i64T, i64T}, i64T, 0)
	walk := e.body(walkID)
	decl(walk, 100)
	c := walk.local(types.Bool)
	walk.assign(place(c), bin(mir.Eq, cpl(1), i64(0)), at(walk, 101, 8))
	zero, step := walk.newBlock(), walk.newBlock()
	walk.term(mir.Terminator{Kind: mir.TermSwitch, On: cpl(c),
		Cases: walk.b.AddCases(mir.SwitchCase{Value: 1, Target: zero}), Default: step, Span: at(walk, 101, 5)})
	walk.cur = zero
	become(walk, directCallee(leafID), at(walk, 102, 9), cpl(1), cpl(2))
	walk.cur = step
	n1 := tmp(walk, i64T, bin(mir.Sub, cpl(1), i64(1)), at(walk, 103, 5))
	k1 := tmp(walk, i64T, bin(mir.Add, cpl(2), i64(1)), at(walk, 104, 5))
	become(walk, directCallee(walkID), at(walk, 105, 5), n1, k1)
	bodies = append(bodies, walk.b)

	// WalkV(n, k): become Leaf(n, k) through a fn value.
	walkVID := e.fn("WalkV", []types.TypeID{i64T, i64T}, i64T, 0)
	wv := e.body(walkVID)
	decl(wv, 120)
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: i64T}, {Type: i64T}}, Result: i64T})
	fv := wv.local(fnT)
	wv.assign(place(fv), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: leafID}, Type: fnT}, at(wv, 121, 5))
	become(wv, mir.Callee{Kind: mir.CallValue, Value: cpl(fv)}, at(wv, 122, 5), cpl(1), cpl(2))
	bodies = append(bodies, wv.b)

	// W(a): h_trace(), the spawned function.
	wID := e.fn("W", []types.TypeID{i64T}, types.Void, 0)
	w := e.body(wID)
	decl(w, 130)
	callTo(w, trace, types.Void, at(w, 131, 5))
	w.ret(at(w, 132, 5))
	bodies = append(bodies, w.b)

	// Spawner(s, a) at line: b := a + 1; s.go W(b).
	spawner := func(name string, line uint32) *mir.Body {
		id := e.fn(name, []types.TypeID{rs, i64T}, types.Void, 0)
		f := e.body(id)
		decl(f, line)
		b := tmp(f, i64T, bin(mir.Add, cpl(2), i64(1)), at(f, line+1, 5))
		d := f.local(types.Void)
		after := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: 1, Callee: directCallee(wID),
			Args: f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: b}), Dest: place(d), Target: after, Span: at(f, line+2, 5)})
		f.cur = after
		f.ret(at(f, line+3, 5))
		return f.b
	}
	sp1, sp2 := spawner("Spawner", 150), spawner("Spawner2", 160)

	// Main(s, big): Walk(3, big), WalkV(0, that), both spawners; returns
	// WalkV's result.
	mainID := e.fn("Main", []types.TypeID{rs, i64T}, i64T, 0)
	m := e.body(mainID)
	decl(m, 140)
	r1 := callTo(m, walkID, i64T, at(m, 141, 5), i64(3), cpl(2))
	r2 := callTo(m, walkVID, i64T, at(m, 142, 5), i64(0), cpl(r1))
	callTo(m, sp1.Item, types.Void, at(m, 143, 5), cpl(1), i64(5))
	callTo(m, sp2.Item, types.Void, at(m, 144, 5), cpl(1), i64(7))
	m.assign(place(0), use(cpl(r2)), at(m, 145, 5))
	m.ret(at(m, 145, 5))
	bodies = append(bodies, m.b, sp1, sp2)

	u := unitOf(e, bodies, trace, alloc, spawnEntry)
	const file = "main/t.mk"
	rows := map[string][]lineRow{
		"mk.main.Leaf":     {{110, 1}, {111, 5}, {112, 5}, {113, 9}, {113, 2}},
		"mk.main.Walk":     {{100, 1}, {101, 8}, {101, 5}, {102, 9}, {103, 5}, {104, 5}, {105, 5}},
		"mk.main.WalkV":    {{120, 1}, {121, 5}, {122, 5}},
		"mk.main.W":        {{130, 1}, {131, 5}, {132, 5}},
		"mk.main.Main":     {{140, 1}, {141, 5}, {142, 5}, {143, 5}, {144, 5}, {145, 5}},
		"mk.main.Spawner":  {{150, 1}, {151, 5}, {152, 5}, {153, 5}},
		"mk.main.Spawner2": {{160, 1}, {161, 5}, {162, 5}, {163, 5}},
	}
	tables := func(fis []int, thunkLine uint32) []lineFn {
		var out []lineFn
		for _, fi := range fis {
			s := u.Funcs[fi].Symbol
			out = append(out, lineFn{s, file, rows[s]})
		}
		return append(out, lineFn{"mk.main.W.go", file, []lineRow{{thunkLine, 5}}})
	}
	if !twoPacks {
		return tsUnit{e: e, u: u, want: [][]lineFn{tables(u.Packs[0], 152)}}
	}
	var p0, p1 []int
	for _, fi := range u.Packs[0] {
		if u.Funcs[fi].Item == sp2.Item {
			u.Funcs[fi].Pack = 1
			p1 = append(p1, fi)
		} else {
			p0 = append(p0, fi)
		}
	}
	u.Packs = [][]int{p0, p1}
	return tsUnit{e: e, u: u, want: [][]lineFn{tables(p0, 152), tables(p1, 162)}}
}

// tsLayouts are buildTailSpawnUnit's two layouts.
var tsLayouts = []struct {
	name string
	two  bool
}{{"one-pack", false}, {"two-packs", true}}

// TestNativeTailSpawnLinesCOFF: llvm-readobj --codeview finds each
// function's rows, the thunk's at its spawn, and the thunk, a file-local
// function, is a local procedure.
func TestNativeTailSpawnLinesCOFF(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	readobj := llvmTool(t, tl, "llvm-readobj")
	for _, lay := range tsLayouts {
		t.Run(lay.name, func(t *testing.T) {
			t.Parallel()
			ts := buildTailSpawnUnit(lay.two)
			for p := range ts.u.Packs {
				path := filepath.Join(t.TempDir(), "pack.o")
				if err := os.WriteFile(path, emitLinePack(t, ts.e, ts.e, ts.u, p, types.X86_64Windows), 0o644); err != nil {
					t.Fatal(err)
				}
				out := runTool(t, readobj, "--codeview", path)
				if strings.Contains(strings.ToLower(out), "warning") || strings.Contains(strings.ToLower(out), "error") {
					t.Fatalf("pack %d: llvm-readobj reports a problem:\n%s", p, out)
				}
				got := parseCodeViewLines(t, out)
				for _, w := range ts.want[p] {
					g, ok := got[w.sym]
					switch {
					case !ok:
						t.Errorf("pack %d: %s has no FunctionLineTable; tables: %v", p, w.sym, mapKeys(got))
					case g.file != coffLinePath(w.file):
						t.Errorf("pack %d: %s: file %q, want %q", p, w.sym, g.file, coffLinePath(w.file))
					case !slices.Equal(g.rows, w.rows):
						t.Errorf("pack %d: %s: rows %v, want %v", p, w.sym, g.rows, w.rows)
					}
				}
				if len(got) != len(ts.want[p]) {
					t.Errorf("pack %d: %d line tables, want %d: %v", p, len(got), len(ts.want[p]), mapKeys(got))
				}
				procs := codeViewProcKinds(out)
				for _, w := range ts.want[p] {
					name := strings.TrimPrefix(w.sym, "mk.")
					want := "S_GPROC32"
					if w.sym == "mk.main.W.go" {
						name, want = w.sym, "S_LPROC32"
					}
					if procs[name] != want {
						t.Errorf("pack %d: procedure %s is %q, want %s (procedures %v)", p, name, procs[name], want, procs)
					}
				}
			}
		})
	}
}

// codeViewProcKinds maps each procedure's DisplayName in llvm-readobj
// --codeview output to its record kind.
func codeViewProcKinds(out string) map[string]string {
	kinds := map[string]string{}
	kindRe := regexp.MustCompile(`^Kind: (S_[GL]PROC32\w*) `)
	kind := ""
	for _, ln := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		ln = strings.TrimSpace(ln)
		if m := kindRe.FindStringSubmatch(ln); m != nil {
			kind = m[1]
			continue
		}
		if kind != "" && strings.HasPrefix(ln, "DisplayName: ") {
			kinds[strings.TrimPrefix(ln, "DisplayName: ")] = kind
			kind = ""
		}
	}
	return kinds
}

// TestNativeTailSpawnLinesELF: debug/dwarf reads one line sequence per
// function in object order, the thunk's last.
func TestNativeTailSpawnLinesELF(t *testing.T) {
	t.Parallel()
	for _, lay := range tsLayouts {
		t.Run(lay.name, func(t *testing.T) {
			t.Parallel()
			ts := buildTailSpawnUnit(lay.two)
			for p := range ts.u.Packs {
				seqs, _, _ := dwarfLines(t, emitLinePack(t, ts.e, ts.e, ts.u, p, types.X86_64Linux))
				if len(seqs) != len(ts.want[p]) {
					t.Fatalf("pack %d: %d line sequences, want %d: %v", p, len(seqs), len(ts.want[p]), seqs)
				}
				for i, w := range ts.want[p] {
					if seqs[i].file != w.file || !slices.Equal(seqs[i].rows, w.rows) {
						t.Errorf("pack %d: %s: %s %v, want %s %v", p, w.sym, seqs[i].file, seqs[i].rows, w.file, w.rows)
					}
				}
			}
		})
	}
}

// tsHarnessWin is the Windows harness: nativeHarnessLL up to its PanicAt;
// ts_trace, which prints "T" and the RVAs of RtlCaptureStackBackTrace's
// frames; h_trace; a PanicAt that prints "P <line> <col> <file>" and a
// trace, then exits 101; std.task's SpawnAlloc and a Spawn that runs the
// thunk at once and keeps its address in @ts_thunk; and mk_start with body.
func tsHarnessWin(body string) string {
	pre := nativeHarnessLL[:strings.Index(nativeHarnessLL, "define void @\"mk.std.rt.PanicAt\"")]
	return pre + `
declare i16 @RtlCaptureStackBackTrace(i32, i32, ptr, ptr) nounwind
@__ImageBase = external dso_local global i8
@s.t = private constant [1 x i8] c"T"
@s.p = private constant [1 x i8] c"P"
@s.r = private constant [1 x i8] c"R"
@s.sp1 = private constant [1 x i8] c" "
@ts_scope = internal global [128 x i8] zeroinitializer, align 16
@ts_blk = internal global [256 x i8] zeroinitializer, align 16
@ts_err = internal global [64 x i8] zeroinitializer, align 16
@ts_io = internal global [16 x i8] zeroinitializer, align 8
@ts_thunk = internal global ptr null, align 8

define internal void @ts_word(i64 %v) nounwind {
  call void @h_write(ptr @s.sp1, i64 1)
  call void @h_num(i64 %v)
  ret void
}

define internal void @ts_trace() noinline nounwind uwtable {
entry:
  %buf = alloca [32 x i64], align 8
  %n16 = call i16 @RtlCaptureStackBackTrace(i32 0, i32 32, ptr %buf, ptr null)
  %n = zext i16 %n16 to i64
  %base = ptrtoint ptr @__ImageBase to i64
  call void @h_write(ptr @s.t, i64 1)
  br label %check
check:
  %i = phi i64 [0, %entry], [%i1, %body]
  %more = icmp ult i64 %i, %n
  br i1 %more, label %body, label %done
body:
  %p = getelementptr inbounds i64, ptr %buf, i64 %i
  %a = load i64, ptr %p, align 8
  %rva = sub i64 %a, %base
  call void @ts_word(i64 %rva)
  %i1 = add i64 %i, 1
  br label %check
done:
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}

define void @h_trace() noinline nounwind uwtable {
  call void @ts_trace()
  ret void
}

define void @"mk.std.rt.PanicAt"(i32 %code, ptr %site) noreturn nounwind uwtable {
  call void @h_write(ptr @s.p, i64 1)
  %lp = getelementptr inbounds i8, ptr %site, i64 16
  %l32 = load i32, ptr %lp, align 4
  %l = zext i32 %l32 to i64
  call void @ts_word(i64 %l)
  %cp = getelementptr inbounds i8, ptr %site, i64 20
  %c32 = load i32, ptr %cp, align 4
  %c = zext i32 %c32 to i64
  call void @ts_word(i64 %c)
  call void @h_write(ptr @s.sp1, i64 1)
  %f = load ptr, ptr %site, align 8
  %flp = getelementptr inbounds i8, ptr %site, i64 8
  %fl = load i64, ptr %flp, align 8
  call void @h_write(ptr %f, i64 %fl)
  call void @h_write(ptr @s.nl, i64 1)
  call void @ts_trace()
  call void @ExitProcess(i32 101)
  unreachable
}

define ptr @"mk.std.task.SpawnAlloc"(ptr %s, i64 %size, i64 %align, ptr %site) nounwind uwtable {
  ret ptr @ts_blk
}

define void @"mk.std.task.Spawn"(ptr %s, ptr %th, ptr %blk) nounwind uwtable {
  store ptr %th, ptr @ts_thunk, align 8
  %r = call i8 %th(ptr @ts_io, ptr %blk, ptr @ts_err)
  ret void
}

declare i64 @"mk.main.Main"(ptr, i64)

define void @mk_start() noreturn nounwind uwtable {
` + body + `
  call void @ExitProcess(i32 0)
  unreachable
}
`
}

// tsKernel32 writes kernel32.lib with the entries the harnesses call.
func tsKernel32(t *testing.T, lib, dir string) string {
	t.Helper()
	def := filepath.Join(dir, "kernel32.def")
	if err := os.WriteFile(def, []byte("LIBRARY KERNEL32.dll\nEXPORTS\n  ExitProcess\n  GetStdHandle\n  WriteFile\n  RtlCaptureStackBackTrace\n  RtlLookupFunctionEntry\n  RtlVirtualUnwind\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	klib := filepath.Join(dir, "kernel32.lib")
	runTool(t, lib, "/def:"+def, "/machine:x64", "/out:"+klib)
	return klib
}

// tsWritePacks writes the unit's objects for target into dir.
func tsWritePacks(t *testing.T, ts tsUnit, target types.Target, dir string) []string {
	t.Helper()
	var paths []string
	for p := range ts.u.Packs {
		path := filepath.Join(dir, "pack"+strconv.Itoa(p)+".o")
		if err := os.WriteFile(path, emitLinePack(t, ts.e, ts.e, ts.u, p, target), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

// TestNativeTailSpawnBacktraceWindows runs Main twice: once to trace from
// Leaf (reached by become from Walk and from WalkV) and from W (run through
// each pack's thunk), once with Leaf's multiply trapping. The trap reports
// its site's line and column, and every trace symbolizes through the PDB to
// the calls' lines, with no frame of the functions that tail-called.
func TestNativeTailSpawnBacktraceWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("runs a Windows executable")
	}
	tl := needLLVM(t)
	symTool := llvmTool(t, tl, "llvm-symbolizer")
	for _, lay := range tsLayouts {
		t.Run(lay.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			ts := buildTailSpawnUnit(lay.two)
			objs := tsWritePacks(t, ts, types.X86_64Windows, dir)
			klib := tsKernel32(t, tl.LLVMLib, dir)
			hobj := compileClang(t, tl, types.X86_64Windows, dir, "h", ".ll", tsHarnessWin(`
  %r = call i64 @"mk.main.Main"(ptr @ts_scope, i64 0)
  call void @h_write(ptr @s.r, i64 1)
  call void @ts_word(i64 %r)
  call void @h_write(ptr @s.nl, i64 1)
  %r2 = call i64 @"mk.main.Main"(ptr @ts_scope, i64 `+strconv.FormatInt(tsBig, 10)+`)
  call void @ExitProcess(i32 3)
`), "-O0")
			exe := filepath.Join(dir, "t.exe")
			link := []string{tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro",
				"/debug:full", "/opt:ref", "/out:" + exe}
			runTool(t, append(append(link, objs...), hobj, klib)...)
			out, code := runExeExit(t, exe)
			if code != 101 {
				t.Fatalf("exit %d, want 101 (the trap in Leaf):\n%s", code, out)
			}
			base, size := peImage(t, exe)
			var traces [][]string
			var panics, results []string
			for _, ln := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
				fs := strings.Fields(ln)
				if len(fs) == 0 {
					continue
				}
				switch fs[0] {
				case "T":
					var addrs []uint64
					for _, s := range fs[1:] {
						rva, err := strconv.ParseInt(s, 10, 64)
						if err != nil {
							t.Fatalf("trace %q: %v", ln, err)
						}
						if rva > 0 && uint64(rva) < size {
							addrs = append(addrs, base+uint64(rva)-1)
						}
					}
					traces = append(traces, nativeFrames(symbolize(t, symTool, exe, addrs)))
				case "P":
					panics = append(panics, strings.Join(fs[1:], " "))
				case "R":
					results = append(results, strings.Join(fs[1:], " "))
				default:
					t.Fatalf("unexpected output line %q:\n%s", ln, out)
				}
			}
			second := "152"
			if lay.two {
				second = "162"
			}
			want := [][]string{
				{"Leaf t.mk:112", "Main t.mk:141"},
				{"Leaf t.mk:112", "Main t.mk:142"},
				{"W t.mk:131", "go t.mk:152", "Spawner t.mk:152", "Main t.mk:143"},
				{"W t.mk:131", "go t.mk:" + second, "Spawner2 t.mk:162", "Main t.mk:144"},
				{"Leaf t.mk:111", "Main t.mk:141"},
			}
			if len(traces) != len(want) {
				t.Fatalf("%d traces %v, want %d:\n%s", len(traces), traces, len(want), out)
			}
			for i, w := range want {
				if !slices.Equal(traces[i], w) {
					t.Errorf("trace %d: %v, want %v", i, traces[i], w)
				}
			}
			if !slices.Equal(results, []string{"27"}) {
				t.Errorf("Main(0) printed %v, want [27]", results)
			}
			if !slices.Equal(panics, []string{"111 5 main/t.mk"}) {
				t.Errorf("trap sites %v, want [111 5 main/t.mk] (Leaf's multiply)", panics)
			}
		})
	}
}

// peImage is the preferred image base and the image size of a PE file.
func peImage(t *testing.T, exe string) (uint64, uint64) {
	t.Helper()
	f, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	oh := f.OptionalHeader.(*pe.OptionalHeader64)
	return oh.ImageBase, uint64(oh.SizeOfImage)
}

// tsHarnessELF is the static x86_64-linux harness: homeLinuxHarnessIR, an
// h_trace that returns, std.task's SpawnAlloc and Spawn, and h_main.
func tsHarnessELF(t *testing.T) string {
	return homeLinuxHarnessIR(t) + `
@ts_scope = internal global [128 x i8] zeroinitializer, align 16
@ts_blk = internal global [256 x i8] zeroinitializer, align 16
@ts_err = internal global [64 x i8] zeroinitializer, align 16
@ts_io = internal global [16 x i8] zeroinitializer, align 8

define void @h_trace() noinline nounwind "frame-pointer"="all" {
  ret void
}

define ptr @"mk.std.task.SpawnAlloc"(ptr %s, i64 %size, i64 %align, ptr %site) nounwind "frame-pointer"="all" {
  ret ptr @ts_blk
}

define void @"mk.std.task.Spawn"(ptr %s, ptr %th, ptr %blk) nounwind "frame-pointer"="all" {
  %r = call i8 %th(ptr @ts_io, ptr %blk, ptr @ts_err)
  ret void
}

declare i64 @"mk.main.Main"(ptr, i64)

define internal void @h_main() noinline nounwind "frame-pointer"="all" {
  %r = call i64 @"mk.main.Main"(ptr @ts_scope, i64 0)
  ret void
}
`
}

// tsLinkELF links the unit's x86_64-linux objects into a static executable
// with --gc-sections.
func tsLinkELF(t *testing.T, ts tsUnit) string {
	t.Helper()
	tl := needLLVM(t)
	if tl.LDLLD == "" && tl.LLD == "" {
		t.Skip("ld.lld not found")
	}
	dir := t.TempDir()
	objs := tsWritePacks(t, ts, types.X86_64Linux, dir)
	hobj := compileClang(t, tl, types.X86_64Linux, dir, "h", ".ll", tsHarnessELF(t), "-O0")
	exe := filepath.Join(dir, "t.elf")
	args := append(append([]string{"-static", "-e", "_start", "--gc-sections", "-o", exe}, objs...), hobj)
	if tl.LDLLD != "" {
		runTool(t, append([]string{tl.LDLLD}, args...)...)
	} else {
		runTool(t, append([]string{tl.LLD, "-flavor", "gnu"}, args...)...)
	}
	return exe
}

// TestNativeTailSpawnLinesELFLink: in the static executable each native
// call and tail jump symbolizes to its statement's line (a trap's PanicAt
// call too, a thunk's call of W to its spawn), each function's first byte to
// its declaration line (a thunk's to its spawn), and the DWARF verifies.
func TestNativeTailSpawnLinesELFLink(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	for _, lay := range tsLayouts {
		t.Run(lay.name, func(t *testing.T) {
			t.Parallel()
			exe := tsLinkELF(t, buildTailSpawnUnit(lay.two))
			if out := runTool(t, llvmTool(t, tl, "llvm-dwarfdump"), "--verify", exe); !strings.Contains(out, "No errors.") {
				t.Errorf("llvm-dwarfdump --verify:\n%s", out)
			}
			dis := runTool(t, llvmTool(t, tl, "llvm-objdump"), "-d", "--no-show-raw-insn", exe)
			fnRe := regexp.MustCompile(`^([0-9a-f]+) <([^>]+)>:`)
			siteRe := regexp.MustCompile(`^\s*([0-9a-f]+):\s+(call|jmp)\w*\s+(?:0x[0-9a-f]+ <([^>+]+)>|\*%r11)\s*$`)
			cur := ""
			var addrs []uint64
			var sites []string
			var starts []uint64
			var names []string
			for _, ln := range strings.Split(strings.ReplaceAll(dis, "\r", ""), "\n") {
				if m := fnRe.FindStringSubmatch(ln); m != nil {
					cur = m[2]
					if strings.HasPrefix(cur, "mk.main.") {
						a, _ := strconv.ParseUint(m[1], 16, 64)
						starts, names = append(starts, a), append(names, cur)
					}
					continue
				}
				m := siteRe.FindStringSubmatch(ln)
				if m == nil || !strings.HasPrefix(cur, "mk.main.") {
					continue
				}
				callee := m[3]
				if callee == "" {
					callee = "*%r11"
				}
				a, _ := strconv.ParseUint(m[1], 16, 64)
				addrs = append(addrs, a)
				sites = append(sites, strings.TrimPrefix(cur, "mk.main.")+" "+m[2]+" "+strings.TrimPrefix(callee, "mk."))
			}
			second := "go t.mk:152"
			if lay.two {
				second = "go t.mk:162"
			}
			want := map[string][]string{
				"Walk jmp main.Leaf":                {"Walk t.mk:102"},
				"Walk jmp main.Walk":                {"Walk t.mk:105"},
				"Walk call std.rt.PanicAt":          {"Walk t.mk:103", "Walk t.mk:104"},
				"WalkV jmp *%r11":                   {"WalkV t.mk:122"},
				"Leaf call std.rt.PanicAt":          {"Leaf t.mk:111", "Leaf t.mk:113"},
				"Leaf call h_trace":                 {"Leaf t.mk:112"},
				"W call h_trace":                    {"W t.mk:131"},
				"W.go call main.W":                  {"go t.mk:152", second},
				"Main call main.Walk":               {"Main t.mk:141"},
				"Main call main.WalkV":              {"Main t.mk:142"},
				"Main call main.Spawner":            {"Main t.mk:143"},
				"Main call main.Spawner2":           {"Main t.mk:144"},
				"Spawner call std.rt.PanicAt":       {"Spawner t.mk:151"},
				"Spawner call std.task.SpawnAlloc":  {"Spawner t.mk:152"},
				"Spawner call std.task.Spawn":       {"Spawner t.mk:152"},
				"Spawner2 call std.rt.PanicAt":      {"Spawner2 t.mk:161"},
				"Spawner2 call std.task.SpawnAlloc": {"Spawner2 t.mk:162"},
				"Spawner2 call std.task.Spawn":      {"Spawner2 t.mk:162"},
			}
			if !lay.two {
				want["W.go call main.W"] = []string{"go t.mk:152"}
			}
			got := map[string][]string{}
			for i, s := range symbolize(t, llvmTool(t, tl, "llvm-symbolizer"), exe, addrs) {
				got[sites[i]] = append(got[sites[i]], s)
			}
			for site, w := range want {
				if !slices.Equal(got[site], w) {
					t.Errorf("%s symbolizes to %v, want %v", site, got[site], w)
				}
			}
			for site, g := range got {
				if _, ok := want[site]; !ok {
					t.Errorf("unexpected site %s at %v", site, g)
				}
			}
			decls := map[string]string{"mk.main.Leaf": "Leaf t.mk:110", "mk.main.Walk": "Walk t.mk:100",
				"mk.main.WalkV": "WalkV t.mk:120", "mk.main.W": "W t.mk:130", "mk.main.Main": "Main t.mk:140",
				"mk.main.Spawner": "Spawner t.mk:150", "mk.main.Spawner2": "Spawner2 t.mk:160"}
			thunks := []string{"go t.mk:152", second}
			if !lay.two {
				thunks = thunks[:1]
			}
			var gotThunks []string
			for i, s := range symbolize(t, llvmTool(t, tl, "llvm-symbolizer"), exe, starts) {
				if names[i] == "mk.main.W.go" {
					gotThunks = append(gotThunks, s)
					continue
				}
				if s != decls[names[i]] {
					t.Errorf("%s's first byte symbolizes to %q, want %q", names[i], s, decls[names[i]])
				}
			}
			if !slices.Equal(gotThunks, thunks) {
				t.Errorf("the thunks' first bytes symbolize to %v, want %v", gotThunks, thunks)
			}
		})
	}
}
