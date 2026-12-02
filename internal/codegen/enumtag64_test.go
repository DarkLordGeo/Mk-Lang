// Why: a payload-free enum whose tag type is 64 bits wide (u64, i64, int,
// uint) is a scalar already as wide as the discriminant, so reading its
// discriminant must not widen it; a match over such an enum must compile
// and select the declared variant on every target and profile.
// What: TestEnumTag64Discriminant (IR on all four hosted targets, objects
// for the aarch64 ones) and TestEnumTag64Run (matches, checked casts into
// the enums, lossless casts out of them and their traps, executed on
// x86_64 Windows and Linux at -O0 and -O2).
// How: hand-built bodies over enums with u64, i64 (negative tags), int and
// uint tags, and an i32-tagged control; a harness calls each and prints
// the results, one stdin byte selecting a trap case.

package codegen

import (
	"fmt"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// tag64Enums are the enums of the 64-bit tag tests: each name, tag type
// and discriminants (bit patterns, as MIR switches on them).
var tag64Enums = []struct {
	name   string
	tag    types.TypeID
	discrs []uint64
}{
	{"W64", types.U64, []uint64{0, 1 << 32, 0xFFFF_FFFF_FFFF_FFFE, 0xFFFF_FFFF_FFFF_FFFF}},
	{"N64", types.I64, []uint64{1 << 63, 0xFFFF_FFFF_FFFF_FFFF, 0, 1<<63 - 1}},
	{"IW", types.Int, []uint64{0xFFFF_FFFF_FFFF_FFFB, 1_000_000_000_000}},
	{"UW", types.Uint, []uint64{7, 1 << 63}},
	{"N32", types.I32, []uint64{0xFFFF_FFFF, 5}},
}

// matchTagFn is Match<name>(e: E): i64, a match over every variant of E
// returning the variant's index; an unknown tag panics with PanicEnumTag.
func matchTagFn(e *testEnv, name string, et types.TypeID, discrs []uint64) *mir.Body {
	f := e.body(e.fn("Match"+name, []types.TypeID{et}, types.I64, 0))
	d := f.local(types.U64)
	f.assign(place(d), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(1)}, f.at(2, 5))
	var cases []mir.SwitchCase
	var arms []mir.BlockID
	for range discrs {
		arms = append(arms, f.newBlock())
	}
	for i, v := range discrs {
		cases = append(cases, mir.SwitchCase{Value: v, Target: arms[i]})
	}
	bad := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(d)), Cases: f.b.AddCases(cases...), Default: bad})
	for i, a := range arms {
		f.cur = a
		f.assign(place(0), use(mir.Imm(types.I64, uint64(i))), f.at(3, 1))
		f.ret(f.at(3, 1))
	}
	f.cur = bad
	f.term(mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicEnumTag, Span: f.at(2, 5)})
	return f.b
}

// fieldMatchFn is FieldMatchN64(e: N64): i64: e stored in a struct
// { u8, N64 }, then matched through the field projection.
func fieldMatchFn(e *testEnv, et types.TypeID, discrs []uint64) *mir.Body {
	st := e.structT("HoldN64", types.U8, et)
	f := e.body(e.fn("FieldMatchN64", []types.TypeID{et}, types.I64, 0))
	s, d := f.local(st), f.local(types.U64)
	f.assign(place(s), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(st).Item,
		Ops: f.b.AddOperands(mir.Imm(types.U8, 1), mir.Copy(place(1))), Type: st}, f.at(6, 1))
	fp := f.b.Place(s, mir.Projection{Kind: mir.ProjField, A: 1, Type: et})
	f.assign(place(d), mir.Rvalue{Kind: mir.RvDiscriminant, Place: fp}, f.at(7, 1))
	var arms []mir.BlockID
	var cases []mir.SwitchCase
	for i, v := range discrs {
		arms = append(arms, f.newBlock())
		cases = append(cases, mir.SwitchCase{Value: v, Target: arms[i]})
	}
	bad := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(d)), Cases: f.b.AddCases(cases...), Default: bad})
	for i, a := range arms {
		f.cur = a
		f.assign(place(0), use(mir.Imm(types.I64, uint64(100+i))), f.at(8, 1))
		f.ret(f.at(8, 1))
	}
	f.cur = bad
	f.term(mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicEnumTag, Span: f.at(7, 1)})
	return f.b
}

// tag64Bodies are the functions TestEnumTag64Run calls: a match per enum,
// the field match, checked casts into the 64-bit enums and lossless casts
// out of them.
func tag64Bodies(e *testEnv) []*mir.Body {
	et := map[string]types.TypeID{}
	var bodies []*mir.Body
	for _, en := range tag64Enums {
		et[en.name] = e.enumT(en.name, en.tag, en.discrs)
		bodies = append(bodies, matchTagFn(e, en.name, et[en.name], en.discrs))
	}
	bodies = append(bodies,
		fieldMatchFn(e, et["N64"], tag64Enums[1].discrs),
		castFn(e, "I64ToN64", types.I64, et["N64"], mir.CastChecked),
		castFn(e, "I32ToN64", types.I32, et["N64"], mir.CastChecked),
		castFn(e, "U64ToW64", types.U64, et["W64"], mir.CastChecked),
		castFn(e, "IntToIW", types.Int, et["IW"], mir.CastChecked),
		castFn(e, "UintToUW", types.Uint, et["UW"], mir.CastChecked),
		castFn(e, "N64ToI64", et["N64"], types.I64, mir.CastLossless),
		castFn(e, "W64ToU64", et["W64"], types.U64, mir.CastLossless),
		castFn(e, "N32ToI64", et["N32"], types.I64, mir.CastLossless),
	)
	return bodies
}

// TestEnumTag64Discriminant: the discriminant of a payload-free enum with a
// 64-bit tag is its tag load itself (no zext of an i64, which LLVM refuses:
// the ICE "zext i64 to i64 is not a valid cast"); an i32 tag still
// zero-extends. Every hosted target emits in both profiles, and the
// aarch64 modules compile at -O0 and -O2.
func TestEnumTag64Discriminant(t *testing.T) {
	t.Parallel()
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux, types.Aarch64Linux, types.Aarch64Macos} {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			t.Run(fmt.Sprint(target.Name, "/", prof), func(t *testing.T) {
				t.Parallel()
				e := newTestEnv()
				ll := emit(t, e, unitOf(e, tag64Bodies(e)), target, prof)
				for _, name := range []string{"MatchW64", "MatchN64", "MatchIW", "MatchUW", "FieldMatchN64"} {
					fn := fnText(ll, "mk.main."+name)
					if fn == "" {
						t.Fatalf("no %s in the module", name)
					}
					if strings.Contains(fn, "zext i64") || strings.Contains(fn, "sext i64") {
						t.Errorf("%s widens an i64 tag:\n%s", name, fn)
					}
					if !strings.Contains(fn, "switch i64") {
						t.Errorf("%s has no switch on the i64 tag:\n%s", name, fn)
					}
				}
				if fn := fnText(ll, "mk.main.MatchN32"); !strings.Contains(fn, "zext i32") {
					t.Errorf("MatchN32 does not zero-extend its i32 tag:\n%s", fn)
				}
				if target.Arch == types.ArchArm64 {
					opt := map[types.Profile]string{types.Dev: "-O0", types.Release: "-O2"}[prof]
					clangC(t, target, t.TempDir(), "tag64", ll, opt)
				}
			})
		}
	}
}

// tag64Decls are the harness's declarations of tag64Bodies' functions.
const tag64Decls = `
declare i64 @mk.main.MatchW64(i64)
declare i64 @mk.main.MatchN64(i64)
declare i64 @mk.main.MatchIW(i64)
declare i64 @mk.main.MatchUW(i64)
declare i64 @mk.main.MatchN32(i32)
declare i64 @mk.main.FieldMatchN64(i64)
declare i64 @mk.main.I64ToN64(i64)
declare i64 @mk.main.I32ToN64(i32)
declare i64 @mk.main.U64ToW64(i64)
declare i64 @mk.main.IntToIW(i64)
declare i64 @mk.main.UintToUW(i64)
declare i64 @mk.main.N64ToI64(i64)
declare i64 @mk.main.W64ToU64(i64)
declare i64 @mk.main.N32ToI64(i32)
`

// tag64Ok are the harness's calls on stdin byte 0, one result per line
// (h_num prints an i64 signed), with the output they must print. %rN
// names call N's result, so a later call can take an earlier one's.
var tag64Ok = []struct{ call, want string }{
	{"@mk.main.MatchW64(i64 0)", "0"},
	{"@mk.main.MatchW64(i64 4294967296)", "1"},
	{"@mk.main.MatchW64(i64 -2)", "2"},
	{"@mk.main.MatchW64(i64 -1)", "3"},
	{"@mk.main.MatchN64(i64 -9223372036854775808)", "0"},
	{"@mk.main.MatchN64(i64 -1)", "1"},
	{"@mk.main.MatchN64(i64 0)", "2"},
	{"@mk.main.MatchN64(i64 9223372036854775807)", "3"},
	{"@mk.main.MatchIW(i64 -5)", "0"},
	{"@mk.main.MatchIW(i64 1000000000000)", "1"},
	{"@mk.main.MatchUW(i64 7)", "0"},
	{"@mk.main.MatchUW(i64 -9223372036854775808)", "1"},
	{"@mk.main.MatchN32(i32 -1)", "0"},
	{"@mk.main.MatchN32(i32 5)", "1"},
	{"@mk.main.FieldMatchN64(i64 -1)", "101"},
	{"@mk.main.FieldMatchN64(i64 9223372036854775807)", "103"},
	{"@mk.main.I64ToN64(i64 -1)", "-1"},
	{"@mk.main.MatchN64(i64 %r16)", "1"},
	{"@mk.main.I64ToN64(i64 -9223372036854775808)", "-9223372036854775808"},
	{"@mk.main.MatchN64(i64 %r18)", "0"},
	{"@mk.main.I32ToN64(i32 -1)", "-1"},
	{"@mk.main.I32ToN64(i32 0)", "0"},
	{"@mk.main.U64ToW64(i64 -2)", "-2"},
	{"@mk.main.MatchW64(i64 %r22)", "2"},
	{"@mk.main.IntToIW(i64 -5)", "-5"},
	{"@mk.main.UintToUW(i64 -9223372036854775808)", "-9223372036854775808"},
	{"@mk.main.N64ToI64(i64 -9223372036854775808)", "-9223372036854775808"},
	{"@mk.main.W64ToU64(i64 -1)", "-1"},
	{"@mk.main.N32ToI64(i32 -1)", "-1"},
}

// tag64Traps are the checked casts that must panic with PanicCast at the
// cast's site (line 4, column 9), selected by stdin byte 1+i.
var tag64Traps = []struct{ name, call string }{
	{"n64five", "@mk.main.I64ToN64(i64 5)"},
	{"n64minus2", "@mk.main.I64ToN64(i64 -2)"},
	{"n64nearmin", "@mk.main.I64ToN64(i64 -9223372036854775807)"},
	{"i32minus2", "@mk.main.I32ToN64(i32 -2)"},
	{"w64two", "@mk.main.U64ToW64(i64 2)"},
	{"w64low32", "@mk.main.U64ToW64(i64 4294967295)"},
	{"iwminus4", "@mk.main.IntToIW(i64 -4)"},
	{"uwhighplus1", "@mk.main.UintToUW(i64 -9223372036854775807)"},
}

// TestEnumTag64Run: the matches pick the declared variant for every tag,
// negative i64 tags and i64::MIN included; a checked cast into a 64-bit
// enum returns the tag for a declared value and panics with PanicCast for
// any other; lossless casts out return the tag unchanged (the i32 control
// sign-extends). x86_64 Windows and Linux, dev at -O0 and release at -O2.
func TestEnumTag64Run(t *testing.T) {
	t.Parallel()
	var body, want strings.Builder
	for i, c := range tag64Ok {
		body.WriteString(pn(i, c.call))
		want.WriteString(c.want + "\n")
	}
	for _, target := range runTargets {
		for _, opt := range []string{"-O0", "-O2"} {
			t.Run(target.Name+opt, func(t *testing.T) {
				t.Parallel()
				if _, why := hostRunner(target); why != "" {
					skipRunner(t, why)
				}
				e := newTestEnv()
				prof := map[string]types.Profile{"-O0": types.Dev, "-O2": types.Release}[opt]
				ll := emit(t, e, unitOf(e, tag64Bodies(e)), target, prof)
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				var h strings.Builder
				h.WriteString(osIR + harnessRT + runDecls + tag64Decls)
				h.WriteString("\ndefine void @\"mk.std.task.Start\"(ptr %sp) noreturn nounwind {\nentry:\n  %sel = call i32 @h_read1()\n  switch i32 %sel, label %ok [\n")
				for i := range tag64Traps {
					fmt.Fprintf(&h, "    i32 %d, label %%tr%d\n", 1+i, i)
				}
				h.WriteString("  ]\nok:\n" + body.String() + "  br label %done\n")
				for i, tr := range tag64Traps {
					fmt.Fprintf(&h, "tr%d:\n  %%t%d = call i64 %s\n  br label %%done\n", i, i, tr.call)
				}
				h.WriteString("done:\n  call void @h_exit(i32 0)\n  unreachable\n}\n")
				objs := []string{
					clangC(t, target, dir, "support", supportLL(t, target), "-O2"),
					clangC(t, target, dir, "pack", ll, opt),
					clangC(t, target, dir, "harness", h.String(), "-O0"),
				}
				exe := linkExe(t, target, dir, objs, linkOpts{kernel: kernel, release: opt == "-O2"})
				if out, code := runExeStdin(t, target, exe, "", "\x00"); code != 0 || out != want.String() {
					t.Errorf("exit %d, output:\n%s\nwant:\n%s", code, out, want.String())
				}
				w := fmt.Sprintf("panic: %d at main/t.mk:4:9\n", types.PanicCast)
				for i, tr := range tag64Traps {
					if out, code := runExeStdin(t, target, exe, "", string([]byte{byte(1 + i)})); code != 101 || out != w {
						t.Errorf("%s (%s): exit %d, output %q; want 101 and %q", tr.name, tr.call, code, out, w)
					}
				}
			})
		}
	}
}
