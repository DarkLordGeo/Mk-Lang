// Why: a release build inlines small generic leaves into their callers and
// cleans the result; a leaf that ends a linear struct with no fields by a
// by-value pattern consumes a place, which must name the inlined local and
// its fields, in this module and across modules.
// What: Main calls this module's and parts' generic leaves, each taking
// apart a field, a nested field or a whole value, at two instances, and
// prints the values they return.
// How: the same line in dev and release; a consume left on the leaf's own
// locals or projections fails the release build's MIR validation.

import parts

linear struct E {}

linear struct S[T] {
    e: E
    n: T
}

Take[T](s: S[T]): T {
    S(e: E(), n) := s
    return n
}

Whole[T](e: E, x: T): T {
    E() := e
    return x
}

Fresh(): int {
    E() := E()
    return 1
}

export Main(sys: &System): WriteError!void {
    a := Take[int](S[int](e: E(), n: 5))
    b := Take[u8](S[u8](e: E(), n: 7))
    c := Whole[int](E(), 11)
    d := Fresh()
    f := parts.Open[int](parts.Box[int](u: parts.Unit(), v: 13))
    g := parts.Dig[i32](parts.Wrap[i32](17, 2))
    h := parts.Drop[u16](parts.Unit(), 19)
    var out := sys.Stdout()
    try Print(mut out, "{a} {b} {c} {d} {f} {g} {h}\n", (a, b, c, d, f, g, h))
}
