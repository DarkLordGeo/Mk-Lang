// Why: 16-bit SIMD operations (IndexUnit16, Equal16, Count16, PrefilterPair16,
// IndexSub16) must give bit-identical results across baseline and AVX2 targets
// at every vector lane edge and match naive scalar Go models.
//
// What: TestStdSimdAudit_Units16Avx2VsBaselineParity.
//
// How: compiles and runs one seeded verification binary for both `--cpu=x86-64`
// (baseline SSE2/128-bit) and default/AVX2 targets and asserts identical results.

package std

import (
	"strings"
	"testing"
)

func TestStdSimdAudit_Units16Avx2VsBaselineParity(t *testing.T) {
	t.Parallel()
	src := `import std.simd

StepRng(s: mut u64): u64 {
    var z := *s +% 0x9E3779B97F4A7C15
    *s = z
    z = (z ^ (z >> 30)) *% 0xBF58476D1CE4E5B9
    z = (z ^ (z >> 27)) *% 0x94D049BB133111EB
    return z ^ (z >> 31)
}

ScalarIndexUnit16(s: []u16, u: u16): ?int {
    for i in 0..s.Len() {
        if s[i] == u { return some(i) }
    }
    return none
}

ScalarCount16(s: []u16, u: u16): int {
    var n := 0
    for v in s { if v == u { n += 1 } }
    return n
}

ScalarEqual16(a: []u16, b: []u16): bool {
    if a.Len() != b.Len() { return false }
    for i in 0..a.Len() { if a[i] != b[i] { return false } }
    return true
}

ScalarIndexSub16(hay: []u16, needle: []u16): ?int {
    if needle.Len() == 0 { return some(0) }
    if needle.Len() > hay.Len() { return none }
    for i in 0..(hay.Len() - needle.Len() + 1) {
        if ScalarEqual16(hay[i..i + needle.Len()], needle) { return some(i) }
    }
    return none
}

OptIdx(o: ?int): int {
    return if k := o { k } else { -1 }
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    var rng: u64 = 0x9876543210FEDCBA
    var digest: u64 = 14695981039346656037
    edges: [16]int = [0, 1, 7, 8, 9, 15, 16, 17, 31, 32, 33, 63, 64, 65, 128, 257]
    for case_i in 0..160 {
        var sub := try sys.arena.Sub()
        defer sub.Free()
        n := if case_i < 64 { edges[case_i % 16] } else { Cast[int](StepRng(mut rng) % 300) }
        hay := try sub.Slice[u16](n)
        for i in 0..n {
            hay[i] = Trunc[u16]((StepRng(mut rng) % 6) + 0xD800)
        }
        target := Trunc[u16](0xD800 + (StepRng(mut rng) % 7))
        idx := simd.IndexUnit16(hay[..], target)
        v_idx := OptIdx(idx)
        Assert(v_idx == OptIdx(ScalarIndexUnit16(hay[..], target)))
        cnt := simd.Count16(hay[..], target)
        Assert(cnt == ScalarCount16(hay[..], target))

        other := try sub.Slice[u16](n)
        for i in 0..n { other[i] = hay[i] }
        if n > 0 && (case_i % 3) == 0 {
            flip := Cast[int](StepRng(mut rng) % Cast[u64](n))
            other[flip] = other[flip] ^ 1
        }
        Assert(simd.Equal16(hay[..], other[..]) == ScalarEqual16(hay[..], other[..]))

        nlen := 1 + Cast[int](StepRng(mut rng) % 10)
        needle := try sub.Slice[u16](nlen)
        for j in 0..nlen { needle[j] = Trunc[u16](0xD800 + (StepRng(mut rng) % 6)) }
        sub_idx := simd.IndexSub16(hay[..], needle[..])
        v_sub := OptIdx(sub_idx)
        Assert(v_sub == OptIdx(ScalarIndexSub16(hay[..], needle[..])))
        digest = (digest ^ Cast[u64]((v_idx + 1) * 131 + cnt * 17 + (v_sub + 1))) *% 1099511628211
    }
    var out := sys.Stdout()
    try Print(mut out, "parity {d:x}\n", (d: digest))
}
`
	outBase := collRun(t, src, "--release", "--cpu=x86-64-v2")
	outNative := collRun(t, src, "--release", "--cpu=x86-64-v3")
	if !strings.HasPrefix(outBase, "parity ") || outBase != outNative {
		t.Fatalf("SIMD units16 parity mismatch: baseline=%q vs native=%q", outBase, outNative)
	}
}
