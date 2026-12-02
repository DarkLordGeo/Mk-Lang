// verdict: reject E0505
// note: as RETW-caller-block.mk with an error-union result: the split exit returns a literal, the whole exit `*s`, under `!`; the caller takes the result apart with `try`
struct P {
    a: &i32
    b: &i32
}

Pick(x: &i32, s: &P, c: bool): OutOfMemory!P {
    if c {
        return P(a: x, b: x)
    }
    return *s
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    k: i32 = 1
    kp := P(a: &k, b: &k)
    var r := try Pick(&k, &kp, true)
    if k > 0 {
        short: i32 = 7
        pp := P(a: &short, b: &short)
        r = try Pick(&k, &pp, false) // <- E0505
    }
    v := *r.a
    try sys.Print("{v}\n", (v))
}
