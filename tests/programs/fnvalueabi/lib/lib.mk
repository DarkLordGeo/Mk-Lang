// Why: functions returning a three-word struct, which the internal ABI
// returns in registers and the C ABI through a hidden pointer, so a caller
// and a definition that disagree on the ABI print garbage.
// What: Pair, Trio, F, G, Rec (generic: Rec[i16] and Rec[u16] share a
// body), Apply (calls a fn value) and Sum.
// How: nothing here forces the LLVM backend, so under --backend=native
// lib's pack is emitted natively; only glue uses F, G and Rec[u16] as
// values.
export struct Pair {
    export a: int
    export b: int
}

export struct Trio {
    export a: int
    export b: int
    export c: int
}

export F(x: Pair): Trio {
    return Trio(a: x.a + 1, b: x.b * 2, c: x.a * 3 + 40)
}

export G(x: Pair): Trio {
    return Trio(a: x.b - x.a, b: x.a + 5, c: x.b * 7)
}

export Rec[T](x: Pair, k: int): Trio {
    if k == 0 {
        return Trio(a: x.a, b: x.b, c: 7)
    }
    return Rec[T](Pair(a: x.a + 1, b: x.b + k), k - 1)
}

export Apply(f: fn(Pair): Trio, x: Pair): Trio {
    return f(x)
}

export Sum(t: Trio): int {
    return t.a + t.b * 100 + t.c * 10000
}
