// verdict: reject E0505
// note: as RETW-caller-block.mk with an optional result: the split exit returns `some` of a literal, the whole exit `some(*s)`; the caller unwraps the result field by field
struct P {
    a: &i32
    b: &i32
}

Pick(x: &i32, s: &P, c: bool): ?P {
    if c {
        return some(P(a: x, b: x))
    }
    return some(*s)
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    var r := P(a: &k, b: &k)
    if k > 0 {
        short: i32 = 7
        pp := P(a: &short, b: &short)
        if got := Pick(&k, &pp, false) {
            r = got // <- E0505
        }
    }
    v := *r.a
    try sys.Print("{v}\n", (v))
}
