// Why: a `mut` struct parameter passed on to a call lends the callee its
// slice headers, and the callee may swap or replace them; element accesses
// through the struct's fields before and after such a call can then reach
// the same memory under different field names.
// What: Main runs each pattern below on its own buffers for every index
// pair (i, j) and prints one wrapping hash per pattern.
// How: each Vn reads or writes `p.a[i]`, swaps the fields (through a call,
// a method, a generic, a nested or cross-module callee, an explicit
// reborrow, or in place), writes `p.b[j]`, swaps back and reads `p.a[i]`;
// with i == j the last read sees the write. V11 does the same with two
// `mut i64` fields, V13..V15 with two `mut [4]T` fields written by index.
// A correct compiler prints the same lines in dev, release
// and the native backend, on both targets (aliasswap.cases). The loop
// bounds come from the argument count, so LLVM cannot fold them.
import swap

struct Pair {
    a: mut []u8
    b: mut []u8
}

struct PairT[T] {
    a: mut []T
    b: mut []T
}

struct Outer {
    tag: int
    pr: Pair
}

mut view struct Wrap {
    p: mut Pair
}

SwapPair(p: mut Pair) {
    Swap(mut p.a, mut p.b)
}

Pair.SwapSelf(mut self) {
    Swap(mut self.a, mut self.b)
}

SwapG[T](p: mut PairT[T]) {
    Swap(mut p.a, mut p.b)
}

SwapOuter(o: mut Outer) {
    Swap(mut o.pr.a, mut o.pr.b)
}

SwapW(w: Wrap) {
    Swap(mut w.p.a, mut w.p.b)
}

// Rot passes its own parameter on, so the swap is two calls deep.
Rot(p: mut Pair) {
    SwapPair(p)
}

// Direct is the reference: it reaches b's buffer through b only.
Direct(p: mut Pair, i: int, j: int): int {
    x := p.b[i]
    p.b[j] = x +% 1
    return int(p.b[i])
}

V1(p: mut Pair, i: int, j: int): int {
    x := p.a[i]
    SwapPair(p)
    p.b[j] = x +% 1
    SwapPair(p)
    return int(p.a[i])
}

V2(p: mut Pair, i: int, j: int): int {
    x := p.a[i]
    p.SwapSelf()
    p.b[j] = x +% 1
    p.SwapSelf()
    return int(p.a[i])
}

V3(p: mut PairT[u16], i: int, j: int): int {
    x := p.a[i]
    SwapG(p)
    p.b[j] = x +% 1
    SwapG(p)
    return int(p.a[i])
}

V4(o: mut Outer, i: int, j: int): int {
    x := o.pr.a[i]
    SwapOuter(o)
    o.pr.b[j] = x +% 1
    SwapOuter(o)
    return int(o.pr.a[i])
}

V5(p: mut Pair, i: int, j: int): int {
    x := p.a[i]
    SwapW(Wrap(p: mut *p))
    p.b[j] = x +% 1
    SwapW(Wrap(p: mut *p))
    return int(p.a[i])
}

V6(p: mut swap.Pair, i: int, j: int): int {
    x := p.a[i]
    swap.SwapPair(p)
    p.b[j] = x +% 1
    swap.SwapPair(p)
    return int(p.a[i])
}

V7(p: mut Pair, i: int, j: int): int {
    p.a[i] = 1
    SwapPair(p)
    p.b[j] = 2
    SwapPair(p)
    return int(p.a[i])
}

V8(p: mut Pair, i: int, j: int): int {
    x := p.a[i]
    Rot(p)
    p.b[j] = x +% 1
    Rot(p)
    return int(p.a[i])
}

// V9 is generic: its instance for u16 is the function the alias facts see.
V9[T: Plain](p: mut PairT[T], i: int, j: int, v: T): T {
    x := p.a[i]
    SwapG(p)
    p.b[j] = v
    SwapG(p)
    y := p.a[i]
    p.a[i] = x
    return y
}

struct Holder {
    tag: int
    p: mut Pair
}

struct Refs {
    a: mut i64
    b: mut i64
}

SwapRefs(r: mut Refs) {
    Swap(mut r.a, mut r.b)
}

// V10 passes a `mut Pair` field of its parameter on.
V10(h: mut Holder, i: int, j: int): int {
    x := h.p.a[i]
    SwapPair(mut *h.p)
    h.p.b[j] = x +% 1
    SwapPair(mut *h.p)
    return int(h.p.a[i])
}

// V11 swaps two `mut i64` fields, so the pointees trade names.
V11(r: mut Refs, k: int): int {
    x := *r.a
    SwapRefs(r)
    *r.b = x +% i64(k)
    SwapRefs(r)
    return int(*r.a)
}

V12(p: mut Pair, i: int, j: int): int {
    x := p.a[i]
    Swap(mut p.a, mut p.b)
    p.b[j] = x +% 1
    Swap(mut p.a, mut p.b)
    return int(p.a[i])
}

struct Arrs {
    a: mut [4]u8
    b: mut [4]u8
}

struct ArrsT[T] {
    a: mut [4]T
    b: mut [4]T
}

SwapArrs(r: mut Arrs) {
    Swap(mut r.a, mut r.b)
}

Arrs.SwapSelf(mut self) {
    Swap(mut self.a, mut self.b)
}

SwapArrsG[T](r: mut ArrsT[T]) {
    Swap(mut r.a, mut r.b)
}

// V13 swaps two `mut [4]u8` fields and reaches the arrays by index.
V13(r: mut Arrs, i: int, j: int): int {
    x := r.a[i]
    SwapArrs(r)
    r.b[j] = x +% 1
    SwapArrs(r)
    return int(r.a[i])
}

V14(r: mut Arrs, i: int, j: int): int {
    x := r.a[i]
    r.SwapSelf()
    r.b[j] = x +% 1
    r.SwapSelf()
    return int(r.a[i])
}

V15(r: mut ArrsT[u16], i: int, j: int): int {
    x := r.a[i]
    SwapArrsG(r)
    r.b[j] = x +% 1
    SwapArrsG(r)
    return int(r.a[i])
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    z := sys.args.Len() - 1
    ar := sys.arena
    var p0 := Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var p1 := Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var p2 := Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var p3 := PairT[u16](a: try ar.Slice[u16](4), b: try ar.Slice[u16](4))
    var p4 := Outer(tag: 1, pr: Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4)))
    var p5 := Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var p6 := swap.Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var p7 := Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var p8 := Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var p9 := PairT[u16](a: try ar.Slice[u16](4), b: try ar.Slice[u16](4))
    var p10 := Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var h10 := Holder(tag: 1, p: mut p10)
    var ra: i64 = 3
    var rb: i64 = 5
    var r11 := Refs(a: mut ra, b: mut rb)
    var p12 := Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))
    var a13: [4]u8 = [0, 0, 0, 0]
    var b13: [4]u8 = [0, 0, 0, 0]
    var r13 := Arrs(a: mut a13, b: mut b13)
    var a14: [4]u8 = [0, 0, 0, 0]
    var b14: [4]u8 = [0, 0, 0, 0]
    var r14 := Arrs(a: mut a14, b: mut b14)
    var a15: [4]u16 = [0, 0, 0, 0]
    var b15: [4]u16 = [0, 0, 0, 0]
    var r15 := ArrsT[u16](a: mut a15, b: mut b15)
    var r := [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
    for i in z..4 {
        for j in z..4 {
            r[0] = r[0] *% 3 +% Direct(mut p0, i, j)
            r[1] = r[1] *% 3 +% V1(mut p1, i, j)
            r[2] = r[2] *% 3 +% V2(mut p2, i, j)
            r[3] = r[3] *% 3 +% V3(mut p3, i, j)
            r[4] = r[4] *% 3 +% V4(mut p4, i, j)
            r[5] = r[5] *% 3 +% V5(mut p5, i, j)
            r[6] = r[6] *% 3 +% V6(mut p6, i, j)
            r[7] = r[7] *% 3 +% V7(mut p7, i, j)
            r[8] = r[8] *% 3 +% V8(mut p8, i, j)
            r[9] = r[9] *% 3 +% int(V9(mut p9, i, j, 7))
            r[10] = r[10] *% 3 +% V10(mut h10, i, j)
            r[11] = r[11] *% 3 +% V11(mut r11, i +% j)
            r[12] = r[12] *% 3 +% V12(mut p12, i, j)
            r[13] = r[13] *% 3 +% V13(mut r13, i, j)
            r[14] = r[14] *% 3 +% V14(mut r14, i, j)
            r[15] = r[15] *% 3 +% V15(mut r15, i, j)
        }
    }
    var out := sys.Stdout()
    for k in 0..r.Len() {
        try Print(mut out, "{k}:{v}\n", (k: k, v: r[k]))
    }
}
