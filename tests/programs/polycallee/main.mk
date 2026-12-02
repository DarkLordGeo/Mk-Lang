// Why: instances of one generic may share a compiled body only when they call
// the same callees; a callee keyed by a const value argument or by the cpu
// features of its caller must keep them apart.
//
// What: Outer and OuterK at &i32 and &i64, which pass their argument on to
// Pick (a const value parameter) and PickK (called from a cpu "avx2" body);
// Pick and PickK answer differently for &i32. Same and SameK are the
// shareable controls.
//
// How: prints each result; an instance running another's body prints the
// other's number. A correct compiler prints "5 105 6 106 1 2 7 9" (Fast runs
// only where the CPU reports avx2; elsewhere its answer, 12, is printed).
import std.simd

Pick[U: Plain](x: U, const n: int): int {
    _ = x
    if U is &i32 {
        return n
    }
    return n + 100
}

PickK[U: Plain](x: U): int {
    _ = x
    if U is &i32 {
        return 1
    }
    return 2
}

Same[V](x: &V, const n: int): int {
    _ = x
    return n
}

SameK[V](x: &V): int {
    _ = x
    return 7
}

Outer[T](x: &T): int {
    return Pick(x, 5)
}

OuterN[T, const N: int](x: &T): int {
    return Pick(x, N)
}

OuterK[T](x: &T): int {
    return PickK(x)
}

OuterS[T](x: &T): int {
    return Same(x, 7) + SameK(x) - 7
}

Fast(a: &i32, b: &i64): int cpu "avx2" {
    return OuterK(a) * 10 + OuterK(b)
}

export Main(sys: &System): WriteError!void {
    a := i32(1)
    b := i64(2)
    p := Outer(&a)
    q := Outer(&b)
    r := OuterN[i32, 6](&a)
    s := OuterN[i64, 6](&b)
    // Without avx2, Fast's answer: OuterK is called from Fast alone, so its
    // PickK instances are the avx2 ones only.
    var k := 12
    if simd.Cpu().Has("avx2") {
        unsafe "Cpu() reports avx2, which Fast needs" {
            k = Fast(&a, &b)
        }
    }
    k1 := k / 10
    k2 := k % 10
    e := OuterS(&a)
    f := OuterS(&b) + 2
    try sys.Print("{p} {q} {r} {s} {k1} {k2} {e} {f}\n", (p, q, r, s, k1, k2, e, f))
}
