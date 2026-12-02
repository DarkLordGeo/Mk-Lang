// verdict: reject E0505
// note: a field access on the call (`Pick(..).b`) reads field b's result row; that row must hold the whole exit's loan behind s, here on short, which ends while q still holds it: E0505
struct P {
    a: &i32
    b: &i32
}

Pick(x: &i32, s: &P, c: bool): P {
    if c {
        return P(a: x, b: x)
    }
    return *s
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    var q: &i32 = &k
    if k > 0 {
        short: i32 = 7
        pp := P(a: &short, b: &short)
        q = Pick(&k, &pp, false).b // <- E0505
    }
    v := *q
    try sys.Print("{v}\n", (v))
}
