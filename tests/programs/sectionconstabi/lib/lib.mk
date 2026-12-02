// Functions returning a three-word struct, which the internal ABI returns
// in registers and the C ABI through a hidden pointer.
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

export Rec[T](x: Pair, k: int): Trio {
    if k == 0 {
        return Trio(a: x.a, b: x.b, c: 7)
    }
    return Rec[T](Pair(a: x.a + 1, b: x.b + k), k - 1)
}
