// verdict: reject E0505
// note: as RETW-caller-block.mk with a record result: Pick returns a record built field by field at one exit and `*s` at the other
Pick(x: &i32, s: &(a: &i32, b: &i32), c: bool): (a: &i32, b: &i32) {
    if c {
        return (a: x, b: x)
    }
    return *s
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    kp := (a: &k, b: &k)
    var r := Pick(&k, &kp, true)
    if k > 0 {
        short: i32 = 7
        pp := (a: &short, b: &short)
        r = Pick(&k, &pp, false) // <- E0505
    }
    v := *r.a
    try sys.Print("{v}\n", (v))
}
