// Why: an enum's discriminant is its tag's bit pattern read as an unsigned
// u64, as check masks every Discr and as LLVM codegen zero-extends it, so a
// match on a negative variant of a signed-tag enum must find its arm; a
// checked cast to an enum or char must convert its source exactly once, or a
// float past 2^63 cast to a u64-tagged enum loses its top bit; and a signed
// MIN / -1 or MIN % -1 traps with the same code as LLVM codegen and the
// evaluator (divide by zero).
//
// What: TestNativeTagAndCastValuesWindows runs value checks on discriminants
// of enums with i8, i16, i32, i64 and int tags (directly, through a struct
// field and through a reference, by compare and by switch), on widening casts
// of their variants, on checked casts from integers and floats into enums and
// char, and on enums whose variants carry fields. TestNativeTrapCodesWindows
// runs each trapping division, remainder and checked cast and checks the
// printed panic code, and runs a match on a negative variant that must return.
//
// How: the cases are hand-built MIR in the shape lower emits (masked Discr
// values, AggEnum variants, RvDiscriminant then TermSwitch), emitted with
// EmitPack and linked with lld-link against the CRT-free harness of
// native_exec_test.go. Value suites return a bitmask naming each failed
// check; trap functions run one per process, picked by an "@N" argument.

package native

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// valueSuites builds functions SuiteN(): i64, each returning the bitmask of
// its failed checks; names[i][k] is check k of SuiteI.
type valueSuites struct {
	e      *testEnv
	bodies []*mir.Body
	names  [][]string
	s      *fnb
	sp     mir.SpanID
	mask   mir.LocalID
}

const checksPerSuite = 62

func (v *valueSuites) begin() {
	id := v.e.fn(fmt.Sprintf("TagSuite%d", len(v.bodies)), nil, types.I64, 0)
	v.s = v.e.body(id)
	v.sp = v.s.at(1, 1)
	v.mask = v.s.local(types.I64)
	v.s.assign(place(v.mask), use(mir.Imm(types.I64, 0)), v.sp)
	v.names = append(v.names, nil)
}

func (v *valueSuites) finish() {
	if v.s == nil {
		return
	}
	v.s.assign(place(0), use(mir.Copy(place(v.mask))), v.sp)
	v.s.ret(v.sp)
	v.bodies = append(v.bodies, v.s.b)
	v.s = nil
}

// open returns the body the next n checks go into, starting a new suite
// when the current one has no room for them.
func (v *valueSuites) open(n int) *fnb {
	if v.s != nil && len(v.names[len(v.names)-1])+n > checksPerSuite {
		v.finish()
	}
	if v.s == nil {
		v.begin()
	}
	return v.s
}

func (v *valueSuites) bit(name string) uint64 {
	last := len(v.names) - 1
	b := uint64(1) << len(v.names[last])
	v.names[last] = append(v.names[last], name)
	return b
}

func (v *valueSuites) fail(bit uint64) {
	v.s.assign(place(v.mask), bin(mir.BitOr, mir.Copy(place(v.mask)), mir.Imm(types.I64, bit)), v.sp)
}

// eq checks a == b.
func (v *valueSuites) eq(a, b mir.Operand, name string) {
	s := v.s
	c := s.local(types.Bool)
	s.assign(place(c), bin(mir.Eq, a, b), v.sp)
	bit := v.bit(name)
	ok, bad := s.newBlock(), s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
		Cases:   s.b.AddCases(mir.SwitchCase{Value: 1, Target: ok}, mir.SwitchCase{Value: 0, Target: bad}),
		Default: mir.NoBlock, Span: v.sp})
	s.cur = bad
	v.fail(bit)
	s.term(mir.Terminator{Kind: mir.TermGoto, Target: ok, Span: v.sp})
	s.cur = ok
}

// switchHits checks that a switch on the u64 discriminant d takes the arm of
// want, among arms for every value of all, as a match does.
func (v *valueSuites) switchHits(d mir.LocalID, want uint64, all []uint64, name string) {
	s := v.s
	bit := v.bit(name)
	join, bad := s.newBlock(), s.newBlock()
	var cases []mir.SwitchCase
	for _, x := range all {
		if x == want {
			cases = append(cases, mir.SwitchCase{Value: x, Target: join})
		} else {
			cases = append(cases, mir.SwitchCase{Value: x, Target: bad})
		}
	}
	s.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(d)),
		Cases: s.b.AddCases(cases...), Default: bad, Span: v.sp})
	s.cur = bad
	v.fail(bit)
	s.term(mir.Terminator{Kind: mir.TermGoto, Target: join, Span: v.sp})
	s.cur = join
}

func (v *valueSuites) discr(p mir.Place) mir.LocalID {
	d := v.s.local(types.U64)
	v.s.assign(place(d), mir.Rvalue{Kind: mir.RvDiscriminant, Place: p}, v.sp)
	return d
}

func (v *valueSuites) cast(kind mir.CastKind, a mir.Operand, to types.TypeID) mir.LocalID {
	x := v.s.local(to)
	v.s.assign(place(x), mir.Rvalue{Kind: mir.RvCast, Cast: kind, A: a, Type: to}, v.sp)
	return x
}

func (v *valueSuites) variant(et types.TypeID, vi int, ops ...mir.Operand) mir.LocalID {
	x := v.s.local(et)
	rv := mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: v.e.tt.Get(et).Item, Variant: uint32(vi), Type: et}
	if len(ops) > 0 {
		rv.Ops = v.s.b.AddOperands(ops...)
	}
	v.s.assign(place(x), rv, v.sp)
	return x
}

// floatHolds reports whether n is exactly a value of the float type ft.
func floatHolds(ft types.TypeID, n int64) bool {
	f := float64(n)
	if ft == types.F32 {
		f = float64(float32(n))
	}
	return f < 0x1p63 && int64(f) == n
}

func floatConstOf(e *testEnv, ft types.TypeID, x float64) types.ConstID {
	if ft == types.F32 {
		b := make([]byte, 4)
		types.StoreUint(b, 4, uint64(math.Float32bits(float32(x))))
		return e.consts.Intern(types.ConstValue{Type: types.F32, Align: 4, Bytes: b})
	}
	b := make([]byte, 8)
	types.StoreUint(b, 8, math.Float64bits(x))
	return e.consts.Intern(types.ConstValue{Type: types.F64, Align: 8, Bytes: b})
}

// signedTag is a signed tag type with its width in bits.
type signedTag struct {
	name string
	tag  types.TypeID
	bits int
}

var signedTags = []signedTag{
	{"i8", types.I8, 8}, {"i16", types.I16, 16}, {"i32", types.I32, 32}, {"i64", types.I64, 64}, {"int", types.Int, 64},
}

func (st signedTag) mask() uint64 { return ^uint64(0) >> (64 - st.bits) }

// sext reads the tag pattern d as a signed number.
func (st signedTag) sext(d uint64) int64 { return int64(d<<(64-st.bits)) >> (64 - st.bits) }

// discrs are the tags' bit patterns, masked as check stores them: 0, 5, -1,
// the minimum and the maximum.
func (st signedTag) discrs() []uint64 {
	m := st.mask()
	return []uint64{0, 5, m, uint64(1) << (st.bits - 1), m >> 1}
}

func buildTagCastSuites(e *testEnv) *valueSuites {
	v := &valueSuites{e: e}

	// Fieldless enums with signed tags: every variant, read as the lowering
	// of a match reads it, widened, and cast back from its number.
	for _, st := range signedTags {
		ds := st.discrs()
		et := e.enumT("E"+st.name, st.tag, ds)
		sT := e.structT("S"+st.name, types.U8, et)
		for vi, d := range ds {
			label := fmt.Sprintf("%s variant %d", st.name, st.sext(d))
			s := v.open(8)
			x := v.variant(et, vi)
			dl := v.discr(place(x))
			v.eq(mir.Copy(place(dl)), mir.Imm(types.U64, d), label+": discriminant")
			v.switchHits(dl, d, ds, label+": switch on the discriminant")
			wide := v.cast(mir.CastLossless, mir.Copy(place(x)), types.I64)
			v.eq(mir.Copy(place(wide)), mir.Imm(types.I64, uint64(st.sext(d))), label+": widened to i64 keeps the sign")
			tagv := v.cast(mir.CastLossless, mir.Copy(place(x)), st.tag)
			v.eq(mir.Copy(place(tagv)), mir.Imm(st.tag, d), label+": converted to its tag type")
			back := v.cast(mir.CastChecked, mir.Imm(types.I64, uint64(st.sext(d))), et)
			v.eq(mir.Copy(place(v.discr(place(back)))), mir.Imm(types.U64, d), label+": Cast from i64, then discriminant")
			backT := v.cast(mir.CastChecked, mir.Imm(st.tag, d), et)
			v.eq(mir.Copy(place(v.discr(place(backT)))), mir.Imm(types.U64, d), label+": Cast from its tag type, then discriminant")
			sv := s.local(sT)
			s.assign(place(sv), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(sT).Item,
				Ops: s.b.AddOperands(mir.Imm(types.U8, 0xA5), mir.Copy(place(x))), Type: sT}, v.sp)
			fd := v.discr(s.b.Place(sv, mir.Projection{Kind: mir.ProjField, A: 1, Type: et}))
			v.eq(mir.Copy(place(fd)), mir.Imm(types.U64, d), label+": discriminant of a struct field")
			r := s.local(e.tt.Ref(et))
			s.assign(place(r), mir.Rvalue{Kind: mir.RvRef, Place: place(x)}, v.sp)
			rd := v.discr(s.b.Place(r, mir.Projection{Kind: mir.ProjDeref, Type: et}))
			v.eq(mir.Copy(place(rd)), mir.Imm(types.U64, d), label+": discriminant through a reference")
		}
	}

	// Enums whose first variant carries a field and whose other variants
	// are empty with negative tags: the tag is read from memory.
	for _, st := range signedTags[:3] {
		m := st.mask()
		ds := []uint64{0, m, uint64(1) << (st.bits - 1)}
		et := e.enumT("P"+st.name, st.tag, ds, []types.TypeID{types.I32})
		for vi, d := range ds {
			label := fmt.Sprintf("%s enum with fields, variant %d", st.name, st.sext(d))
			v.open(2)
			var x mir.LocalID
			if vi == 0 {
				x = v.variant(et, vi, mir.Imm(types.I32, 42))
			} else {
				x = v.variant(et, vi)
			}
			dl := v.discr(place(x))
			v.eq(mir.Copy(place(dl)), mir.Imm(types.U64, d), label+": discriminant")
			v.switchHits(dl, d, ds, label+": switch on the discriminant")
		}
	}

	// Checked casts from floats into u64- and uint-tagged enums, whose
	// conversion takes the path for values at or above 2^63.
	bigDs := []uint64{0, 1 << 62, 1 << 63, 0xC000000000000000}
	for _, tag := range []struct {
		name string
		t    types.TypeID
	}{{"u64", types.U64}, {"uint", types.Uint}} {
		et := e.enumT("Big"+tag.name, tag.t, bigDs)
		for _, ft := range []types.TypeID{types.F64, types.F32} {
			for _, d := range bigDs {
				label := fmt.Sprintf("Cast[%s enum](%s %d)", tag.name, e.tt.TypeString(ft, nil), d)
				s := v.open(3)
				f := s.local(ft)
				s.assign(place(f), use(mir.Const(ft, floatConstOf(e, ft, float64(d)))), v.sp)
				x := v.cast(mir.CastChecked, mir.Copy(place(f)), et)
				dl := v.discr(place(x))
				v.eq(mir.Copy(place(dl)), mir.Imm(types.U64, d), label+": discriminant")
				v.switchHits(dl, d, bigDs, label+": switch on the discriminant")
				u := v.cast(mir.CastLossless, mir.Copy(place(x)), tag.t)
				v.eq(mir.Copy(place(u)), mir.Imm(tag.t, d), label+": converted to its tag type")
			}
		}
	}

	// Checked casts from floats into signed-tag enums, negative variants
	// included.
	for _, st := range signedTags {
		ds := st.discrs()
		et := e.enumT("F"+st.name, st.tag, ds)
		for _, ft := range []types.TypeID{types.F64, types.F32} {
			for _, d := range ds {
				n := st.sext(d)
				if !floatHolds(ft, n) {
					continue
				}
				label := fmt.Sprintf("Cast[%s enum](%s %d)", st.name, e.tt.TypeString(ft, nil), n)
				s := v.open(2)
				f := s.local(ft)
				s.assign(place(f), use(mir.Const(ft, floatConstOf(e, ft, float64(n)))), v.sp)
				x := v.cast(mir.CastChecked, mir.Copy(place(f)), et)
				v.eq(mir.Copy(place(v.discr(place(x)))), mir.Imm(types.U64, d), label+": discriminant")
				wide := v.cast(mir.CastLossless, mir.Copy(place(x)), types.I64)
				v.eq(mir.Copy(place(wide)), mir.Imm(types.I64, uint64(n)), label+": widened to i64")
			}
		}
	}

	// Checked casts to plain integers and to char.
	v.open(6)
	for _, c := range []struct {
		ft   types.TypeID
		x    float64
		to   types.TypeID
		want uint64
	}{
		{types.F64, 0x1p63, types.U64, 1 << 63},
		{types.F32, 0x1.8p63, types.U64, 0xC000000000000000},
		{types.F64, 0x1.8p63, types.Uint, 0xC000000000000000},
		{types.F64, 65, types.Char, 65},
		{types.F32, 0x1F600, types.Char, 0x1F600},
	} {
		f := v.s.local(c.ft)
		v.s.assign(place(f), use(mir.Const(c.ft, floatConstOf(e, c.ft, c.x))), v.sp)
		x := v.cast(mir.CastChecked, mir.Copy(place(f)), c.to)
		cmp := mir.Copy(place(x))
		if c.to == types.Char {
			cmp = mir.Copy(place(v.cast(mir.CastLossless, mir.Copy(place(x)), types.U32)))
			v.eq(cmp, mir.Imm(types.U32, c.want), fmt.Sprintf("Cast[char](%s %g)", e.tt.TypeString(c.ft, nil), c.x))
			continue
		}
		v.eq(cmp, mir.Imm(c.to, c.want), fmt.Sprintf("Cast[%s](%s %g)", e.tt.TypeString(c.to, nil), e.tt.TypeString(c.ft, nil), c.x))
	}
	ch := v.cast(mir.CastChecked, mir.Imm(types.U64, 0x10FFFF), types.Char)
	v.eq(mir.Copy(place(v.cast(mir.CastLossless, mir.Copy(place(ch)), types.U32))), mir.Imm(types.U32, 0x10FFFF), "Cast[char](u64 0x10FFFF)")
	v.finish()
	return v
}

// linkTagExe emits u, links it with the harness and the extra LLVM IR, and
// returns the executable's path.
func linkTagExe(t *testing.T, e *testEnv, u *Unit, dir, name, extraLL string) string {
	t.Helper()
	tl := needLLVM(t)
	obj := filepath.Join(dir, name+".o")
	if err := os.WriteFile(obj, emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev}), 0o644); err != nil {
		t.Fatal(err)
	}
	hobj := compileClang(t, tl, types.X86_64Windows, dir, name+"_h", ".ll", nativeHarnessLL+extraLL, "-O0")
	klib := makeKernel32Lib(t, tl, dir)
	exe := filepath.Join(dir, name+".exe")
	runTool(t, tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:"+exe, obj, hobj, klib)
	return exe
}

func TestNativeTagAndCastValuesWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	needLLVM(t)
	e := newTestEnv()
	v := buildTagCastSuites(e)
	var ll strings.Builder
	ll.WriteString("define void @mk_start() noreturn nounwind {\n")
	for i := range v.bodies {
		fmt.Fprintf(&ll, "  %%r%d = call i64 @\"mk.main.TagSuite%d\"()\n  call void @h_num(i64 %%r%d)\n  call void @h_write(ptr @s.nl, i64 1)\n", i, i, i)
	}
	ll.WriteString("  call void @ExitProcess(i32 0)\n  unreachable\n}\n")
	for i := range v.bodies {
		fmt.Fprintf(&ll, "declare i64 @\"mk.main.TagSuite%d\"()\n", i)
	}
	exe := linkTagExe(t, e, unitOf(e, v.bodies), t.TempDir(), "tagcast", ll.String())
	out, code := runExeExit(t, exe)
	lines := strings.Fields(out)
	if code != 0 || len(lines) != len(v.bodies) {
		t.Fatalf("exit %d, output %q; want exit 0 and %d masks", code, out, len(v.bodies))
	}
	checks := 0
	for i, ln := range lines {
		checks += len(v.names[i])
		m, err := strconv.ParseUint(ln, 10, 64)
		if err != nil {
			t.Fatalf("suite %d: output %q", i, ln)
		}
		for k, name := range v.names[i] {
			if m&(1<<k) != 0 {
				t.Errorf("failed: %s", name)
			}
		}
	}
	if checks < 200 {
		t.Fatalf("only %d checks ran", checks)
	}
}

// trapCase is one function TrapN(): i64 that must panic with code, or return
// when code is 0.
type trapCase struct {
	name string
	code types.PanicCode
	body func(f *fnb, sp mir.SpanID)
}

func TestNativeTrapCodesWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	needLLVM(t)
	e := newTestEnv()
	binTrap := func(op mir.BinOp, ty types.TypeID, a, b uint64) func(f *fnb, sp mir.SpanID) {
		return func(f *fnb, sp mir.SpanID) {
			x, y, r := f.local(ty), f.local(ty), f.local(ty)
			f.assign(place(x), use(mir.Imm(ty, a)), sp)
			f.assign(place(y), use(mir.Imm(ty, b)), sp)
			f.assign(place(r), bin(op, mir.Copy(place(x)), mir.Copy(place(y))), sp)
		}
	}
	castTrap := func(from types.TypeID, a mir.Operand, to types.TypeID) func(f *fnb, sp mir.SpanID) {
		return func(f *fnb, sp mir.SpanID) {
			x, r := f.local(from), f.local(to)
			f.assign(place(x), use(a), sp)
			f.assign(place(r), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastChecked, A: mir.Copy(place(x)), Type: to}, sp)
		}
	}
	var cases []trapCase
	for _, st := range signedTags {
		minV, m := uint64(1)<<(st.bits-1), st.mask()
		for _, op := range []struct {
			name string
			op   mir.BinOp
		}{{"/", mir.Div}, {"%", mir.Rem}} {
			cases = append(cases,
				trapCase{fmt.Sprintf("%s MIN %s -1", st.name, op.name), types.PanicDivideByZero, binTrap(op.op, st.tag, minV, m)},
				trapCase{fmt.Sprintf("%s 7 %s 0", st.name, op.name), types.PanicDivideByZero, binTrap(op.op, st.tag, 7, 0)},
				trapCase{fmt.Sprintf("%s MIN %s 1", st.name, op.name), 0, binTrap(op.op, st.tag, minV, 1)},
				trapCase{fmt.Sprintf("%s MIN+1 %s -1", st.name, op.name), 0, binTrap(op.op, st.tag, minV+1, m)})
		}
	}
	e8 := e.enumT("T8", types.I8, []uint64{0, 0xFF, 0x80})
	big := e.enumT("TBig", types.U64, []uint64{0, 1 << 62, 1 << 63, 0xC000000000000000})
	f64 := func(x float64) mir.Operand { return mir.Const(types.F64, floatConstOf(e, types.F64, x)) }
	f32 := func(x float64) mir.Operand { return mir.Const(types.F32, floatConstOf(e, types.F32, x)) }
	cases = append(cases,
		trapCase{"Cast[i8 enum](i64 255)", types.PanicCast, castTrap(types.I64, mir.Imm(types.I64, 255), e8)},
		trapCase{"Cast[i8 enum](i64 -129)", types.PanicCast, castTrap(types.I64, mir.Imm(types.I64, uint64(0xFFFFFFFFFFFFFF7F)), e8)},
		trapCase{"Cast[i8 enum](i64 1)", types.PanicCast, castTrap(types.I64, mir.Imm(types.I64, 1), e8)},
		trapCase{"Cast[i8 enum](i64 -1)", 0, castTrap(types.I64, mir.Imm(types.I64, ^uint64(0)), e8)},
		trapCase{"Cast[i8 enum](f64 -1)", 0, castTrap(types.F64, f64(-1), e8)},
		trapCase{"Cast[i8 enum](f64 255)", types.PanicCast, castTrap(types.F64, f64(255), e8)},
		trapCase{"Cast[u64 enum](f64 NaN)", types.PanicCast, castTrap(types.F64, f64(math.NaN()), big)},
		trapCase{"Cast[u64 enum](f64 -1)", types.PanicCast, castTrap(types.F64, f64(-1), big)},
		trapCase{"Cast[u64 enum](f64 2^64)", types.PanicCast, castTrap(types.F64, f64(0x1p64), big)},
		trapCase{"Cast[u64 enum](f64 1)", types.PanicCast, castTrap(types.F64, f64(1), big)},
		trapCase{"Cast[u64 enum](f64 2^63+2^62+2^11)", types.PanicCast, castTrap(types.F64, f64(0x1.8p63+0x1p11), big)},
		trapCase{"Cast[u64 enum](f64 1.5*2^63)", 0, castTrap(types.F64, f64(0x1.8p63), big)},
		trapCase{"Cast[u64 enum](f32 2^64)", types.PanicCast, castTrap(types.F32, f32(0x1p64), big)},
		trapCase{"Cast[u64 enum](f32 2^63)", 0, castTrap(types.F32, f32(0x1p63), big)},
		trapCase{"Cast[char](f64 0x110000)", types.PanicCast, castTrap(types.F64, f64(0x110000), types.Char)},
		trapCase{"Cast[char](f64 0xD800)", types.PanicCast, castTrap(types.F64, f64(0xD800), types.Char)},
		trapCase{"Cast[char](f64 -1)", types.PanicCast, castTrap(types.F64, f64(-1), types.Char)},
		trapCase{"Cast[char](u64 2^32+65)", types.PanicCast, castTrap(types.U64, mir.Imm(types.U64, 1<<32|65), types.Char)},
	)
	// A match on each variant of a signed-tag enum, with no default arm: a
	// discriminant that is no arm's value runs into the unreachable trap.
	for _, st := range signedTags {
		ds := st.discrs()
		et := e.enumT("M"+st.name, st.tag, ds)
		for vi, d := range ds {
			cases = append(cases, trapCase{fmt.Sprintf("match on %s variant %d", st.name, st.sext(d)), 0, func(f *fnb, sp mir.SpanID) {
				x, dl := f.local(et), f.local(types.U64)
				f.assign(place(x), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: e.tt.Get(et).Item, Variant: uint32(vi), Type: et}, sp)
				f.assign(place(dl), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(x)}, sp)
				join := f.newBlock()
				var arms []mir.SwitchCase
				for _, w := range ds {
					arms = append(arms, mir.SwitchCase{Value: w, Target: join})
				}
				f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(dl)), Cases: f.b.AddCases(arms...), Default: mir.NoBlock, Span: sp})
				f.cur = join
			}})
		}
	}

	var bodies []*mir.Body
	var ll strings.Builder
	ll.WriteString(`declare ptr @GetCommandLineA() nounwind
@s.ret = private constant [9 x i8] c"returned\0A"
define void @mk_start() noreturn nounwind {
entry:
  %cl = call ptr @GetCommandLineA()
  br label %scan
scan:
  %p = phi ptr [ %cl, %entry ], [ %pn, %next ]
  %c = load i8, ptr %p, align 1
  %z = icmp eq i8 %c, 0
  br i1 %z, label %bad, label %chk
chk:
  %at = icmp eq i8 %c, 64
  %pn = getelementptr inbounds i8, ptr %p, i64 1
  br i1 %at, label %num, label %next
next:
  br label %scan
num:
  %q = phi ptr [ %pn, %chk ], [ %qn, %dig ]
  %v = phi i64 [ 0, %chk ], [ %vn, %dig ]
  %d = load i8, ptr %q, align 1
  %d0 = sub i8 %d, 48
  %isd = icmp ult i8 %d0, 10
  br i1 %isd, label %dig, label %run
dig:
  %dx = zext i8 %d0 to i64
  %v10 = mul i64 %v, 10
  %vn = add i64 %v10, %dx
  %qn = getelementptr inbounds i8, ptr %q, i64 1
  br label %num
run:
  switch i64 %v, label %bad [
`)
	for i, c := range cases {
		id := e.fn(fmt.Sprintf("Trap%d", i), nil, types.I64, 0)
		f := e.body(id)
		sp := f.at(uint32(i)+1, 1)
		c.body(f, sp)
		f.assign(place(0), use(mir.Imm(types.I64, 0)), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
		fmt.Fprintf(&ll, "    i64 %d, label %%t%d\n", i, i)
	}
	ll.WriteString("  ]\n")
	for i := range cases {
		fmt.Fprintf(&ll, "t%d:\n  %%r%d = call i64 @\"mk.main.Trap%d\"()\n  br label %%done\n", i, i, i)
	}
	ll.WriteString(`done:
  call void @h_write(ptr @s.ret, i64 9)
  call void @ExitProcess(i32 0)
  unreachable
bad:
  call void @ExitProcess(i32 3)
  unreachable
}
`)
	for i := range cases {
		fmt.Fprintf(&ll, "declare i64 @\"mk.main.Trap%d\"()\n", i)
	}
	exe := linkTagExe(t, e, unitOf(e, bodies), t.TempDir(), "traps", ll.String())
	for i, c := range cases {
		out, code := runExeExit(t, exe, fmt.Sprintf("@%d", i))
		if c.code == 0 {
			if code != 0 || out != "returned\n" {
				t.Errorf("%s: exit %d, output %q; want it to return", c.name, code, out)
			}
			continue
		}
		want := fmt.Sprintf("panic: %d at", c.code)
		if code != 101 || !strings.Contains(out, want) {
			t.Errorf("%s: exit %d, output %q; want exit 101 and %q", c.name, code, out, want)
		}
	}
}
