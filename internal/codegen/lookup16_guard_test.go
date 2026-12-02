// Why: simd.Lookup16 picks pshufb, its AVX2 or AVX-512 form, AArch64's tbl
// or a lane-by-lane loop from the features of the function it is emitted
// in, and Vec.CopyToMasked stores through an address that may lie past the
// slice when no lane is set; each choice must hold for every function
// shape and build that reaches it.
//
// What: TestLookup16Form (the form per target, cpu level, cpu clause,
// general-regs-only and lane count), TestLookup16FnValue (Lookup16 named
// as a fn value: its wrapper has no Funcs index) and
// TestCopyToMaskedAddress (the masked store's address is no inbounds GEP).
//
// How: hand-built bodies emitted with EmitPack, the function's IR checked
// for the intrinsic it calls, and the module compiled with clang -O2 for
// its target.

package codegen

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// emitSimdGuardIR is the IR of u under cfg; an ICE or panic fails the test.
func emitSimdGuardIR(t *testing.T, e *testEnv, u *Unit, cfg Config) (ll string) {
	t.Helper()
	for _, f := range u.Funcs {
		if f.Body != nil {
			if err := f.Body.Validate(&mir.Env{Types: e.tt}); err != nil {
				t.Fatalf("%s: %v", f.Symbol, err)
			}
		}
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("EmitPack panicked: %v", r)
		}
	}()
	var sb strings.Builder
	if _, err := EmitPack(u, 0, e, cfg, &sb); err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

// lookupForms are the intrinsic names of Lookup16's table forms.
var lookupForms = []string{"@llvm.x86.ssse3.pshuf.b.128", "@llvm.x86.avx2.pshuf.b", "@llvm.x86.avx512.pshuf.b.512", "@llvm.aarch64.neon.tbl1"}

// checkLookupForm fails unless text calls exactly the form want (n calls of
// it, or none of any form and the lane-by-lane extracts when want is "").
func checkLookupForm(t *testing.T, text, want string, calls int) {
	t.Helper()
	for _, f := range lookupForms {
		got := len(regexp.MustCompile(regexp.QuoteMeta(f)+`(\.v\d+i8)?\(`).FindAllString(text, -1))
		if f == want {
			if got != calls {
				t.Errorf("%d calls of %s, want %d:\n%s", got, f, calls, text)
			}
		} else if got != 0 {
			t.Errorf("%d calls of %s, want none:\n%s", got, f, text)
		}
	}
	if want == "" && !strings.Contains(text, "extractelement <") {
		t.Errorf("no lane-by-lane form:\n%s", text)
	}
}

func TestLookup16Form(t *testing.T) {
	t.Parallel()
	const (
		p128 = "@llvm.x86.ssse3.pshuf.b.128"
		p256 = "@llvm.x86.avx2.pshuf.b"
		p512 = "@llvm.x86.avx512.pshuf.b.512"
		tbl  = "@llvm.aarch64.neon.tbl1"
	)
	cases := []struct {
		name   string
		target types.Target
		cpu    string   // Config.CPU
		gro    bool     // Config.GeneralRegsOnly
		own    []string // the function's cpu clause
		n      int
		want   string
		calls  int
	}{
		{"linux_v2_16", types.X86_64Linux, "x86-64-v2", false, nil, 16, p128, 1},
		{"linux_v2_32", types.X86_64Linux, "x86-64-v2", false, nil, 32, p128, 2},
		{"linux_v2_64", types.X86_64Linux, "x86-64-v2", false, nil, 64, p128, 4},
		{"windows_v2_16", types.X86_64Windows, "x86-64-v2", false, nil, 16, p128, 1},
		{"windows_v2_64", types.X86_64Windows, "x86-64-v2", false, nil, 64, p128, 4},
		{"linux_v3_16", types.X86_64Linux, "x86-64-v3", false, nil, 16, p128, 1},
		{"linux_v3_32", types.X86_64Linux, "x86-64-v3", false, nil, 32, p256, 1},
		{"linux_v3_64", types.X86_64Linux, "x86-64-v3", false, nil, 64, p256, 2},
		{"linux_v4_64", types.X86_64Linux, "x86-64-v4", false, nil, 64, p512, 1},
		{"linux_v4_32", types.X86_64Linux, "x86-64-v4", false, nil, 32, p256, 1},
		{"linux_v2_own_avx2_32", types.X86_64Linux, "x86-64-v2", false, []string{"avx2"}, 32, p256, 1},
		{"linux_v2_own_avx512bw_64", types.X86_64Linux, "x86-64-v2", false, []string{"avx512bw"}, 64, p512, 1},
		{"windows_v2_own_avx2_64", types.X86_64Windows, "x86-64-v2", false, []string{"avx2"}, 64, p256, 2},
		// Lane counts below 16 have no whole pshufb chunk.
		{"linux_v2_8", types.X86_64Linux, "x86-64-v2", false, nil, 8, "", 0},
		{"linux_v2_4", types.X86_64Linux, "x86-64-v2", false, nil, 4, "", 0},
		{"linux_v3_8", types.X86_64Linux, "x86-64-v3", false, nil, 8, "", 0},
		// Freestanding: no baseline; a cpu clause holding ssse3 enables it.
		{"free_16", types.X86_64Freestanding, "", false, nil, 16, "", 0},
		{"free_own_ssse3_16", types.X86_64Freestanding, "", false, []string{"ssse3"}, 16, p128, 1},
		{"free_own_sse2_16", types.X86_64Freestanding, "", false, []string{"sse2"}, 16, "", 0},
		{"free_own_avx2_32", types.X86_64Freestanding, "", false, []string{"avx2"}, 32, p256, 1},
		// General-regs-only: a function without sse2 in its own set is
		// compiled -sse, whatever the baseline and cpu level say.
		{"free_gro_16", types.X86_64Freestanding, "", true, nil, 16, "", 0},
		{"free_gro_own_sse2_16", types.X86_64Freestanding, "", true, []string{"sse2"}, 16, "", 0},
		{"free_gro_own_ssse3_16", types.X86_64Freestanding, "", true, []string{"ssse3"}, 16, p128, 1},
		{"linux_gro_v2_16", types.X86_64Linux, "x86-64-v2", true, nil, 16, "", 0},
		{"linux_gro_v3_32", types.X86_64Linux, "x86-64-v3", true, nil, 32, "", 0},
		{"linux_gro_v4_64", types.X86_64Linux, "x86-64-v4", true, nil, 64, "", 0},
		{"linux_gro_v3_own_ssse3_32", types.X86_64Linux, "x86-64-v3", true, []string{"ssse3"}, 32, p256, 1},
		// AArch64: tbl per 16 lanes, lane by lane below 16.
		{"arm64_16", types.Aarch64Linux, "generic", false, nil, 16, tbl, 1},
		{"arm64_64", types.Aarch64Linux, "generic", false, nil, 64, tbl, 4},
		{"arm64_8", types.Aarch64Linux, "generic", false, nil, 8, "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv()
			k := newSimdKit(e)
			v, tv := k.vec(types.U8, c.n), k.vec(types.U8, 16)
			item := e.fn("Look", []types.TypeID{v, tv}, types.Void, 0)
			if c.own != nil {
				set, bad := types.CPUClosure(c.target.Arch, c.own)
				if bad != "" {
					t.Fatalf("cpu %v: %s", c.own, bad)
				}
				e.items.Get(item).Decl.(*types.FuncDecl).Sig.CPU = set
			}
			f := e.body(item)
			f.call(k.fn("std.simd.Lookup16"), []types.GenericArg{cN(e, c.n)}, v, mir.Copy(place(1)), mir.Copy(place(2)))
			f.ret(f.at(2, 1))
			cfg := Config{Target: c.target, Profile: types.Release, CPU: c.cpu, GeneralRegsOnly: c.gro}
			ll := emitSimdGuardIR(t, e, unitOf(e, []*mir.Body{f.b}), cfg)
			text := fnText(ll, "mk.main.Look")
			if text == "" {
				t.Fatalf("no mk.main.Look in:\n%s", ll)
			}
			checkLookupForm(t, text, c.want, c.calls)
			clangC(t, c.target, t.TempDir(), "look", ll, "-O2")
		})
	}
}

// lookup16Item declares std.simd.Lookup16[const N](idx: Vec[u8, N],
// table: Vec[u8, 16]): Vec[u8, N] as vec.mk does, over g's Vec.
func lookup16Item(e *testEnv, g *genericVec) types.ItemID {
	nParam := types.ConstArg{Kind: types.CAParam, Param: 0, Type: types.Int}
	vn := e.tt.Named(g.item, []types.GenericArg{types.TypeArg(types.U8), types.ConstGenericArg(nParam)})
	sig := types.Signature{Name: e.in.Intern("Lookup16"), Result: vn,
		Generics: []types.GenericParam{{Name: e.in.Intern("N"), Const: true, Type: types.Int}},
		Params:   []types.Param{{Name: e.in.Intern("idx"), Type: vn}, {Name: e.in.Intern("table"), Type: g.at(types.U8, 16)}}}
	id := e.itemIn("std.simd", types.ItemKey("std.simd", "Lookup16"), "Lookup16", types.KindFunc,
		&types.FuncDecl{Sig: sig, Bodiless: true, Intrinsic: true})
	e.items.Get(id).Decl.(*types.FuncDecl).Sig.Item = id
	return id
}

// TestLookup16FnValue: Lookup16 named as a fn value gets a wrapper with no
// Funcs index; its body picks its form from the baseline and cpu level
// (pshufb on hosted x86_64, tbl on AArch64, lane by lane in a
// general-regs-only bin), whether taken at the baseline or in a cpu
// function, and the module compiles.
func TestLookup16FnValue(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		target types.Target
		cpu    string
		gro    bool
		own    []string // the taking function's cpu clause
		want   string
		per16  bool // one call per 16 lanes (else none)
	}{
		{"linux", types.X86_64Linux, "x86-64-v2", false, nil, "@llvm.x86.ssse3.pshuf.b.128", true},
		{"windows", types.X86_64Windows, "x86-64-v2", false, nil, "@llvm.x86.ssse3.pshuf.b.128", true},
		{"linux_in_avx2", types.X86_64Linux, "x86-64-v2", false, []string{"avx2"}, "@llvm.x86.ssse3.pshuf.b.128", true},
		{"windows_in_avx512bw", types.X86_64Windows, "x86-64-v2", false, []string{"avx512bw"}, "@llvm.x86.ssse3.pshuf.b.128", true},
		{"free_in_ssse3", types.X86_64Freestanding, "", false, []string{"ssse3"}, "", false},
		{"free_gro_in_ssse3", types.X86_64Freestanding, "", true, []string{"ssse3"}, "", false},
		{"arm64", types.Aarch64Linux, "generic", false, nil, "@llvm.aarch64.neon.tbl1", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv()
			g := newGenericVec(e)
			look := lookup16Item(e, g)
			var bodies []*mir.Body
			for _, n := range []int{16, 32, 64} {
				vn := g.at(types.U8, n)
				fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: vn, Into: types.NoParam}, {Type: g.at(types.U8, 16), Into: types.NoParam}}, Result: vn})
				item := e.fn(fmt.Sprintf("Take%d", n), nil, fnT, 0)
				if c.own != nil {
					set, bad := types.CPUClosure(c.target.Arch, c.own)
					if bad != "" {
						t.Fatalf("cpu %v: %s", c.own, bad)
					}
					e.items.Get(item).Decl.(*types.FuncDecl).Sig.CPU = set
				}
				f := e.body(item)
				f.assign(place(0), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: look, Args: f.b.AddGenericArgs(cN(e, n))}, Type: fnT}, f.at(uint32(n), 1))
				f.ret(f.at(uint32(n), 1))
				bodies = append(bodies, f.b)
			}
			cfg := Config{Target: c.target, Profile: types.Release, CPU: c.cpu, GeneralRegsOnly: c.gro}
			ll := emitSimdGuardIR(t, e, unitOf(e, bodies), cfg)
			ws := regexp.MustCompile(`define [^@]*@"?(mk\.std\.simd\.Lookup16\.fn\.\d+)"?\(`).FindAllStringSubmatch(ll, -1)
			if len(ws) != 3 {
				t.Fatalf("%d Lookup16 wrappers, want 3:\n%s", len(ws), ll)
			}
			for _, w := range ws {
				text := fnText(ll, w[1])
				n := 0
				for _, l := range []int{16, 32, 64} {
					if strings.Contains(text, fmt.Sprintf("<%d x i8>", l)) {
						n = l
					}
				}
				calls := 0
				if c.per16 {
					calls = n / 16
				}
				checkLookupForm(t, text, c.want, calls)
			}
			clangC(t, c.target, t.TempDir(), "lookfn", ll, "-O2")
		})
	}
}

// TestCopyToMaskedAddress: CopyToMasked's masked store writes through a
// getelementptr without inbounds (with no lane set, i may lie past the
// slice's end and nothing traps), on every target and lane type; the module
// compiles.
func TestCopyToMaskedAddress(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		target types.Target
		cpu    string
	}{{types.X86_64Linux, "x86-64-v2"}, {types.X86_64Windows, "x86-64-v2"}, {types.X86_64Freestanding, ""}, {types.Aarch64Linux, "generic"}} {
		t.Run(c.target.Name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv()
			k := newSimdKit(e)
			var bodies []*mir.Body
			lanes := []struct {
				l simdLane
				n int
			}{{simdLanes[4], 16}, {simdLanes[11], 4}, {simdLanes[2], 8}, {simdLanes[4], 64}}
			for _, ln := range lanes {
				v := k.vec(ln.l.id, ln.n)
				f := e.body(e.fn(fmt.Sprintf("Store_%s_%d", ln.l.name, ln.n), []types.TypeID{v, v, e.tt.MutSlice(ln.l.id), types.Int}, types.Void, 0))
				ga := []types.GenericArg{types.TypeArg(ln.l.id), cN(e, ln.n)}
				m := f.call(k.fn("std.simd.Vec:Eq"), ga, v, mir.Copy(place(1)), mir.Copy(place(2)))
				f.call(k.fn("std.simd.Vec:CopyToMasked"), ga, types.Void, mir.Copy(place(1)), mir.Copy(place(3)), mir.Copy(place(4)), mir.Copy(place(m)))
				f.ret(f.at(3, 1))
				bodies = append(bodies, f.b)
			}
			ll := emitSimdGuardIR(t, e, unitOf(e, bodies), Config{Target: c.target, Profile: types.Dev, CPU: c.cpu})
			store := regexp.MustCompile(`call void @llvm\.masked\.store\.[^(]+\(<[^>]+> %[\w.]+, ptr (%[\w.]+),`)
			for _, ln := range lanes {
				text := fnText(ll, fmt.Sprintf("mk.main.Store_%s_%d", ln.l.name, ln.n))
				mm := store.FindStringSubmatch(text)
				if mm == nil {
					t.Fatalf("no masked store in:\n%s", text)
				}
				def := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(mm[1]) + ` = (getelementptr[^\n]*)`).FindStringSubmatch(text)
				if def == nil {
					t.Fatalf("the masked store's address %s is no getelementptr:\n%s", mm[1], text)
				}
				if strings.Contains(def[1], "inbounds") || strings.Contains(def[1], "nuw") || strings.Contains(def[1], "nusw") {
					t.Errorf("the masked store's address is %s, want a plain getelementptr", def[1])
				}
			}
			clangC(t, c.target, t.TempDir(), "masked", ll, "-O2")
		})
	}
}
