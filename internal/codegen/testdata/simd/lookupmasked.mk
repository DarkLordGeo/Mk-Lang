// Why: Lookup16 named as a fn value runs in a wrapper of its own, and
// CopyToMasked with no lane set may start past the slice's end; both must
// give the evaluator's bits at dev and release.
// What: Kernel() folds Lookup16 through fn values at 16, 32 and 64 lanes
// (indices of 16 and more among them) and the bytes CopyToMasked leaves
// with masks none, some and all set, at, near and past the end.
// How: Main prints Kernel() at compile time and at run time.
import std.simd

Mix(x: u64): u64 {
    var z := x +% 0x9e3779b97f4a7c15
    z = (z ^ (z >> 30)) *% 0xbf58476d1ce4e5b9
    z = (z ^ (z >> 27)) *% 0x94d049bb133111eb
    return z ^ (z >> 31)
}

Bytes16(seed: u64): simd.Vec[u8, 16] {
    var a: [16]u8 = [0; 16]
    var s := seed
    for j in 0..16 {
        s = Mix(s)
        a[j] = Trunc[u8](s)
    }
    return simd.Vec[u8, 16].FromArray(a)
}

Bytes32(seed: u64): simd.Vec[u8, 32] {
    var a: [32]u8 = [0; 32]
    var s := seed
    for j in 0..32 {
        s = Mix(s)
        a[j] = Trunc[u8](s)
    }
    return simd.Vec[u8, 32].FromArray(a)
}

Bytes64(seed: u64): simd.Vec[u8, 64] {
    var a: [64]u8 = [0; 64]
    var s := seed
    for j in 0..64 {
        s = Mix(s)
        a[j] = Trunc[u8](s)
    }
    return simd.Vec[u8, 64].FromArray(a)
}

Fold(h: u64, xs: []u8): u64 {
    var r := h
    for x in xs {
        r = (r ^ u64(x)) *% 0x100000001b3
    }
    return r
}

Lookups(h: u64, s: u64): u64 {
    l16 := simd.Lookup16[16]
    l32 := simd.Lookup16[32]
    l64 := simd.Lookup16[64]
    t := Bytes16(s +% 3)
    // Indices below 32: about half of them 16 or more, which give 0.
    a := l16(Bytes16(s) & simd.Vec[u8, 16].Splat(31), t).ToArray()
    b := l32(Bytes32(s +% 1) & simd.Vec[u8, 32].Splat(31), t).ToArray()
    c := l64(Bytes64(s +% 2), t).ToArray()
    return Fold(Fold(Fold(h, a[..]), b[..]), c[..])
}

Stores(h: u64, s: u64): u64 {
    var out: [40]u8 = [0; 40]
    a := Bytes16(s)
    unset := simd.Mask[u8, 16].FromBits(0)
    a.CopyToMasked(mut out[..], 40, unset)
    a.CopyToMasked(mut out[..], 41, unset)
    a.CopyToMasked(mut out[..], 1000000, unset)
    a.CopyToMasked(mut out[..], 0x7fffffffffffff00, unset)
    // The lanes that fit at 30 (j < 10), then all of them at 24.
    a.CopyToMasked(mut out[..], 30, simd.Mask[u8, 16].FromBits(0x3ff))
    a.CopyToMasked(mut out[..], 24, simd.Mask[u8, 16].FromBits(0xffff))
    a.CopyToMasked(mut out[..], 3, a > simd.Vec[u8, 16].Splat(128))
    w := simd.Vec[u64, 4].Splat(s)
    var wide: [6]u64 = [0; 6]
    w.CopyToMasked(mut wide[..], 9, simd.Mask[u64, 4].FromBits(0))
    w.CopyToMasked(mut wide[..], 4, simd.Mask[u64, 4].FromBits(3))
    var r := Fold(h, out[..])
    for x in wide {
        r = (r ^ x) *% 0x100000001b3
    }
    return r
}

Kernel(): u64 {
    var h: u64 = 0xcbf29ce484222325
    for s in 0..6 {
        h = Lookups(h, Cast[u64](s))
        h = Stores(h, Cast[u64](s))
    }
    return h
}

const C: u64 = Kernel()

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    r := Kernel()
    try Print(mut out, "{c} {r}\n", (c: C, r))
}
