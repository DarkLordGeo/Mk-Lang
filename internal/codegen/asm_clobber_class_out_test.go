// Why: clobber_abi("C") makes every caller-saved vector and mask register
// a discarded output, so an output of a vector or mask class beside it has
// no register left unless codegen gives it one of the clobbered registers.
// What: TestClobberABIClassOutputs, a table of class outputs of every kind
// (out, lateout, inout, inlateout, discarded) next to clobber_abi on
// Windows, Linux, freestanding, general-regs-only, aarch64 Linux and macOS,
// with and without avx512f, beside explicit registers and up to a full
// register file; TestClobberABIClassOutputsNative runs
// testdata/asm/clobberout at dev and release and builds it and
// testdata/asm/clobberout_arm64 for the other targets.
// How: each module's constraint string is checked (every class output in
// one register of the clobber set, named once, no explicit operand's,
// xmm6 to xmm15 first on Windows) and
// the module is compiled by clang at -O0 and -O2.

package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// classOutCase is one asm with clobber_abi("C"): n class outputs of kind
// and class (type ty), plus extra explicit operands.
type classOutCase struct {
	name     string
	cfg      Config
	cpu      []string
	kind     mir.AsmOperandKind
	discard  bool // the outputs are `_`
	class    string
	ty       types.TypeID
	n        int
	explicit []mir.AsmOperand // explicit operands, Out/In filled in by the builder
	allowed  []string         // the registers a class output may be pinned to
	first    string           // the register the first output takes, when set
}

// classOutModule emits the case's function A(p: ty) and returns the module
// and A's constraint string.
func classOutModule(t *testing.T, tc classOutCase) (string, string) {
	t.Helper()
	e := newTestEnv()
	item := e.fn("A", []types.TypeID{tc.ty}, types.Void, 0)
	if len(tc.cpu) > 0 {
		arch := types.ArchX64
		if tc.cfg.Target.Arch == types.ArchArm64 {
			arch = types.ArchArm64
		}
		set, bad := types.CPUClosure(arch, tc.cpu)
		if bad != "" {
			t.Fatalf("unknown feature %s", bad)
		}
		slices.Sort(set)
		e.items.Get(item).Decl.(*types.FuncDecl).Sig.CPU = set
	}
	f := e.body(item)
	var ops []mir.AsmOperand
	var tmpl []string
	arm := tc.cfg.Target.Arch == types.ArchArm64
	for i := 0; i < tc.n; i++ {
		op := mir.AsmOperand{Kind: tc.kind, Reg: tc.class, Type: tc.ty, Out: mir.Place{Local: mir.NoLocal}}
		if !tc.discard {
			op.Out = place(f.local(tc.ty))
		}
		if asmReads(tc.kind) {
			op.In = mir.Copy(place(1))
		}
		ops = append(ops, op)
		h := "{" + strconv.Itoa(i) + "}"
		switch {
		case arm && tc.ty == types.F32:
			tmpl = append(tmpl, "fmov {"+strconv.Itoa(i)+":s}, wzr")
		case arm:
			tmpl = append(tmpl, "fmov {"+strconv.Itoa(i)+":d}, xzr")
		case tc.class == "kreg":
			tmpl = append(tmpl, "kxorw "+h+", "+h+", "+h)
		case tc.class == "zmm_reg":
			tmpl = append(tmpl, "vmovsd "+h+", "+h+", "+h)
		default:
			tmpl = append(tmpl, "xorps "+h+", "+h)
		}
	}
	for _, x := range tc.explicit {
		x.Type = tc.ty
		x.Explicit = true
		if asmReads(x.Kind) {
			x.In = mir.Copy(place(1))
		}
		if asmWrites(x.Kind) {
			x.Out = place(f.local(tc.ty))
		}
		ops = append(ops, x)
	}
	f.asmBody(mir.Asm{Template: strings.Join(tmpl, "\n"), ClobberABI: "C", Operands: ops}, f.at(2, 1))
	f.ret(f.at(3, 1))
	var b strings.Builder
	if _, err := EmitPack(unitOf(e, []*mir.Body{f.b}), 0, e, tc.cfg, &b); err != nil {
		t.Fatal(err)
	}
	ll := b.String()
	text := fnText(ll, "mk.main.A")
	i := strings.Index(text, `asm sideeffect`)
	if i < 0 {
		t.Fatalf("no asm call in:\n%s", text)
	}
	rest := text[i:]
	j := strings.Index(rest, `", "`)
	if j < 0 {
		t.Fatalf("no constraint string in:\n%s", rest)
	}
	k := strings.Index(rest[j+4:], `"`)
	if k < 0 {
		t.Fatalf("no constraint string in:\n%s", rest)
	}
	return ll, rest[j+4 : j+4+k]
}

// TestClobberABIClassOutputs: next to clobber_abi("C") each output of class
// xmm_reg, kreg or vreg is pinned to its own register of the clobber set the
// class can hold (kreg never to k0), one no explicit operand names; that
// register is named once in the constraint string, no register is named
// twice, and clang compiles the module at -O0 and -O2.
func TestClobberABIClassOutputs(t *testing.T) {
	t.Parallel()
	lo, all := regRange("xmm", 0, 15), regRange("xmm", 0, 31)
	kmask, vregs := regRange("k", 1, 7), regRange("v", 0, 31)
	kinds := []struct {
		name    string
		kind    mir.AsmOperandKind
		discard bool
	}{
		{"out", mir.AsmOut, false}, {"lateout", mir.AsmLateOut, false}, {"inout", mir.AsmInOut, false},
		{"inlateout", mir.AsmInLateOut, false}, {"out_", mir.AsmOut, true},
	}
	var cases []classOutCase
	x86 := []struct {
		name string
		t    types.Target
	}{{"windows", types.X86_64Windows}, {"linux", types.X86_64Linux}, {"freestanding", types.X86_64Freestanding}}
	for _, tg := range x86 {
		// On Windows a 16-byte or narrower output takes xmm6 to xmm15 first:
		// a C callee keeps their low halves.
		first, one, oneAll := "xmm0", lo, all
		if tg.t.OS == types.OSWindows {
			first, one, oneAll = "xmm6", regRange("xmm", 6, 15), regRange("xmm", 6, 15)
		}
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			cfg := Config{Target: tg.t, Profile: prof}
			pn := tg.name + "-" + prof.String()
			for _, k := range kinds {
				cases = append(cases,
					classOutCase{name: pn + "/xmm/" + k.name, cfg: cfg, kind: k.kind, discard: k.discard, class: "xmm_reg", ty: types.F64, n: 1, allowed: one, first: first},
					classOutCase{name: pn + "/xmm-f32/" + k.name, cfg: cfg, kind: k.kind, discard: k.discard, class: "xmm_reg", ty: types.F32, n: 1, allowed: one, first: first},
					classOutCase{name: pn + "/xmm-avx512f/" + k.name, cfg: cfg, cpu: []string{"avx512f"}, kind: k.kind, discard: k.discard, class: "xmm_reg", ty: types.F64, n: 1, allowed: one, first: first},
					classOutCase{name: pn + "/zmm-avx512f/" + k.name, cfg: cfg, cpu: []string{"avx512f"}, kind: k.kind, discard: k.discard, class: "zmm_reg", ty: types.F64, n: 1, allowed: oneAll, first: first},
					classOutCase{name: pn + "/kreg-avx512f/" + k.name, cfg: cfg, cpu: []string{"avx512f"}, kind: k.kind, discard: k.discard, class: "kreg", ty: types.U16, n: 1, allowed: kmask, first: "k1"})
			}
			cases = append(cases,
				// Every low xmm register, one output each.
				classOutCase{name: pn + "/xmm16", cfg: cfg, kind: mir.AsmLateOut, class: "xmm_reg", ty: types.F64, n: 16, allowed: lo, first: first},
				classOutCase{name: pn + "/xmm8-out", cfg: cfg, kind: mir.AsmOut, class: "xmm_reg", ty: types.F64, n: 8, allowed: lo},
				classOutCase{name: pn + "/zmm32", cfg: cfg, cpu: []string{"avx512f"}, kind: mir.AsmLateOut, class: "zmm_reg", ty: types.F64, n: 32, allowed: all},
				classOutCase{name: pn + "/kreg7", cfg: cfg, cpu: []string{"avx512f"}, kind: mir.AsmLateOut, class: "kreg", ty: types.U16, n: 7, allowed: kmask},
				// Explicit registers beside them stay theirs.
				classOutCase{name: pn + "/xmm-explicit", cfg: cfg, kind: mir.AsmOut, class: "xmm_reg", ty: types.F64, n: 3, allowed: lo,
					explicit: []mir.AsmOperand{{Kind: mir.AsmIn, Reg: "xmm0"}, {Kind: mir.AsmOut, Reg: "xmm1"}, {Kind: mir.AsmInOut, Reg: "xmm2"}, {Kind: mir.AsmLateOut, Reg: "xmm3"}}},
				classOutCase{name: pn + "/xmm-explicit-full", cfg: cfg, kind: mir.AsmLateOut, class: "xmm_reg", ty: types.F64, n: 14, allowed: lo,
					explicit: []mir.AsmOperand{{Kind: mir.AsmIn, Reg: "xmm0"}, {Kind: mir.AsmOut, Reg: "xmm1"}}},
				classOutCase{name: pn + "/kreg-explicit", cfg: cfg, cpu: []string{"avx512f"}, kind: mir.AsmOut, class: "kreg", ty: types.U16, n: 5, allowed: kmask,
					explicit: []mir.AsmOperand{{Kind: mir.AsmIn, Reg: "k1"}, {Kind: mir.AsmOut, Reg: "k2"}}},
			)
		}
	}
	gro := Config{Target: types.X86_64Freestanding, Profile: types.Release, GeneralRegsOnly: true}
	for _, k := range kinds {
		cases = append(cases,
			classOutCase{name: "gro-sse2/xmm/" + k.name, cfg: gro, cpu: []string{"sse2"}, kind: k.kind, discard: k.discard, class: "xmm_reg", ty: types.F64, n: 1, allowed: lo},
			classOutCase{name: "gro-avx512f/kreg/" + k.name, cfg: gro, cpu: []string{"avx512f"}, kind: k.kind, discard: k.discard, class: "kreg", ty: types.U16, n: 1, allowed: kmask})
	}
	for _, tg := range []types.Target{types.Aarch64Linux, types.Aarch64Macos} {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			cfg := Config{Target: tg, Profile: prof}
			pn := tg.Name + "-" + prof.String()
			for _, k := range kinds {
				cases = append(cases, classOutCase{name: pn + "/vreg/" + k.name, cfg: cfg, kind: k.kind, discard: k.discard, class: "vreg", ty: types.F64, n: 1, allowed: vregs, first: "d0"},
					classOutCase{name: pn + "/vreg-f32/" + k.name, cfg: cfg, kind: k.kind, discard: k.discard, class: "vreg", ty: types.F32, n: 1, allowed: vregs, first: "s0"})
			}
			cases = append(cases,
				classOutCase{name: pn + "/vreg32", cfg: cfg, kind: mir.AsmLateOut, class: "vreg", ty: types.F64, n: 32, allowed: vregs, first: "d0"},
				classOutCase{name: pn + "/vreg32-f32", cfg: cfg, kind: mir.AsmOut, class: "vreg", ty: types.F32, n: 32, allowed: vregs, first: "s0"},
				classOutCase{name: pn + "/vreg-explicit", cfg: cfg, kind: mir.AsmOut, class: "vreg", ty: types.F64, n: 4, allowed: vregs,
					explicit: []mir.AsmOperand{{Kind: mir.AsmIn, Reg: "v0"}, {Kind: mir.AsmOut, Reg: "d1"}, {Kind: mir.AsmInOut, Reg: "v2"}}})
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ll, cons := classOutModule(t, tc)
			parts := strings.Split(cons, ",")
			arm := tc.cfg.Target.Arch == types.ArchArm64
			family := func(r string) string {
				if arm {
					return arm64Family(r)
				}
				return regFamily(r)
			}
			explicit := map[string]bool{}
			for _, x := range tc.explicit {
				explicit[family(x.Reg)] = true
			}
			allowed := map[string]bool{}
			for _, r := range tc.allowed {
				allowed[family(r)] = true
			}
			// The first n parts are the class outputs, in operand order.
			if tc.first != "" && strings.TrimLeft(parts[0], "=&") != "{"+tc.first+"}" {
				t.Errorf("the first output is %q, want {%s}", parts[0], tc.first)
			}
			pinned := map[string]bool{}
			for i := 0; i < tc.n; i++ {
				p := parts[i]
				if !strings.HasPrefix(p, "={") && !strings.HasPrefix(p, "=&{") {
					t.Errorf("output %d is %q, not pinned to a register", i, p)
					continue
				}
				if (tc.kind == mir.AsmOut || tc.kind == mir.AsmInOut) != strings.HasPrefix(p, "=&") {
					t.Errorf("output %d is %q: early clobber wrong for its kind", i, p)
				}
				fam := family(strings.Trim(strings.TrimLeft(p, "=&"), "{}"))
				switch {
				case !allowed[fam]:
					t.Errorf("output %d is %q, outside the class's clobbered registers", i, p)
				case explicit[fam]:
					t.Errorf("output %d is %q, an explicit operand's register", i, p)
				case pinned[fam]:
					t.Errorf("output %d is %q, another output's register", i, p)
				}
				pinned[fam] = true
			}
			seen := map[string]bool{}
			for _, p := range parts {
				if !strings.HasPrefix(p, "=") && !strings.HasPrefix(p, "~") && !strings.HasPrefix(p, "{") {
					continue
				}
				if strings.HasPrefix(p, "{") {
					continue // an explicit input may share a lateout's register
				}
				fam := family(strings.Trim(strings.TrimLeft(p, "=&~"), "{}"))
				if seen[fam] {
					t.Errorf("%s named twice", fam)
				}
				seen[fam] = true
			}
			if t.Failed() {
				t.Logf("constraints: %s", cons)
			}
			for _, opt := range []string{"-O0", "-O2"} {
				if tc.cfg.GeneralRegsOnly {
					dir := needLLVM(t)
					p := filepath.Join(t.TempDir(), "gro.ll")
					if err := os.WriteFile(p, []byte(ll), 0o644); err != nil {
						t.Fatal(err)
					}
					runTool(t, tool(dir, "clang"), "--target=x86_64-unknown-none-elf", "-c", opt, "-Wno-override-module", "-o", p+".o", p)
					continue
				}
				clangC(t, tc.cfg.Target, t.TempDir(), "cls", ll, opt)
			}
		})
	}
}

// TestClobberABIClassOutputsNative builds testdata/asm/clobberout with mk
// and runs it at dev and release on an x86_64 host, and builds it for
// x86_64-linux and x86_64-windows, and testdata/asm/clobberout_arm64 (vreg
// outputs of 4, 8 and 16 bytes) for aarch64-linux and aarch64-macos: xmm_reg outputs of every kind, an f32
// and a Vec, outputs beside explicit vector registers, ymm_reg under avx2,
// zmm_reg and kreg under avx512f, each next to clobber_abi("C"), and on
// Windows an xmm_reg inout that keeps its value across a call that changes
// xmm0 to xmm5.
func TestClobberABIClassOutputsNative(t *testing.T) {
	t.Parallel()
	needLLVM(t)
	exe := simdMkExe(t)
	copySrc := func(t *testing.T, pkg string) string {
		src := filepath.Join("testdata", "asm", pkg)
		dir := t.TempDir()
		for _, n := range []string{"main.mk", "pkg.mk"} {
			b, err := os.ReadFile(filepath.Join(src, n))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	for _, prof := range []string{"dev", "release"} {
		for _, target := range []string{"x86_64-linux", "x86_64-windows", "aarch64-linux", "aarch64-macos"} {
			t.Run(target+"-"+prof, func(t *testing.T) {
				t.Parallel()
				pkg := "clobberout"
				if strings.HasPrefix(target, "aarch64") {
					pkg = "clobberout_arm64"
				}
				dir := copySrc(t, pkg)
				args := []string{"build", "--target", target, "-o", filepath.Join(dir, "out.bin")}
				if prof == "release" {
					args = append(args, "--release")
				}
				cmd := exec.Command(exe, append(args, ".")...)
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("mk %v: %v\n%s", args, err, out)
				}
			})
		}
		t.Run("run-"+prof, func(t *testing.T) {
			t.Parallel()
			if runtime.GOARCH != "amd64" {
				t.Skip("runs only on an x86_64 host")
			}
			dir := copySrc(t, "clobberout")
			args := []string{"run"}
			if prof == "release" {
				args = append(args, "--release")
			}
			cmd := exec.Command(exe, append(args, ".")...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("mk %v: %v\n%s", args, err, out)
			}
			lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")), "\n")
			want := []string{"2 7", "3 3 3 3 1.5", "5 3.5 2.5 2.5 12"}
			if len(lines) != 6 || !slices.Equal(lines[:3], want) {
				t.Fatalf("output %q, want the lines %q, then avx2 and avx512f lines", out, want)
			}
			if lines[3] != "avx2 140" && lines[3] != "no avx2" {
				t.Errorf("ymm_reg outputs: got %q, want \"avx2 140\"", lines[3])
			}
			if lines[4] != "avx512f 240 42435" && lines[4] != "no avx512f" {
				t.Errorf("zmm_reg and kreg outputs: got %q, want \"avx512f 240 42435\"", lines[4])
			}
			// An xmm_reg inout across a call that changes xmm0 to xmm5 keeps
			// its value on Windows, where it sits in xmm6 to xmm15.
			if runtime.GOOS == "windows" && lines[5] != "2" {
				t.Errorf("inout across a call: got %q, want \"2\"", lines[5])
			}
			t.Logf("%s; %s", lines[3], lines[4])
		})
	}
}
