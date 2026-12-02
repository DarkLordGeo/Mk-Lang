// verdict: reject E0505
// note: as RETW-caller-block.mk with a method: Pick's receiver is the whole exit's source
struct P {
    a: &i32
    b: &i32
}

P.Pick(&self, x: &i32, c: bool): P {
    if c {
        return P(a: x, b: x)
    }
    return *self
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    kp := P(a: &k, b: &k)
    var r := kp.Pick(&k, true)
    if k > 0 {
        short: i32 = 7
        pp := P(a: &short, b: &short)
        r = pp.Pick(&k, false) // <- E0505
    }
    v := *r.a
    try sys.Print("{v}\n", (v))
}
