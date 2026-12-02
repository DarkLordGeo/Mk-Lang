// Why: an atomic read-modify-write on a 16-bit word must touch exactly those
// two bytes. Without the operand-size prefix the CPU runs the 32-bit form,
// which carries into, compares against or overwrites the next two bytes.
//
// What: TestNativeAtomicEncodings pins the bytes of xchgMem, lockXaddMem,
// lockAndMem and lockCmpxchgMem at every operand size;
// TestNativeAtomic16ExecutionWindows runs Atomic Swap, Add, SubOrd, AndOrd,
// Cas, CasOrd, Store and Load on a u16 and an i16 cell that sits between
// canary words, and checks each result, the cell and the canaries.
//
// How: the encodings are the ones llvm-mc gives for the same instructions
// (legacy prefixes may come in any order, the encoder puts lock first). The
// execution test builds one MIR Suite per element type, emits it with
// EmitPack, links it with lld-link against the CRT-free harness of
// native_exec_test.go and reads back a bitmask naming every failed check.

package native

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestNativeAtomicEncodings(t *testing.T) {
	t.Parallel()
	type enc func(a *x64Asm)
	cases := []struct {
		name string
		emit enc
		want []byte
	}{
		{"xchg8", func(a *x64Asm) { a.xchgMem(1, RDI, 0, RAX) }, []byte{0x86, 0x07}},
		{"xchg8 sil", func(a *x64Asm) { a.xchgMem(1, RDI, 0, RSI) }, []byte{0x40, 0x86, 0x37}},
		{"xchg16", func(a *x64Asm) { a.xchgMem(2, RDI, 0, RAX) }, []byte{0x66, 0x87, 0x07}},
		{"xchg16 r9w,(r8)", func(a *x64Asm) { a.xchgMem(2, R8, 0, R9) }, []byte{0x66, 0x45, 0x87, 0x08}},
		{"xchg32", func(a *x64Asm) { a.xchgMem(4, RDI, 0, RAX) }, []byte{0x87, 0x07}},
		{"xchg64", func(a *x64Asm) { a.xchgMem(8, RDI, 0, RAX) }, []byte{0x48, 0x87, 0x07}},

		{"lock xadd8", func(a *x64Asm) { a.lockXaddMem(1, RDI, 0, RAX) }, []byte{0xF0, 0x0F, 0xC0, 0x07}},
		{"lock xadd16", func(a *x64Asm) { a.lockXaddMem(2, RDI, 0, RAX) }, []byte{0xF0, 0x66, 0x0F, 0xC1, 0x07}},
		{"lock xadd32", func(a *x64Asm) { a.lockXaddMem(4, RDI, 0, RAX) }, []byte{0xF0, 0x0F, 0xC1, 0x07}},
		{"lock xadd64", func(a *x64Asm) { a.lockXaddMem(8, RDI, 0, RAX) }, []byte{0xF0, 0x48, 0x0F, 0xC1, 0x07}},

		{"lock and8", func(a *x64Asm) { a.lockAndMem(1, RDI, 0, RAX) }, []byte{0xF0, 0x20, 0x07}},
		{"lock and16", func(a *x64Asm) { a.lockAndMem(2, RDI, 0, RAX) }, []byte{0xF0, 0x66, 0x21, 0x07}},
		{"lock and32", func(a *x64Asm) { a.lockAndMem(4, RDI, 0, RAX) }, []byte{0xF0, 0x21, 0x07}},
		{"lock and64", func(a *x64Asm) { a.lockAndMem(8, RDI, 0, RAX) }, []byte{0xF0, 0x48, 0x21, 0x07}},

		{"lock cmpxchg8", func(a *x64Asm) { a.lockCmpxchgMem(1, RDI, 0, RCX) }, []byte{0xF0, 0x0F, 0xB0, 0x0F}},
		{"lock cmpxchg16", func(a *x64Asm) { a.lockCmpxchgMem(2, RDI, 0, RCX) }, []byte{0xF0, 0x66, 0x0F, 0xB1, 0x0F}},
		{"lock cmpxchg16 dx,-8(rbp)", func(a *x64Asm) { a.lockCmpxchgMem(2, RBP, -8, RDX) }, []byte{0xF0, 0x66, 0x0F, 0xB1, 0x55, 0xF8}},
		{"lock cmpxchg32", func(a *x64Asm) { a.lockCmpxchgMem(4, RDI, 0, RCX) }, []byte{0xF0, 0x0F, 0xB1, 0x0F}},
		{"lock cmpxchg64", func(a *x64Asm) { a.lockCmpxchgMem(8, RDI, 0, RCX) }, []byte{0xF0, 0x48, 0x0F, 0xB1, 0x0F}},
	}
	for _, c := range cases {
		a := newX64Asm()
		c.emit(a)
		if !bytes.Equal(a.buf, c.want) {
			t.Errorf("%s: % X, want % X", c.name, a.buf, c.want)
		}
	}
}

// atomicCase is one atomic operation on the cell: the cell starts at init,
// the call takes x (Swap, Add, SubOrd, AndOrd, Store) or old and x (Cas,
// CasOrd), and afterwards the call's result is res (ok for Cas and CasOrd)
// and the cell holds cell.
type atomicCase struct {
	op    string
	init  int64
	old   int64
	x     int64
	res   int64
	ok    bool
	cell  int64
	label string
}

// atomicChecks names the three checks of a case; bit 16+3*i+k of the Suite's
// result is check k of case i.
var atomicChecks = [3]string{"result", "cell", "canary"}

// buildAtomicCellUnit builds Suite(mode: i64): i64 for element type elem. It
// holds a [4]elem whose elements 0, 2 and 3 are the canaries and element 1 is
// the cell; every case resets all four, runs its operation on &cell and
// checks the result, the cell and the canaries. Suite returns 12345 when
// every check holds and the bitmask of failed checks otherwise.
func buildAtomicCellUnit(elem types.TypeID, canary [3]int64, cases []atomicCase) (*testEnv, *Unit) {
	e := newTestEnv()
	bits := func(v int64) uint64 { return uint64(uint16(v)) }
	ref := e.tt.Ref(elem)
	casRec := e.tt.Record([]types.RecordField{{Name: e.in.Intern("ok"), Type: types.Bool}, {Name: e.in.Intern("value"), Type: elem}})
	okIdx, valIdx := uint32(0), uint32(1)
	if e.in.Str(e.tt.Get(casRec).Fields[0].Name) != "ok" {
		okIdx, valIdx = 1, 0
	}
	intrinsics := map[string]types.ItemID{}
	intrinsic := func(op string) types.ItemID {
		if id, ok := intrinsics[op]; ok {
			return id
		}
		var id types.ItemID
		switch op {
		case "Swap", "Add":
			id = e.fnIn("std.raw", "Atomic", op, []types.TypeID{ref, elem}, elem, true)
		case "SubOrd", "AndOrd":
			id = e.fnIn("std.raw", "Atomic", op, []types.TypeID{ref, elem, types.U8}, elem, true)
		case "Cas":
			id = e.fnIn("std.raw", "Atomic", op, []types.TypeID{ref, elem, elem}, types.Bool, true)
		case "CasOrd":
			id = e.fnIn("std.raw", "Atomic", op, []types.TypeID{ref, elem, elem, types.U8, types.U8, types.Bool}, casRec, true)
		case "Store":
			id = e.fnIn("std.raw", "Atomic", op, []types.TypeID{ref, elem}, types.Void, true)
		case "Load":
			id = e.fnIn("std.raw", "Atomic", op, []types.TypeID{ref}, elem, true)
		default:
			panic("atomic16 test: unknown op " + op)
		}
		intrinsics[op] = id
		return id
	}

	suiteID := e.fn("Suite", []types.TypeID{types.I64}, types.I64, 0)
	s := e.body(suiteID)
	sp := s.at(1, 1)
	arrT := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 4)}, elem)
	arr := s.local(arrT)
	s.assign(place(arr), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(elem, 0),
		Len: types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 4)}}, sp)
	var idx [4]mir.LocalID
	for i := range idx {
		idx[i] = s.local(types.Int)
		s.assign(place(idx[i]), use(mir.Imm(types.Int, uint64(i))), sp)
	}
	elemAt := func(i int) mir.Place {
		return s.b.Place(arr, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx[i]), Type: elem})
	}
	mask := s.local(types.I64)
	s.assign(place(mask), use(mir.Imm(types.I64, 0)), sp)
	check := func(cond mir.LocalID, bit uint64) {
		ok, bad := s.newBlock(), s.newBlock()
		s.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
			Cases:   s.b.AddCases(mir.SwitchCase{Value: 1, Target: ok}, mir.SwitchCase{Value: 0, Target: bad}),
			Default: mir.NoBlock, Span: sp})
		s.cur = bad
		s.assign(place(mask), bin(mir.BitOr, mir.Copy(place(mask)), mir.Imm(types.I64, bit)), sp)
		s.term(mir.Terminator{Kind: mir.TermGoto, Target: ok, Span: sp})
		s.cur = ok
	}
	eq := func(a mir.Operand, b mir.Operand) mir.LocalID {
		c := s.local(types.Bool)
		s.assign(place(c), bin(mir.Eq, a, b), sp)
		return c
	}
	boolBits := func(b bool) uint64 {
		if b {
			return 1
		}
		return 0
	}

	for ci, c := range cases {
		resBit, cellBit, canaryBit := uint64(1)<<(16+3*ci), uint64(1)<<(17+3*ci), uint64(1)<<(18+3*ci)
		s.assign(elemAt(0), use(mir.Imm(elem, bits(canary[0]))), sp)
		s.assign(elemAt(1), use(mir.Imm(elem, bits(c.init))), sp)
		s.assign(elemAt(2), use(mir.Imm(elem, bits(canary[1]))), sp)
		s.assign(elemAt(3), use(mir.Imm(elem, bits(canary[2]))), sp)
		cellRef := s.local(ref)
		s.assign(place(cellRef), mir.Rvalue{Kind: mir.RvRef, Place: elemAt(1)}, sp)

		args := []mir.Arg{{Mode: mir.ArgMove, Operand: mir.Copy(place(cellRef))}}
		var dest mir.LocalID
		switch c.op {
		case "Swap", "Add", "Store":
			args = append(args, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(elem, bits(c.x))})
		case "SubOrd", "AndOrd":
			args = append(args, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(elem, bits(c.x))},
				mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U8, 4)})
		case "Cas":
			args = append(args, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(elem, bits(c.old))},
				mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(elem, bits(c.x))})
		case "CasOrd":
			args = append(args, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(elem, bits(c.old))},
				mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(elem, bits(c.x))},
				mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U8, 4)},
				mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U8, 4)},
				mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.Bool, 0)})
		}
		switch c.op {
		case "Cas":
			dest = s.local(types.Bool)
		case "CasOrd":
			dest = s.local(casRec)
		case "Store":
			dest = s.local(types.Void)
		default:
			dest = s.local(elem)
		}
		after := s.newBlock()
		s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: intrinsic(c.op)}},
			Args:   s.b.AddArgs(args...), Dest: place(dest), Target: after, Span: sp})
		s.cur = after

		switch c.op {
		case "Store":
		case "Cas":
			check(eq(mir.Copy(place(dest)), mir.Imm(types.Bool, boolBits(c.ok))), resBit)
		case "CasOrd":
			okPl := s.b.Place(dest, mir.Projection{Kind: mir.ProjField, A: okIdx, Type: types.Bool})
			valPl := s.b.Place(dest, mir.Projection{Kind: mir.ProjField, A: valIdx, Type: elem})
			check(eq(mir.Copy(okPl), mir.Imm(types.Bool, boolBits(c.ok))), resBit)
			check(eq(mir.Copy(valPl), mir.Imm(elem, bits(c.res))), resBit)
		default:
			check(eq(mir.Copy(place(dest)), mir.Imm(elem, bits(c.res))), resBit)
		}
		check(eq(mir.Copy(elemAt(1)), mir.Imm(elem, bits(c.cell))), cellBit)
		check(eq(mir.Copy(elemAt(0)), mir.Imm(elem, bits(canary[0]))), canaryBit)
		check(eq(mir.Copy(elemAt(2)), mir.Imm(elem, bits(canary[1]))), canaryBit)
		check(eq(mir.Copy(elemAt(3)), mir.Imm(elem, bits(canary[2]))), canaryBit)
	}

	allOk := s.local(types.Bool)
	s.assign(place(allOk), bin(mir.Eq, mir.Copy(place(mask)), mir.Imm(types.I64, 0)), sp)
	good, bad := s.newBlock(), s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(allOk)),
		Cases:   s.b.AddCases(mir.SwitchCase{Value: 1, Target: good}, mir.SwitchCase{Value: 0, Target: bad}),
		Default: mir.NoBlock, Span: sp})
	s.cur = good
	s.assign(place(0), use(mir.Imm(types.I64, 12345)), sp)
	s.ret(sp)
	s.cur = bad
	s.assign(place(0), use(mir.Copy(place(mask))), sp)
	s.ret(sp)

	var bodiless []types.ItemID
	for _, op := range []string{"Swap", "Add", "SubOrd", "AndOrd", "Cas", "CasOrd", "Store", "Load"} {
		if id, ok := intrinsics[op]; ok {
			bodiless = append(bodiless, id)
		}
	}
	return e, unitOf(e, []*mir.Body{s.b}, bodiless...)
}

// atomicCellCases are the cases for one element type: the u16 values carry
// out of bit 15 on Add and SubOrd, so a 32-bit form shows on the canary.
func atomicCellCases(signed bool) []atomicCase {
	if !signed {
		return []atomicCase{
			{op: "Swap", init: 0x1234, x: 0x8001, res: 0x1234, cell: 0x8001},
			{op: "Add", init: 0x8001, x: 0x7FFF, res: 0x8001, cell: 0x0000, label: "wraps"},
			{op: "SubOrd", init: 0x0005, x: 0x0001, res: 0x0005, cell: 0x0004},
			{op: "AndOrd", init: 0xF0F0, x: 0x0F3C, res: 0xF0F0, cell: 0x0030},
			{op: "Cas", init: 0x00F0, old: 0x00F0, x: 0x5A5A, ok: true, cell: 0x5A5A},
			{op: "CasOrd", init: 0x1111, old: 0x2222, x: 0x3333, ok: false, res: 0x1111, cell: 0x1111, label: "fails"},
			{op: "CasOrd", init: 0x7777, old: 0x7777, x: 0x0102, ok: true, res: 0x7777, cell: 0x0102},
			{op: "Store", init: 0x1234, x: 0x8001, cell: 0x8001},
			{op: "Load", init: 0xBEEF, res: 0xBEEF, cell: 0xBEEF},
		}
	}
	return []atomicCase{
		{op: "Swap", init: -2, x: -32768, res: -2, cell: -32768},
		{op: "Add", init: -1, x: 1, res: -1, cell: 0, label: "wraps"},
		{op: "SubOrd", init: 5, x: 1, res: 5, cell: 4},
		{op: "AndOrd", init: -16, x: 0x7F0F, res: -16, cell: 0x7F00},
		{op: "Cas", init: -2, old: -2, x: 300, ok: true, cell: 300},
		{op: "CasOrd", init: -5, old: 7, x: 9, ok: false, res: -5, cell: -5, label: "fails"},
		{op: "CasOrd", init: -300, old: -300, x: -1, ok: true, res: -300, cell: -1},
		{op: "Store", init: 7, x: -3, cell: -3},
		{op: "Load", init: -12345, res: -12345, cell: -12345},
	}
}

func TestNativeAtomic16ExecutionWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	tl := needLLVM(t)
	dir := t.TempDir()
	def := filepath.Join(dir, "kernel32.def")
	if err := os.WriteFile(def, []byte("LIBRARY kernel32.dll\nEXPORTS\nExitProcess\nGetStdHandle\nWriteFile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	klib := filepath.Join(dir, "kernel32.lib")
	runTool(t, tl.LLVMLib, "/def:"+def, "/machine:x64", "/out:"+klib)
	hll := filepath.Join(dir, "h.ll")
	hobj := filepath.Join(dir, "h.o")
	ll := nativeHarnessLL + `
define void @mk_start() noreturn nounwind {
  %r = call i64 @mk.main.Suite(i64 0)
  %ok = icmp eq i64 %r, 12345
  br i1 %ok, label %good, label %bad
good:
  call void @h_write(ptr @s.ok, i64 3)
  call void @ExitProcess(i32 0)
  unreachable
bad:
  call void @h_num(i64 %r)
  call void @h_write(ptr @s.nl, i64 1)
  call void @ExitProcess(i32 2)
  unreachable
}
`
	if err := os.WriteFile(hll, []byte(ll), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, tl.Clang, "--target="+types.X86_64Windows.LLVMTriple, "-c", "-O0", "-Wno-override-module", "-fverify-intermediate-code", "-o", hobj, hll)

	for _, tc := range []struct {
		name   string
		elem   types.TypeID
		canary [3]int64
	}{
		{"u16", types.U16, [3]int64{0xA1A1, 0xB2B2, 0xC3C3}},
		{"i16", types.I16, [3]int64{0x2121, 0x3232, 0x4343}},
	} {
		cases := atomicCellCases(tc.elem == types.I16)
		e, u := buildAtomicCellUnit(tc.elem, tc.canary, cases)
		packObj := filepath.Join(dir, tc.name+".o")
		if err := os.WriteFile(packObj, emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev}), 0o644); err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(dir, tc.name+".exe")
		runTool(t, tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:"+exe, packObj, hobj, klib)
		out, code := runExeExit(t, exe)
		if code == 0 && out == "OK\n" {
			continue
		}
		mask, err := strconv.ParseUint(strings.TrimSpace(out), 10, 64)
		if code != 2 || err != nil {
			t.Errorf("%s: exit %d, output %q; want exit 0 and OK", tc.name, code, out)
			continue
		}
		var failed []string
		for ci, c := range cases {
			for k, what := range atomicChecks {
				if mask&(1<<(16+3*ci+k)) != 0 {
					name := c.op
					if c.label != "" {
						name += " (" + c.label + ")"
					}
					failed = append(failed, fmt.Sprintf("%s %s: %s", tc.name, name, what))
				}
			}
		}
		t.Errorf("%s: failed checks:\n  %s", tc.name, strings.Join(failed, "\n  "))
	}
}
