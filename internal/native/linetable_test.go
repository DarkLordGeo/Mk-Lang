// Why: the direct backend's objects must carry line tables as LLVM's dev
// objects do (CodeView on COFF, DWARF on ELF), so a debugger, a profiler or a
// symbolized backtrace maps native code to source lines.
//
// What: buildLineUnit (calls across two files, a frame over a page, a line
// step backwards, line numbers past 65,535 and a function nothing calls),
// lineEnv, and the object tests TestNativeLineTablesCOFF,
// TestNativeLineTablesELF, TestNativeLineTablesDeterministic and
// TestNativeLineTablesDeadStub.
//
// How: emits the pack and reads its line rows back with readers that share
// no code with the writers: llvm-readobj --codeview on COFF, Go's
// debug/dwarf and llvm-dwarfdump --verify on ELF. Every function's rows are
// its declaration line at offset 0, then the line and column of each
// statement and terminator that emits code, in code order.

package native

import (
	"bufio"
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

// lineEnv is testEnv with one path per file.
type lineEnv struct {
	*testEnv
	paths map[source.FileID]string
}

func (e lineEnv) Path(f source.FileID) string { return e.paths[f] }

const (
	lineFileT = source.FileID(1)
	lineFileU = source.FileID(2)
)

// lineRow is one line table row: a line and a column.
type lineRow struct{ line, col uint32 }

// lineFn is a function's expected or decoded line table.
type lineFn struct {
	sym  string
	file string // package-relative, "/" separators
	rows []lineRow
}

// lineSpan is line ln, column col of file f under testEnv.LineCol.
func lineSpan(f source.FileID, ln, col uint32) source.Span {
	off := (ln-1)*100 + col - 1
	return source.Span{File: f, Start: off, End: off + 1}
}

// buildLineUnit is one pack: Suite (t.mk:30) calls Big (t.mk:40, a frame
// over a page) at line 31, Big calls Mid (u.mk:20) at line 42, Mid steps
// from line 25 back to 22 to call Leaf (t.mk:10), Leaf calls the extern
// h_trace at line 12. Unused (t.mk:5000) is called by no one and steps
// past line 65,535 and back. Leaf starts with a statement that emits no
// code, Suite with one whose span has no file. want is every body's line
// table in pack order.
func buildLineUnit() (lineEnv, *Unit, []lineFn) {
	e := newTestEnv()
	env := lineEnv{testEnv: e, paths: map[source.FileID]string{lineFileT: "main/t.mk", lineFileU: "main/u.mk"}}
	traceID := e.fn("h_trace", nil, types.Void, 0)
	td := e.items.Get(traceID).Decl.(*types.FuncDecl)
	td.Sig.Extern, td.Bodiless = true, true

	at := func(f *fnb, file source.FileID, ln, col uint32) mir.SpanID {
		return f.b.AddSpan(lineSpan(file, ln, col))
	}
	decl := func(f *fnb, file source.FileID, ln, col uint32) { f.b.Spans[0] = lineSpan(file, ln, col) }
	call := func(f *fnb, callee types.ItemID, args []mir.Arg, dest mir.Place, sp mir.SpanID) {
		next := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: callee}},
			Args:   f.b.AddArgs(args...), Dest: dest, Target: next, Span: sp})
		f.cur = next
	}
	arg := func(l mir.LocalID) []mir.Arg { return []mir.Arg{{Mode: mir.ArgMove, Operand: mir.Copy(place(l))}} }
	const T, U = lineFileT, lineFileU

	leafID := e.fn("Leaf", []types.TypeID{types.I64}, types.I64, 0)
	leaf := e.body(leafID)
	decl(leaf, T, 10, 1)
	y := leaf.local(types.I64)
	// A statement that emits no code: the next row replaces its row.
	leaf.b.Blocks[leaf.cur].Stmts = append(leaf.b.Blocks[leaf.cur].Stmts,
		mir.Statement{Kind: mir.StNop, Span: at(leaf, T, 99, 9)})
	leaf.assign(place(y), bin(mir.Mul, mir.Copy(place(1)), mir.Imm(types.I64, 3)), at(leaf, T, 11, 5))
	call(leaf, traceID, nil, place(leaf.local(types.Void)), at(leaf, T, 12, 5))
	leaf.assign(place(0), bin(mir.Add, mir.Copy(place(y)), mir.Imm(types.I64, 1)), at(leaf, T, 13, 9))
	leaf.ret(at(leaf, T, 13, 2))

	midID := e.fn("Mid", []types.TypeID{types.I64}, types.I64, 0)
	mid := e.body(midID)
	decl(mid, U, 20, 1)
	z := mid.local(types.I64)
	mid.assign(place(z), bin(mir.Add, mir.Copy(place(1)), mir.Imm(types.I64, 2)), at(mid, U, 25, 3))
	b1 := mid.newBlock()
	mid.term(mir.Terminator{Kind: mir.TermGoto, Target: b1, Span: at(mid, U, 25, 3)})
	mid.cur = b1
	r := mid.local(types.I64)
	call(mid, leafID, arg(z), place(r), at(mid, U, 22, 7))
	mid.assign(place(0), use(mir.Copy(place(r))), at(mid, U, 26, 3))
	mid.ret(at(mid, U, 26, 3))

	bigID := e.fn("Big", []types.TypeID{types.I64}, types.I64, 0)
	big := e.body(bigID)
	decl(big, T, 40, 1)
	n600 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 600)}
	arr := big.local(e.tt.Array(n600, types.I64))
	big.assign(place(arr), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Copy(place(1)), Len: n600}, at(big, T, 41, 5))
	rb := big.local(types.I64)
	call(big, midID, arg(1), place(rb), at(big, T, 42, 5))
	big.assign(place(0), use(mir.Copy(place(rb))), at(big, T, 43, 5))
	big.ret(at(big, T, 43, 5))

	suiteID := e.fn("Suite", []types.TypeID{types.I64}, types.I64, 0)
	suite := e.body(suiteID)
	decl(suite, T, 30, 1)
	rs := suite.local(types.I64)
	// A span with no file adds no row: its code stays on the line before.
	suite.assign(place(rs), use(mir.Imm(types.I64, 0)), suite.b.AddSpan(source.Span{}))
	call(suite, bigID, arg(1), place(rs), at(suite, T, 31, 5))
	suite.assign(place(0), use(mir.Copy(place(rs))), at(suite, T, 32, 5))
	suite.ret(at(suite, T, 32, 5))

	unusedID := e.fn("Unused", nil, types.I64, 0)
	unused := e.body(unusedID)
	decl(unused, T, 5000, 3)
	unused.assign(place(0), use(mir.Imm(types.I64, 9)), at(unused, T, 70000, 9))
	unused.ret(at(unused, T, 5001, 1))

	u := unitOf(e, []*mir.Body{leaf.b, mid.b, big.b, suite.b, unused.b}, traceID)
	want := []lineFn{
		{"mk.main.Leaf", "main/t.mk", []lineRow{{10, 1}, {11, 5}, {12, 5}, {13, 9}, {13, 2}}},
		{"mk.main.Mid", "main/u.mk", []lineRow{{20, 1}, {25, 3}, {22, 7}, {26, 3}}},
		{"mk.main.Big", "main/t.mk", []lineRow{{40, 1}, {41, 5}, {42, 5}, {43, 5}}},
		{"mk.main.Suite", "main/t.mk", []lineRow{{30, 1}, {31, 5}, {32, 5}}},
		{"mk.main.Unused", "main/t.mk", []lineRow{{5000, 3}, {70000, 9}, {5001, 1}}},
	}
	return env, u, want
}

// emitLineObj emits pack 0 of u for target with env.
func emitLineObj(t *testing.T, env Env, e *testEnv, u *Unit, target types.Target) []byte {
	t.Helper()
	return emitLinePack(t, env, e, u, 0, target)
}

// emitLinePack emits pack p of u for target with env.
func emitLinePack(t *testing.T, env Env, e *testEnv, u *Unit, p int, target types.Target) []byte {
	t.Helper()
	validateUnit(t, e, u)
	res, err := EmitPack(u, p, env, Config{Target: target, Profile: types.Dev})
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

// llvmTool is the LLVM tool name beside clang, or a skip when the install
// has none.
func llvmTool(t *testing.T, tl *toolchain.Tools, name string) string {
	t.Helper()
	p := filepath.Join(filepath.Dir(tl.Clang), name)
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	if _, err := os.Stat(p); err != nil {
		t.Skipf("%s is not in the LLVM install: %v", name, err)
	}
	return p
}

// coffLinePath is the file name CodeView records for a package-relative
// path, as LLVM spells it: the directory "." joined with "\".
func coffLinePath(p string) string { return `.\` + strings.ReplaceAll(p, "/", `\`) }

// parseCodeViewLines reads llvm-readobj --codeview output: every
// FunctionLineTable's rows by linkage name, with the file of its segment.
func parseCodeViewLines(t *testing.T, out string) map[string]lineFn {
	t.Helper()
	got := map[string]lineFn{}
	var cur *lineFn
	flush := func() {
		if cur != nil {
			got[cur.sym] = *cur
			cur = nil
		}
	}
	num := func(s string) uint32 {
		v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
		if err != nil {
			t.Fatalf("readobj number %q: %v", s, err)
		}
		return uint32(v)
	}
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		switch {
		case ln == "FunctionLineTable [":
			flush()
			cur = &lineFn{}
		case cur == nil:
		case strings.HasPrefix(ln, "LinkageName: ") && cur.sym == "":
			cur.sym = strings.TrimPrefix(ln, "LinkageName: ")
		case strings.HasPrefix(ln, "Filename: "):
			name := strings.TrimPrefix(ln, "Filename: ")
			if i := strings.LastIndex(name, " (0x"); i >= 0 {
				name = name[:i]
			}
			if cur.file != "" && cur.file != name {
				t.Errorf("%s: rows in %s and %s", cur.sym, cur.file, name)
			}
			cur.file = name
		case strings.HasPrefix(ln, "+0x"):
			cur.rows = append(cur.rows, lineRow{})
		case strings.HasPrefix(ln, "LineNumberStart: ") && len(cur.rows) > 0:
			cur.rows[len(cur.rows)-1].line = num(strings.TrimPrefix(ln, "LineNumberStart: "))
		case strings.HasPrefix(ln, "ColStart: ") && len(cur.rows) > 0:
			cur.rows[len(cur.rows)-1].col = num(strings.TrimPrefix(ln, "ColStart: "))
		case strings.HasPrefix(ln, "CodeViewDebugInfo") || strings.HasPrefix(ln, "CodeViewTypes"):
			flush()
		}
	}
	flush()
	return got
}

// TestNativeLineTablesCOFF: llvm-readobj --codeview finds each function's
// line table (file, line and column per row) and the main .debug$S's
// compile records.
func TestNativeLineTablesCOFF(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	readobj := llvmTool(t, tl, "llvm-readobj")
	env, u, want := buildLineUnit()
	obj := emitLineObj(t, env, env.testEnv, u, types.X86_64Windows)
	p := filepath.Join(t.TempDir(), "pack.o")
	if err := os.WriteFile(p, obj, 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTool(t, readobj, "--codeview", p)
	if strings.Contains(strings.ToLower(out), "warning") || strings.Contains(strings.ToLower(out), "error") {
		t.Fatalf("llvm-readobj reports a problem:\n%s", out)
	}
	got := parseCodeViewLines(t, out)
	for _, w := range want {
		g, ok := got[w.sym]
		if !ok {
			t.Errorf("%s: no FunctionLineTable; tables: %v", w.sym, mapKeys(got))
			continue
		}
		if g.file != coffLinePath(w.file) {
			t.Errorf("%s: file %q, want %q", w.sym, g.file, coffLinePath(w.file))
		}
		if !slices.Equal(g.rows, w.rows) {
			t.Errorf("%s: rows %v, want %v", w.sym, g.rows, w.rows)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d line tables, want %d: %v", len(got), len(want), mapKeys(got))
	}
	for _, s := range []string{"S_COMPILE3", "Machine: X64", "VersionName: mk", "S_OBJNAME", "S_GPROC32",
		"Filename: " + coffLinePath("main/t.mk"), "Filename: " + coffLinePath("main/u.mk")} {
		if !strings.Contains(out, s) {
			t.Errorf("llvm-readobj --codeview has no %q", s)
		}
	}
	for _, w := range want {
		if !strings.Contains(out, "DisplayName: "+strings.TrimPrefix(w.sym, "mk.")) {
			t.Errorf("no procedure named %s", strings.TrimPrefix(w.sym, "mk."))
		}
	}
}

func mapKeys(m map[string]lineFn) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// dwarfLines decodes an ELF file's line program (relocations applied by
// debug/elf) into its sequences in order, and returns the first compile unit.
func dwarfLines(t *testing.T, data []byte) ([]lineFn, *dwarf.Data, *dwarf.Entry) {
	t.Helper()
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}
	d, err := f.DWARF()
	if err != nil {
		t.Fatalf("DWARF: %v", err)
	}
	cu, err := d.Reader().Next()
	if err != nil || cu == nil || cu.Tag != dwarf.TagCompileUnit {
		t.Fatalf("first DIE %v (%v), want a compile unit", cu, err)
	}
	lr, err := d.LineReader(cu)
	if err != nil || lr == nil {
		t.Fatalf("LineReader: %v (nil %v)", err, lr == nil)
	}
	var seqs []lineFn
	var cur lineFn
	for {
		var le dwarf.LineEntry
		if err := lr.Next(&le); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("line program: %v", err)
		}
		if le.EndSequence {
			seqs = append(seqs, cur)
			cur = lineFn{}
			continue
		}
		name := filepath.ToSlash(le.File.Name)
		if cur.file != "" && cur.file != name {
			t.Errorf("one sequence in %s and %s", cur.file, name)
		}
		cur.file = name
		cur.rows = append(cur.rows, lineRow{uint32(le.Line), uint32(le.Column)})
	}
	return seqs, d, cu
}

// TestNativeLineTablesELF: Go's debug/dwarf reads one line sequence per
// function in pack order with LLVM's compile unit (producer mk, C99, comp
// dir ".", the pack's name, one range per function), and llvm-dwarfdump
// --verify finds no error.
func TestNativeLineTablesELF(t *testing.T) {
	t.Parallel()
	env, u, want := buildLineUnit()
	obj := emitLineObj(t, env, env.testEnv, u, types.X86_64Linux)
	seqs, d, cu := dwarfLines(t, obj)
	if len(seqs) != len(want) {
		t.Fatalf("%d line sequences, want %d: %v", len(seqs), len(want), seqs)
	}
	for i, w := range want {
		if seqs[i].file != w.file {
			t.Errorf("%s: file %q, want %q", w.sym, seqs[i].file, w.file)
		}
		if !slices.Equal(seqs[i].rows, w.rows) {
			t.Errorf("%s: rows %v, want %v", w.sym, seqs[i].rows, w.rows)
		}
	}
	for attr, v := range map[dwarf.Attr]any{
		dwarf.AttrProducer: "mk", dwarf.AttrName: "mk.main.Leaf", dwarf.AttrCompDir: ".",
		dwarf.AttrLanguage: int64(0x0c),
	} {
		if got := cu.Val(attr); got != v {
			t.Errorf("compile unit %v = %v, want %v", attr, got, v)
		}
	}
	rs, err := d.Ranges(cu)
	if err != nil {
		t.Fatalf("compile unit ranges: %v", err)
	}
	if len(rs) != len(want) {
		t.Fatalf("compile unit has %d ranges, want %d: %v", len(rs), len(want), rs)
	}
	f, err := elf.NewFile(bytes.NewReader(obj))
	if err != nil {
		t.Fatal(err)
	}
	syms, err := f.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	size := map[string]uint64{}
	for _, s := range syms {
		size[s.Name] = s.Size
	}
	for i, w := range want {
		if rs[i][1]-rs[i][0] != size[w.sym] {
			t.Errorf("%s: range %#x..%#x, want %d bytes", w.sym, rs[i][0], rs[i][1], size[w.sym])
		}
	}
	if tl, err := toolchain.Discover(toolchain.Options{}); err == nil {
		p := filepath.Join(t.TempDir(), "pack.o")
		if err := os.WriteFile(p, obj, 0o644); err != nil {
			t.Fatal(err)
		}
		if out := runTool(t, llvmTool(t, tl, "llvm-dwarfdump"), "--verify", p); !strings.Contains(out, "No errors.") {
			t.Errorf("llvm-dwarfdump --verify:\n%s", out)
		}
	}
}

// TestNativeLineTablesDeterministic: the same pack emits the same bytes.
func TestNativeLineTablesDeterministic(t *testing.T) {
	t.Parallel()
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		env, u, _ := buildLineUnit()
		a := emitLineObj(t, env, env.testEnv, u, target)
		env2, u2, _ := buildLineUnit()
		b := emitLineObj(t, env2, env2.testEnv, u2, target)
		if !bytes.Equal(a, b) {
			t.Errorf("%s: two emits of one pack differ (%d and %d bytes)", target.Name, len(a), len(b))
		}
	}
}

// TestNativeLineTablesDeadStub: a pack whose object holds a dead IoTable
// entry's stub (a function with no source) gives the stub no line table and
// every pack function one; both readers accept the object.
func TestNativeLineTablesDeadStub(t *testing.T) {
	t.Parallel()
	e, u := buildDeadIoUnit(1, false, keyIoTableTest, nil)
	var bodies []string
	for _, fi := range u.Packs[0] {
		bodies = append(bodies, u.Funcs[fi].Symbol)
	}
	slices.Sort(bodies)
	seqs, _, _ := dwarfLines(t, emitDeadIoPack(t, e, u, 0, types.X86_64Linux))
	if len(seqs) != len(bodies) {
		t.Errorf("ELF: %d line sequences, want %d (%v)", len(seqs), len(bodies), bodies)
	}
	tl := needLLVM(t)
	p := filepath.Join(t.TempDir(), "pack.o")
	if err := os.WriteFile(p, emitDeadIoPack(t, e, u, 0, types.X86_64Windows), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTool(t, llvmTool(t, tl, "llvm-readobj"), "--codeview", p)
	if strings.Contains(strings.ToLower(out), "warning") || strings.Contains(strings.ToLower(out), "error") {
		t.Fatalf("llvm-readobj reports a problem:\n%s", out)
	}
	got := mapKeys(parseCodeViewLines(t, out))
	if !slices.Equal(got, bodies) {
		t.Errorf("COFF line tables %v, want %v (no stub)", got, bodies)
	}
}
