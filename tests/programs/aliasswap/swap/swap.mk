// Why: the field swap of aliasswap's main.mk must also be seen when the
// struct and the swapping callee live in another module.
// What: Pair, an exported struct of two exported `mut []u8` fields, and
// SwapPair, which exchanges them.
// How: SwapPair calls std Swap on the two fields through its `mut Pair`.

export struct Pair {
    export a: mut []u8
    export b: mut []u8
}

export SwapPair(p: mut Pair) {
    Swap(mut p.a, mut p.b)
}
