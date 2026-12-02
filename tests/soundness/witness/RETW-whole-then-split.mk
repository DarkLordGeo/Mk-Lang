// verdict: reject E0603
// note: as RETW-split-then-whole.mk with the whole exit first: the field rows the later split exit makes must start from what the earlier whole exit holds
struct P {
    a: &i32
    b: &i32
}

Pick(x: &i32, s: &P, c: bool): P {
    if !c {
        return *s
    }
    return P(a: x, b: x)
}

Leak(k: &i32): P from k {
    short: i32 = 7
    pp := P(a: &short, b: &short)
    return Pick(k, &pp, false) // <- E0603
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    r := Leak(&k)
    v := *r.b
    try sys.Print("{v}\n", (v))
}
