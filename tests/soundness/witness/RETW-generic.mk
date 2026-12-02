// verdict: reject E0505
// note: as RETW-caller-block.mk with a generic result type: Q[T]'s instance at T = i32 is split per field, and the generic Pick's rows come from its instance
struct Q[T] {
    a: &T
    b: &T
}

Pick[T](x: &T, s: &Q[T], c: bool): Q[T] {
    if c {
        return Q[T](a: x, b: x)
    }
    return *s
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    kp := Q[i32](a: &k, b: &k)
    var r := Pick(&k, &kp, true)
    if k > 0 {
        short: i32 = 7
        pp := Q[i32](a: &short, b: &short)
        r = Pick(&k, &pp, false) // <- E0505
    }
    v := *r.b
    try sys.Print("{v}\n", (v))
}
