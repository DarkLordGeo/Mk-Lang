// Why: cpuid answers a leaf above the CPU's maximum with another leaf's
// data, so simd.Cpu must read leaf 7 only when cpuid(0).EAX >= 7 and leaf
// 0x80000001 only when cpuid(0x80000000).EAX >= 0x80000001, or it reports
// features the CPU lacks.
// What: TestCpuDetectMaxLeavesIR (mk.cpu.detect asks both maximum leaves,
// on every x86_64 target) and TestCpuDetectFakeCPU, which runs
// mk.cpu.detect natively against emulated CPUs.
// How: the native test replaces the cpuid and xgetbv asm calls in the
// emitted pack with IR functions that answer as the emulated CPU does (a
// leaf out of range gets the highest basic leaf's data, as Intel's do) and
// prints the two cache words.

package codegen

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// cpuReaderModule emits a pack whose function Read calls simd.Cpu().
func cpuReaderModule(t *testing.T, cfg Config) string {
	t.Helper()
	e := newTestEnv()
	feats := e.structIn("std.simd", "CpuFeatures", e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 2)}, types.U64))
	cpu := e.stdFn("std.simd", "", "Cpu", 0, nil, feats)
	f := e.body(e.fn("Read", nil, feats, 0))
	v := f.call(cpu, nil, feats)
	f.assign(place(0), use(mir.Copy(place(v))), f.at(2, 1))
	f.ret(f.at(2, 1))
	var b strings.Builder
	if _, err := EmitPack(unitOf(e, []*mir.Body{f.b}), 0, e, cfg, &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

const (
	cpuidAsm  = `asm "cpuid", "={ax},={bx},={cx},={dx},{ax},{cx}"`
	xgetbvAsm = `asm "xgetbv", "={ax},={dx},{cx}"`
)

// TestCpuDetectMaxLeavesIR: mk.cpu.detect runs cpuid for leaf 0 and leaf
// 0x80000000 and compares their EAX unsigned against 7 and 0x80000001, on
// Linux, Windows and general-regs-only freestanding, dev and release.
func TestCpuDetectMaxLeavesIR(t *testing.T) {
	t.Parallel()
	for _, cfg := range []Config{
		{Target: types.X86_64Linux, Profile: types.Release}, {Target: types.X86_64Linux, Profile: types.Dev},
		{Target: types.X86_64Windows, Profile: types.Release}, {Target: types.X86_64Windows, Profile: types.Dev},
		{Target: types.X86_64Freestanding, Profile: types.Release, GeneralRegsOnly: true},
	} {
		t.Run(fmt.Sprintf("%s-%v-gro=%v", cfg.Target.Name, cfg.Profile, cfg.GeneralRegsOnly), func(t *testing.T) {
			t.Parallel()
			ll := cpuReaderModule(t, cfg)
			i := strings.Index(ll, "define internal void @mk.cpu.detect(")
			if i < 0 {
				t.Fatalf("no mk.cpu.detect in:\n%s", ll)
			}
			det, _, _ := strings.Cut(ll[i:], "\n}\n")
			for _, w := range []struct {
				leaf, top string // the leaf whose EAX is the maximum, and the leaf it bounds
			}{{"0", "7"}, {"-2147483648", "-2147483647"}} {
				if !strings.Contains(det, cpuidAsm+"(i32 "+w.top+", i32 0)") {
					t.Errorf("no cpuid of leaf %s in mk.cpu.detect:\n%s", w.top, det)
				}
				call := regexp.MustCompile(`(%[\w.]+) = call \{ i32, i32, i32, i32 \} ` + regexp.QuoteMeta(cpuidAsm+"(i32 "+w.leaf+", i32 0)")).FindStringSubmatch(det)
				if call == nil {
					t.Errorf("no cpuid of leaf %s in mk.cpu.detect:\n%s", w.leaf, det)
					continue
				}
				eax := regexp.MustCompile(`(%[\w.]+) = extractvalue \{ i32, i32, i32, i32 \} ` + regexp.QuoteMeta(call[1]) + `, 0\b`).FindStringSubmatch(det)
				if eax == nil || !strings.Contains(det, "icmp uge i32 "+eax[1]+", "+w.top) {
					t.Errorf("leaf %s's EAX is not compared unsigned with %s in mk.cpu.detect:\n%s", w.leaf, w.top, det)
				}
			}
		})
	}
}

// fakeCPU is an emulated CPU: cpuid's answer per leaf, and XCR0.
type fakeCPU struct {
	name   string
	leaves map[uint32][4]uint32
	max    uint32   // the highest basic leaf (its data answers a leaf out of range)
	want   []string // the features simd.Cpu must report
}

// fakeIR is the IR of fake.cpuid and fake.xgetbv answering as c does.
func (c fakeCPU) fakeIR() string {
	var sb strings.Builder
	ret := func(r [4]uint32) string {
		return fmt.Sprintf("  ret { i32, i32, i32, i32 } { i32 %d, i32 %d, i32 %d, i32 %d }\n", int32(r[0]), int32(r[1]), int32(r[2]), int32(r[3]))
	}
	sb.WriteString("\ndefine internal { i32, i32, i32, i32 } @fake.cpuid(i32 %leaf, i32 %sub) nounwind {\nentry:\n  switch i32 %leaf, label %other [\n")
	var keys []uint32
	for k := range c.leaves {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(&sb, "    i32 %d, label %%l%d\n", int32(k), k)
	}
	sb.WriteString("  ]\n")
	for _, k := range keys {
		fmt.Fprintf(&sb, "l%d:\n%s", k, ret(c.leaves[k]))
	}
	sb.WriteString("other:\n" + ret(c.leaves[c.max]) + "}\n")
	sb.WriteString("\ndefine internal { i32, i32 } @fake.xgetbv(i32 %x) nounwind {\n  ret { i32, i32 } { i32 231, i32 0 }\n}\n")
	return sb.String()
}

// TestCpuDetectFakeCPU runs mk.cpu.detect against emulated CPUs whose
// maximum basic leaf is below 7 or whose extended leaves stop below
// 0x80000001: a leaf out of range answers with leaf 1's data, whose EBX
// (APIC ID, CLFLUSH size) and ECX bits would read as AVX-512, SHA, GFNI,
// LAHF and more if taken for leaf 7's or 0x80000001's. Each CPU runs at
// -O0 and -O2, dev and release, on each hosted target this host runs.
func TestCpuDetectFakeCPU(t *testing.T) {
	t.Parallel()
	// Leaf 1: SSE3, PCLMUL, SSSE3, FMA, CX16, SSE4.1, SSE4.2, MOVBE, POPCNT,
	// AES, XSAVE, OSXSAVE, AVX, F16C in ECX; SSE and SSE2 in EDX.
	ecx1 := uint32(1<<0 | 1<<1 | 1<<9 | 1<<12 | 1<<13 | 1<<19 | 1<<20 | 1<<22 | 1<<23 | 1<<25 | 1<<26 | 1<<27 | 1<<28 | 1<<29)
	leaf1 := [4]uint32{0x000306A9, 0xFFFF0800, ecx1, 1<<25 | 1<<26}
	leaf7 := [4]uint32{0, 1<<3 | 1<<5 | 1<<8, 1 << 8, 0} // BMI, AVX2, BMI2; GFNI
	ext1 := [4]uint32{0, 0, 1<<0 | 1<<5, 0}              // LAHF/SAHF, LZCNT
	base := []string{"sse", "sse2", "sse3", "pclmul", "ssse3", "fma", "cx16", "sse4.1", "sse4.2", "movbe", "popcnt", "aes", "xsave", "avx", "f16c"}
	l7 := []string{"bmi", "avx2", "bmi2", "gfni"}
	lx := []string{"sahf", "lzcnt"}
	cat := func(ls ...[]string) []string {
		var out []string
		for _, l := range ls {
			out = append(out, l...)
		}
		return out
	}
	cpus := []fakeCPU{
		{name: "leaf1-only", max: 1, want: base, leaves: map[uint32][4]uint32{
			0: {1, 0, 0, 0}, 1: leaf1, 0x80000000: {0x80000000, 0, 0, 0}}},
		{name: "no-extended", max: 0xd, want: cat(base, l7), leaves: map[uint32][4]uint32{
			0: {0xd, 0, 0, 0}, 1: leaf1, 7: leaf7, 0xd: leaf1}},
		{name: "basic-to-6", max: 6, want: cat(base, lx), leaves: map[uint32][4]uint32{
			0: {6, 0, 0, 0}, 1: leaf1, 6: leaf1, 0x80000000: {0x80000008, 0, 0, 0}, 0x80000001: ext1}},
		{name: "full", max: 7, want: cat(base, l7, lx), leaves: map[uint32][4]uint32{
			0: {7, 0, 0, 0}, 1: leaf1, 7: leaf7, 0x80000000: {0x80000001, 0, 0, 0}, 0x80000001: ext1}},
	}
	for _, target := range runTargets {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			for _, opt := range []string{"-O0", "-O2"} {
				for _, c := range cpus {
					t.Run(fmt.Sprintf("%s/%v%s/%s", target.Name, prof, opt, c.name), func(t *testing.T) {
						t.Parallel()
						if _, why := hostRunner(target); why != "" {
							skipRunner(t, why)
						}
						ll := cpuReaderModule(t, Config{Target: target, Profile: prof})
						n := strings.Count(ll, cpuidAsm)
						if n == 0 || !strings.Contains(ll, xgetbvAsm) {
							t.Fatalf("mk.cpu.detect's cpuid or xgetbv call changed shape:\n%s", fnText(ll, "mk.cpu.detect"))
						}
						ll = strings.ReplaceAll(ll, cpuidAsm, "@fake.cpuid")
						ll = strings.ReplaceAll(ll, xgetbvAsm, "@fake.xgetbv")
						osIR, kernel := harnessOS(target)
						ll += c.fakeIR() + osIR + harnessRT + `
define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
  call void @mk.cpu.detect()
  %w0 = load i64, ptr @mk.cpu.cache, align 8
  %p1 = getelementptr i8, ptr @mk.cpu.cache, i64 8
  %w1 = load i64, ptr %p1, align 8
  call void @h_num(i64 %w0)
  call void @h_write(ptr @s.nl, i64 1)
  call void @h_num(i64 %w1)
  call void @h_write(ptr @s.nl, i64 1)
  call void @h_exit(i32 0)
  unreachable
}
`
						dir := t.TempDir()
						objs := []string{
							clangC(t, target, dir, "support", supportLL(t, target), "-O2"),
							clangC(t, target, dir, "pack", ll, opt),
						}
						exe := linkExe(t, target, dir, objs, linkOpts{kernel: kernel})
						out, code := runExe(t, target, exe, "")
						w := cpuBits(types.ArchX64, c.want)
						want := fmt.Sprintf("%d\n%d\n", int64(w[0]), int64(w[1]))
						if code != 0 || out != want {
							t.Errorf("exit %d, cache words\n%swant (%v)\n%s", code, out, c.want, want)
						}
					})
				}
			}
		}
	}
}
